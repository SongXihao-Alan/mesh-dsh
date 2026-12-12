package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Each publisher serializes changes to its own orders. A worker's attempt number
// fences late releases and deliveries after another machine has taken over.
const marketOrdersLimit = 64
const marketPeerLimit = 48
const marketFileLimit = 128 << 20

type marketBlob struct {
	Name, Hash string
	Size       int64
}
type marketOrder struct {
	DirectoryOwner                                string   `json:",omitempty"`
	Trial, Confidential                           bool     `json:",omitempty"`
	Allowed                                       []string `json:",omitempty"`
	Public                                        bool     `json:",omitempty"`
	ID, Owner, Kind, Title, Brief, Status, Worker string
	CheckpointWorker                              string
	CheckpointAttempt                             int
	Attempt, Revision                             int
	Created, Until, BudgetCents                   int64
	Input, Checkpoint, Result                     *marketBlob
}
type marketLedger struct {
	DirectoryUsed   bool `json:",omitempty"`
	LegacyReaders   map[string]bool
	PublicDiscovery bool `json:",omitempty"`
	Paused          bool `json:",omitempty"`
	Claims          map[string]workerLease
	OfferUntil      int64
	IdleOnly        bool
	OfferKinds      []string
	Enabled         bool
	Nodes           map[string]peer
	Orders          map[string]marketOrder
}
type workerLease struct {
	Kind    string
	Attempt int
	Until   int64
}
type marketPacket struct {
	Op, ID, Slot             string
	Seconds                  int
	Attempt, Hours, Revision int
	Node                     *peer
	Nodes                    []peer
	Orders                   []marketOrder
	Order                    *marketOrder
	Blob                     *marketBlob
}
type marketStore struct {
	key            []byte
	websiteStatus  string
	websiteNext    time.Time
	websiteBusy    bool
	public         *plazaNetwork
	retryDiscovery time.Time
	preparing      videoSetup
	mu             sync.Mutex
	dir            string
	db             marketLedger
	cache          map[string][]marketOrder
	seen           map[string]time.Time
	refreshing     bool
	cursor         int
	next           time.Time
	ctx            context.Context
	run            *marketRun
	closing        bool
	wg             sync.WaitGroup
}

func (m *marketStore) init(dir string, key []byte) error {
	m.key = key
	m.dir = filepath.Join(dir, "market")
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	m.db = marketLedger{Nodes: map[string]peer{}, Orders: map[string]marketOrder{}}
	m.cache = map[string][]marketOrder{}
	m.seen = map[string]time.Time{}
	loadErr := m.loadLedger()
	if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
		return loadErr
	}
	if m.db.Orders == nil || m.db.Nodes == nil {
		return errors.New("市场账本损坏")
	}
	// Freeze the pre-public audience on upgrade. Learning a new contact later
	// never grants it access to a previously unpublished order.
	if m.db.LegacyReaders == nil {
		m.db.LegacyReaders = make(map[string]bool, len(m.db.Nodes))
		for id := range m.db.Nodes {
			m.db.LegacyReaders[id] = true
		}
		if loadErr == nil {
			if e := m.save(); e != nil {
				return e
			}
		}
	}
	if loadErr == nil {
		if e := m.migrateVault(); e != nil {
			return e
		}
	}
	if e := os.RemoveAll(filepath.Join(m.dir, "work")); e != nil {
		return e
	}
	if e := m.cleanRetries(); e != nil {
		return e
	}
	// A crash may leave a staged file on either side of a ledger commit.
	// Only content-addressed, unreferenced blobs and our own temp files qualify.
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && (strings.HasPrefix(name, ".fetch-") || strings.HasPrefix(name, ".upload-") || strings.HasPrefix(name, ".new-")) {
			_ = os.Remove(filepath.Join(m.dir, name))
		}
		if entry.IsDir() && hexID(name, 16) {
			files, err := os.ReadDir(filepath.Join(m.dir, name))
			if err != nil {
				return err
			}
			for _, f := range files {
				hash := strings.TrimSuffix(f.Name(), ".sealed")
				if f.Type().IsRegular() && (strings.HasPrefix(f.Name(), ".new-") || hexID(hash, 32) && !references(m.db.Orders[name], hash)) {
					_ = os.Remove(filepath.Join(m.dir, name, f.Name()))
				}
			}
			_ = os.Remove(filepath.Join(m.dir, name)) // succeeds only for an empty directory
		}
	}
	return nil
}

func (m *marketStore) enable(public bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.db.Enabled && (!public || m.db.PublicDiscovery) {
		return nil
	}
	wasUsed := m.db.DirectoryUsed
	wasEnabled, wasPublic, wasPaused := m.db.Enabled, m.db.PublicDiscovery, m.db.Paused
	m.db.Enabled = true
	if public {
		m.db.PublicDiscovery = true
		m.db.Paused = false
		if m.hasWebsiteCardsLocked() {
			m.db.DirectoryUsed = true
			m.websiteNext = time.Time{}
		}
	}
	if err := m.save(); err != nil {
		m.db.DirectoryUsed = wasUsed
		m.db.Enabled, m.db.PublicDiscovery, m.db.Paused = wasEnabled, wasPublic, wasPaused
		return err
	}
	return nil
}
func (m *marketStore) putLocked(o marketOrder) error {
	before, exists := m.db.Orders[o.ID]
	used := m.db.DirectoryUsed
	if o.Trial && !o.Confidential {
		m.db.DirectoryUsed = true
		m.websiteNext = time.Time{}
	}
	m.db.Orders[o.ID] = o
	if e := m.save(); e != nil {
		m.db.DirectoryUsed = used
		if exists {
			m.db.Orders[o.ID] = before
		} else {
			delete(m.db.Orders, o.ID)
		}
		return e
	}
	// Old files are unreferenced only after the new ledger is committed.
	for _, v := range []*marketBlob{before.Input, before.Checkpoint, before.Result} {
		if v != nil && !references(o, v.Hash) {
			os.Remove(m.path(o.ID, v.Hash))
		}
	}
	return nil
}
func references(o marketOrder, hash string) bool {
	for _, v := range []*marketBlob{o.Input, o.Checkpoint, o.Result} {
		if v != nil && v.Hash == hash {
			return true
		}
	}
	return false
}
func (m *marketStore) path(id, hash string) string { return filepath.Join(m.dir, id, hash+".sealed") }
func validKind(k string) bool                      { return k == "video" || k == "code" || k == "project" }
func validText(s string, max int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && len(s) <= max
}
func (a *app) publish(k, title, brief string, budget int64, input *marketBlob, temp string, requestID ...string) (marketOrder, error) {
	return a.createOrder(k, title, brief, budget, input, temp, false, false, nil, requestID...)
}
func (a *app) createOrder(k, title, brief string, budget int64, input *marketBlob, temp string, trial, confidential bool, allowed []string, requestID ...string) (marketOrder, error) {
	var o marketOrder
	if budget < 0 || budget > 100000000 || !validKind(k) || !validText(title, 180) || !validText(brief, 4096) {
		return o, errors.New("请填写需求类型、标题和说明（说明最多 4096 字节）")
	}
	if (k == "project") != (input != nil) {
		return o, errors.New("跑项目需要一个 WASI .wasm 或项目 .zip 文件")
	}
	if input != nil && !(strings.HasSuffix(strings.ToLower(input.Name), ".wasm") || strings.HasSuffix(strings.ToLower(input.Name), ".zip")) {
		return o, errors.New("项目文件须为 .wasm 或 .zip")
	}
	m := &a.market
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.db.Enabled {
		return o, errors.New("请先开启算力市场")
	}
	id := randomID(16)
	if len(requestID) > 0 && requestID[0] != "" {
		id = requestID[0]
		if !hexID(id, 16) {
			return o, errors.New("发布编号无效")
		}
		if prior, ok := m.db.Orders[id]; ok {
			sameFile := prior.Input == nil && input == nil || prior.Input != nil && input != nil && *prior.Input == *input
			if prior.Trial == trial && prior.Confidential == confidential && slices.Equal(prior.Allowed, allowed) && prior.Title == strings.TrimSpace(title) && prior.Brief == strings.TrimSpace(brief) && prior.Kind == k && prior.BudgetCents == budget && sameFile {
				return prior, nil
			}
			return o, errors.New("同一编号的需求内容已改变")
		}
	}
	if len(m.db.Orders) >= marketOrdersLimit {
		return o, errors.New("本机订单已满，请先移除已结束的订单")
	}
	o = marketOrder{Trial: trial, Confidential: confidential, Allowed: allowed, Public: true, BudgetCents: budget, ID: id, Owner: a.id, Kind: k, Title: strings.TrimSpace(title), Brief: strings.TrimSpace(brief), Status: "open", Created: time.Now().Unix(), Revision: 1, Input: input}
	if input != nil {
		if e := m.install(o.ID, temp, input); e != nil {
			return marketOrder{}, e
		}
	}
	if e := m.putLocked(o); e != nil {
		os.RemoveAll(filepath.Join(m.dir, o.ID))
		return marketOrder{}, e
	}
	return o, nil
}
func (m *marketStore) currentLocked(id string) (marketOrder, error) {
	o, ok := m.db.Orders[id]
	if !ok {
		return o, errors.New("订单不存在")
	}
	if o.Status == "running" && o.Until <= time.Now().Unix() {
		o.Status = "open"
		o.Worker = ""
		o.Until = 0
		o.Revision++
		if e := m.putLocked(o); e != nil {
			return o, e
		}
	}
	return o, nil
}
func ownsAttempt(o marketOrder, actor string, p marketPacket) bool {
	return o.Status == "running" && o.Worker == actor && o.Attempt == p.Attempt
}
func (a *app) updateOrder(actor string, p marketPacket) (marketOrder, error) {
	m := &a.market
	m.mu.Lock()
	defer m.mu.Unlock()
	o, e := m.currentLocked(p.ID)
	if e != nil {
		return o, e
	}
	switch p.Op {
	case "take":
		if o.Confidential && !slices.Contains(o.Allowed, actor) {
			return marketOrder{}, errors.New("这台设备未获该保密订单授权")
		}
		if actor == a.id {
			return o, errors.New("请选择其他人发布的需求")
		}
		if o.Status == "running" && o.Worker == actor && p.Revision+1 == o.Revision {
			return o, nil
		}
		if o.Status != "open" || p.Revision != o.Revision {
			return o, errors.New("订单已被领取或更新，请刷新")
		}
		duration := p.Seconds
		if duration == 0 {
			duration = p.Hours * 3600
		}
		if duration < 1 || duration > 24*3600 || p.Hours > 24 || p.Hours < 0 {
			return o, errors.New("请选择 1 至 24 小时")
		}
		o.Worker = actor
		o.Attempt++
		o.Status = "running"
		o.Until = time.Now().Add(time.Duration(duration) * time.Second).Unix()
	case "release":
		if !ownsAttempt(o, actor, p) {
			return o, errors.New("这次接单已失效")
		}
		o.Status = "open"
		o.Worker = ""
		o.Until = 0
	case "accept", "revise", "cancel", "remove", "revoke", "promote":
		if actor != a.id || p.Revision != o.Revision {
			return o, errors.New("只有发布人可处理当前版本")
		}
		switch p.Op {
		case "promote":
			if o.Status != "open" || o.Public {
				return o, errors.New("只能公开尚未发布到广场的待接需求")
			}
			o.Public = true
		case "accept", "revise":
			if o.Status != "review" {
				return o, errors.New("订单尚未交付")
			}
			if p.Op == "accept" {
				o.Status = "done"
			} else {
				o.Status = "open"
				o.Worker = ""
				o.Result = nil
				o.Checkpoint = nil
			}
		case "revoke":
			if o.Status != "running" {
				return o, errors.New("当前没有接单人")
			}
			o.Status = "open"
			o.Worker = ""
			o.Until = 0
		case "cancel":
			if o.Status != "open" {
				return o, errors.New("只能撤回待接订单")
			}
			o.Status = "cancelled"
		case "remove":
			if o.Status != "done" && o.Status != "cancelled" {
				return o, errors.New("请先结束订单")
			}
			delete(m.db.Orders, o.ID)
			if e = m.save(); e != nil {
				m.db.Orders[o.ID] = o
				return o, e
			}
			os.RemoveAll(filepath.Join(m.dir, o.ID))
			return o, nil
		}
	default:
		return o, errors.New("未知订单操作")
	}
	o.Revision++
	return o, m.putLocked(o)
}
func (m *marketStore) catalog() ([]marketOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := []marketOrder{}
	for id := range m.db.Orders {
		o, e := m.currentLocked(id)
		if e != nil {
			return nil, e
		}
		v = append(v, o)
	}
	sort.Slice(v, func(i, j int) bool {
		if v[i].Created == v[j].Created {
			return v[i].ID < v[j].ID
		}
		return v[i].Created > v[j].Created
	})
	return v, nil
}
func (m *marketStore) readBlob(actor string, p marketPacket) (io.ReadCloser, *marketBlob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, e := m.currentLocked(p.ID)
	if e != nil {
		return nil, nil, e
	}
	if actor != o.Owner && !ownsAttempt(o, actor, p) {
		return nil, nil, errors.New("该文件仅供订单参与方使用")
	}
	var b *marketBlob
	switch p.Slot {
	case "input":
		b = o.Input
	case "checkpoint":
		b = o.Checkpoint
	case "result":
		if actor == o.Owner {
			b = o.Result
		}
	}
	if b == nil {
		return nil, nil, errors.New("订单没有这份文件")
	}
	f, e := m.unseal(m.path(o.ID, b.Hash), o.ID+"/"+b.Hash, b.Size)
	return f, b, e
}
func (m *marketStore) canUpload(actor string, p marketPacket) (marketOrder, error) {
	o, e := m.currentLocked(p.ID)
	if e != nil {
		return o, e
	}
	if p.Blob == nil || !safeName(p.Blob.Name) || !hexID(p.Blob.Hash, 32) || p.Blob.Size <= 0 || p.Blob.Size > marketFileLimit {
		return o, errors.New("文件信息无效或超过 128 MiB")
	}
	if o.Trial && (p.Slot == "checkpoint" && p.Blob.Name != "progress.safetensors" || p.Slot == "result" && p.Blob.Name != "video.mp4") {
		return o, errors.New("试用订单只接受标准视频与进度文件")
	}
	if p.Slot != "checkpoint" && p.Slot != "result" {
		return o, errors.New("无效交付类型")
	}
	if p.Slot == "checkpoint" && o.Kind != "video" {
		return o, errors.New("仅视频任务接受进度文件")
	}
	if p.Slot == "checkpoint" && o.Attempt == p.Attempt && o.CheckpointWorker == actor && o.CheckpointAttempt == p.Attempt && o.Checkpoint != nil && o.Checkpoint.Hash == p.Blob.Hash {
		return o, nil
	}
	if p.Slot == "result" && (o.Status == "review" || o.Status == "done") && o.Worker == actor && o.Attempt == p.Attempt && o.Result != nil && o.Result.Hash == p.Blob.Hash {
		return o, nil
	}
	if !ownsAttempt(o, actor, p) {
		return o, errors.New("该执行权已失效")
	}
	return o, nil
}
func (m *marketStore) commitUpload(actor string, p marketPacket, tmp string) (marketOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, e := m.canUpload(actor, p)
	if e != nil {
		return o, e
	}
	if !ownsAttempt(o, actor, p) {
		return o, nil
	}
	if p.Slot == "checkpoint" {
		if e = checkVideoCheckpoint(tmp, o.Brief); e != nil {
			return o, e
		}
	}
	if p.Slot == "result" {
		if e = checkDeliverable(o.Kind, p.Blob.Name, tmp); e != nil {
			return o, e
		}
	}
	if e = m.install(o.ID, tmp, p.Blob); e != nil {
		return o, e
	}
	if p.Slot == "checkpoint" {
		o.Checkpoint = p.Blob
		o.CheckpointWorker = actor
		o.CheckpointAttempt = p.Attempt
		o.Status = "open"
		o.Worker = ""
	} else {
		o.Result = p.Blob
		o.Status = "review"
	}
	o.Until = 0
	o.Revision++
	return o, m.putLocked(o)
}
