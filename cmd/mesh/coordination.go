package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"
)

// Coordinated jobs are opt-in, model-only jobs. Data-dependent tools remain on the
// explicitly selected device. Only the committed lease holder can publish a result.
const autoDevice = "0000000000000000000000000000000000000000000000000000000000000000"

type decision struct {
	Owner, Status, Result  string
	Fence, Until, Attempts uint64
}
type proposal struct {
	Op, Task, Owner, Text string
	Fence                 uint64
}
type raftDisk struct {
	Members []string
	Space   string
	Hard    pb.HardState
	Entries []pb.Entry
}
type coordination struct {
	mu               sync.Mutex
	path, hash, self string
	ids              map[string]uint64
	node             *raft.RawNode
	storage          *raft.MemoryStorage
	disk             raftDisk
	clock            uint64
	jobs             map[string]decision
	outgoing         map[uint64][][]byte
	fault            error
}

func (q *coordination) init(dir, self, space string, members []string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.node != nil {
		return nil
	}
	path := filepath.Join(dir, "coordination.json")
	var d raftDisk
	err := readJSON(path, &d)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if len(members) == 0 {
			return nil
		}
		d = raftDisk{Members: slices.Clone(members), Space: space, Hard: pb.HardState{Term: 1, Commit: 1}}
		slices.Sort(d.Members)
	case err != nil:
		return err
	}
	if d.Space != space || len(d.Members) < 2 || len(d.Members) > 7 || !slices.Contains(d.Members, self) || !slices.IsSorted(d.Members) {
		return errors.New("协调成员与当前工作区不匹配")
	}
	ids := map[string]uint64{}
	var voters []uint64
	for i, p := range d.Members {
		if !hexID(p, 32) || ids[p] != 0 {
			return errors.New("协调成员无效")
		}
		ids[p] = uint64(i + 1)
		voters = append(voters, uint64(i+1))
	}
	if d.Hard.Commit < 1 || d.Hard.Commit > uint64(len(d.Entries))+1 {
		return errors.New("协调日志提交位置无效")
	}
	for i, e := range d.Entries {
		if e.Index != uint64(i)+2 || e.Type != pb.EntryNormal {
			return errors.New("协调日志不连续")
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		if err := putJSON(path, d); err != nil {
			return err
		}
	}
	st := raft.NewMemoryStorage()
	if err := st.ApplySnapshot(pb.Snapshot{Metadata: pb.SnapshotMetadata{Index: 1, Term: 1, ConfState: pb.ConfState{Voters: voters}}}); err != nil {
		return err
	}
	if err := st.SetHardState(d.Hard); err != nil {
		return err
	}
	if err := st.Append(d.Entries); err != nil {
		return err
	}
	node, err := raft.NewRawNode(&raft.Config{ID: ids[self], ElectionTick: 12, HeartbeatTick: 2, Storage: st, Applied: d.Hard.Commit, MaxSizePerMsg: 100 << 10, MaxInflightMsgs: 8, MaxUncommittedEntriesSize: 2 << 20, PreVote: true, CheckQuorum: true, Logger: &raft.DefaultLogger{Logger: log.Default()}})
	if err != nil {
		return err
	}
	q.path, q.hash, q.self = path, fingerprint([]byte(space+strings.Join(d.Members, "/"))), self
	q.ids, q.disk, q.storage, q.node = ids, d, st, node
	q.outgoing = map[uint64][][]byte{}
	q.jobs = map[string]decision{}
	for _, e := range d.Entries {
		if e.Index > d.Hard.Commit {
			break
		}
		q.apply(e)
	}
	return nil
}
func (q *coordination) apply(e pb.Entry) {
	if len(e.Data) == 0 {
		return
	}
	var p proposal
	if json.Unmarshal(e.Data, &p) != nil {
		return
	}
	if p.Op == "tick" {
		q.clock++
		return
	}
	if !hexID(p.Task, 16) || q.ids[p.Owner] == 0 {
		return
	}
	job := q.jobs[p.Task]
	switch p.Op {
	case "claim":
		if job.Status == "done" || job.Status == "failed" || job.Owner != "" && q.clock < job.Until {
			return
		}
		if job.Attempts >= 2 {
			job.Status = "failed"
			job.Result = "两次执行均已中断，可以从此处重新发起。"
			break
		}
		job = decision{Attempts: job.Attempts + 1, Owner: p.Owner, Status: "running", Fence: e.Index, Until: q.clock + 12}
	case "renew", "done", "failed":
		if job.Owner != p.Owner || job.Fence != p.Fence || job.Status != "running" || q.clock >= job.Until {
			return
		}
		if p.Op == "renew" {
			job.Until = q.clock + 12
		} else {
			job.Status = p.Op
			job.Result = p.Text
		}
	default:
		return
	}
	q.jobs[p.Task] = job
}
func (q *coordination) flush() {
	for q.fault == nil && q.node.HasReady() {
		r := q.node.Ready()
		if !raft.IsEmptyHardState(r.HardState) {
			q.disk.Hard = r.HardState
		}
		if len(r.Entries) > 0 {
			first := r.Entries[0].Index - 2
			q.disk.Entries = append(q.disk.Entries[:first], r.Entries...)
		}
		if !raft.IsEmptyHardState(r.HardState) || len(r.Entries) > 0 {
			if q.fault = putJSON(q.path, q.disk); q.fault != nil {
				return
			}
			if q.fault = q.storage.SetHardState(q.disk.Hard); q.fault != nil {
				return
			}
			if q.fault = q.storage.Append(r.Entries); q.fault != nil {
				return
			}
		}
		for _, e := range r.CommittedEntries {
			q.apply(e)
		}
		for _, m := range r.Messages {
			b, err := m.Marshal()
			if err != nil {
				q.fault = err
				return
			}
			out := q.outgoing[m.To]
			if len(out) < 32 {
				q.outgoing[m.To] = append(out, b)
			}
		}
		q.node.Advance(r)
	}
}
func (q *coordination) propose(p proposal) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.node == nil || q.fault != nil {
		return
	}
	p.Owner = q.self
	b, _ := json.Marshal(p)
	if q.node.Propose(b) == nil {
		q.flush()
	}
}
func (q *coordination) tick() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.node == nil || q.fault != nil {
		return
	}
	q.node.Tick()
	if q.node.BasicStatus().RaftState == raft.StateLeader {
		for _, job := range q.jobs {
			if job.Status == "running" && q.clock < job.Until {
				b, _ := json.Marshal(proposal{Op: "tick"})
				q.node.Propose(b)
				break
			}
		}
	}
	q.flush()
}
func (q *coordination) status() (string, []string, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.node == nil {
		return "", nil, ""
	}
	if q.fault != nil {
		return q.hash, q.disk.Members, "本机协调日志无法写入"
	}
	leader := q.node.BasicStatus().Lead
	if leader == 0 {
		return q.hash, q.disk.Members, "等待多数设备在线"
	}
	return q.hash, q.disk.Members, "已连接协调组"
}
func (q *coordination) job(id string) (decision, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.jobs[id]
	return j, q.node != nil && q.fault == nil && j.Owner != "" && j.Until > q.clock
}
func (q *coordination) batchFor(id string) (string, [][]byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.node == nil || q.fault != nil || q.ids[id] == 0 {
		return "", nil
	}
	n := q.ids[id]
	queue := q.outgoing[n]
	total, count := 0, 0
	for _, b := range queue {
		if total+len(b) > 240<<10 {
			break
		}
		total += len(b)
		count++
	}
	q.outgoing[n] = queue[count:]
	return q.hash, queue[:count]
}
func (q *coordination) receive(id, group string, packets [][]byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if group == "" || q.node == nil || q.hash != group {
		return nil
	}
	from := q.ids[id]
	if from == 0 || q.fault != nil {
		return errors.New("协调节点不可用")
	}
	for _, b := range packets {
		var m pb.Message
		if err := m.Unmarshal(b); err != nil || m.From != from || m.To != q.ids[q.self] || raft.IsLocalMsg(m.Type) || m.Type == pb.MsgSnap || m.Type == pb.MsgTransferLeader {
			return errors.New("无效的协调消息")
		}
		for _, ent := range m.Entries {
			if ent.Type != pb.EntryNormal || len(ent.Data) > 128<<10 {
				return errors.New("无效的协调条目")
			}
		}
		if err := q.node.Step(m); err != nil && !errors.Is(err, raft.ErrStepPeerNotFound) && !errors.Is(err, raft.ErrProposalDropped) {
			return err
		}
	}
	q.flush()
	return q.fault
}
func (a *app) enableCoordination() error {
	a.mu.Lock()
	members := []string{a.id}
	space := a.cfg.AgentID
	for id, ok := range a.cfg.AgentPeers {
		if ok {
			members = append(members, id)
		}
	}
	a.mu.Unlock()
	return a.coord.init(a.dir, a.id, space, members)
}
func (a *app) workspace() workspaceView {
	v := a.journal.view()
	v.Turns = slices.Clone(v.Turns)
	for i := range v.Turns {
		t := &v.Turns[i]
		if t.Ask.Target != autoDevice {
			continue
		}
		d, _ := a.coord.job(t.Ask.ID)
		if d.Status != "" {
			t.Executor = d.Owner
			if t.Status != "cancelled" || d.Status == "done" {
				t.Status = d.Status
			}
			if d.Status == "done" {
				t.Answer = d.Result
			} else if d.Status == "failed" {
				t.Reason = d.Result
			}
		}
	}
	return v
}
