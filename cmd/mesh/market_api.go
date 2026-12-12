package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"strings"
	"time"
)

type marketInput struct {
	Confidential                        bool
	Allowed                             []string
	Owner, ID, Card, Kind, Title, Brief string
	Hours, Attempt, Revision            int
	BudgetCents                         int64
	Kinds                               []string
	IdleOnly                            bool
	Settings                            marketSettings
}
type publicNode struct {
	ID, Name string
	Seen     int64
}

func (a *app) marketState() (any, error) {
	m := &a.market
	orders, e := m.catalog()
	if e != nil {
		return nil, e
	}
	paired := a.pairedMarketContacts()
	nodes := []publicNode{}
	m.mu.Lock()
	enabled := m.db.Enabled
	offerUntil := m.db.OfferUntil
	idleOnly := m.db.IdleOnly
	siteStatus := m.websiteStatus
	offerKinds := append([]string(nil), m.db.OfferKinds...)
	discovery := "offline"
	if enabled {
		discovery = "searching"
		if m.public != nil {
			discovery = m.public.state
		} else if time.Now().Before(m.retryDiscovery) {
			discovery = "limited"
		}
	}
	members := m.membersLocked()
	for id, p := range paired {
		members[id] = p
	}
	for id, p := range members {
		seen := int64(0)
		if t := m.seen[id]; !t.IsZero() {
			seen = t.Unix()
		}
		nodes = append(nodes, publicNode{id, p.Name, seen})
		orders = append(orders, m.cache[id]...)
	}
	m.mu.Unlock()
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].Created == orders[j].Created {
			return orders[i].ID < orders[j].ID
		}
		return orders[i].Created > orders[j].Created
	})
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	s, e := m.settings()
	if e != nil {
		return nil, e
	}
	return map[string]any{"Enabled": enabled, "Discovery": discovery, "Self": a.id, "Card": marketCard(*a.localPeer()), "Nodes": nodes, "Trusted": a.trustedMarketDevices(), "Website": trialSite, "WebsiteStatus": siteStatus, "Orders": orders, "Runner": m.runView(), "Settings": s, "VideoSetup": m.setupView(), "OfferUntil": offerUntil, "OfferKinds": offerKinds, "IdleOnly": idleOnly}, nil
}
func (a *app) marketAction(op string, p marketInput) (any, error) {
	m := &a.market
	switch op {
	case "enter":
		m.mu.Lock()
		paused := m.db.Paused
		m.mu.Unlock()
		if paused {
			return nil, nil
		}
		fallthrough
	case "enable":
		if err := m.enable(true); err != nil {
			return nil, err
		}
		a.startPlaza()
		return nil, nil
	case "offer":
		return nil, a.setOffer(p.Hours, p.Kinds, p.IdleOnly)
	case "offline":
		return nil, m.offline()
	case "prepare-video":
		return nil, m.prepareVideo()
	case "settings":
		return nil, m.configure(p.Settings)
	case "join":
		n, e := marketContact(p.Card)
		if e != nil {
			return nil, e
		}
		if n.ID == a.id {
			return nil, errors.New("这是本机的连接码")
		}
		if e = m.enable(false); e != nil {
			return nil, e
		}
		return nil, a.listMarket(n)
	case "publish":
		return a.publishVideo(p)
	case "reclaim":
		if e := a.setOffer(0, nil, false); e != nil {
			return nil, e
		}
		return nil, a.reclaim(p.Owner, p.ID)
	}
	if !m.enabled() || !hexID(p.ID, 16) || !hexID(p.Owner, 32) {
		return nil, errors.New("无效的订单")
	}
	msg := marketPacket{Op: op, ID: p.ID, Attempt: p.Attempt, Revision: p.Revision, Hours: p.Hours}
	if p.Owner == a.id {
		return a.updateOrder(a.id, msg)
	}
	if op == "take" || op == "release" {
		if op == "take" {
			return a.claimMarket(m.ctxOrBackground(), p.Owner, p.Kind, msg)
		}
		if op == "release" {
			if v := m.runView(); v != nil && v.Active && v.ID == p.ID && v.Owner == p.Owner {
				return nil, errors.New("请先收回正在使用的算力")
			}
		}
		return a.marketRPC(m.ctxOrBackground(), p.Owner, msg, "", nil)
	}
	if op == "run" {
		n, e := a.marketContactByID(p.Owner)
		if e != nil {
			return nil, e
		}
		if e = a.listMarket(n); e != nil {
			return nil, e
		}
		m.mu.Lock()
		var job marketOrder
		for _, o := range m.cache[p.Owner] {
			if o.ID == p.ID {
				job = o
				break
			}
		}
		m.mu.Unlock()
		if job.Attempt != p.Attempt || job.Until <= time.Now().Unix() {
			return nil, errors.New("执行权已到期")
		}
		return nil, a.startMarket(job, 0)
	}
	return nil, errors.New("未知市场操作")
}
func (u *ui) marketHTTP(w http.ResponseWriter, r *http.Request) {
	a := u.a
	m := &a.market
	op := r.URL.Query().Get("op")
	var result any
	var e error
	switch {
	case r.Method == "GET" && op == "":
		result, e = a.marketState()
	case r.Method == "GET" && op == "download":
		p := marketPacket{ID: r.URL.Query().Get("id"), Slot: r.URL.Query().Get("slot")}
		var f io.ReadCloser
		var b *marketBlob
		owner := r.URL.Query().Get("owner")
		if owner == "" || owner == a.id {
			f, b, e = m.readBlob(a.id, p)
		} else {
			var o marketOrder
			m.mu.Lock()
			for _, v := range m.cache[owner] {
				if v.ID == p.ID {
					o = v
					break
				}
			}
			m.mu.Unlock()
			if !ownsAttempt(o, a.id, marketPacket{Attempt: o.Attempt}) {
				e = errors.New("只有接单人可下载输入")
				break
			}
			if p.Slot == "input" {
				b = o.Input
			} else if p.Slot == "checkpoint" {
				b = o.Checkpoint
			}
			if b == nil {
				e = errors.New("订单没有该文件")
				break
			}
			var tmp *os.File
			tmp, e = os.CreateTemp(m.dir, ".fetch-")
			f = tmp
			if e != nil {
				break
			}
			defer os.Remove(tmp.Name())
			defer f.Close()
			p.Attempt = o.Attempt
			p.Op = "get"
			p.Blob = b
			_, e = a.marketRPC(r.Context(), owner, p, "", tmp)
			if e == nil {
				_, e = tmp.Seek(0, 0)
			}
		}
		if e == nil {
			defer f.Close()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.Name}))
			w.Header().Set("Content-Length", fmt.Sprint(b.Size))
			_, _ = io.CopyN(w, f, b.Size)
			return
		}
	case r.Method == "POST" && (op == "publish-file" || op == "deliver"):
		if op == "publish-file" {
			e = errors.New("公测试用只开放文字生成视频")
			break
		}
		r.Body = http.MaxBytesReader(w, r.Body, marketFileLimit+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			e = err
			break
		}
		fields := map[string]string{}
		var tmp string
		var b *marketBlob
		for i := 0; ; i++ {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				e = err
				break
			}
			if i > 8 {
				e = errors.New("表单字段过多")
				break
			}
			if part.FormName() == "file" && b == nil {
				tmp, b, e = stagedBlob(m.dir, part.FileName(), part, marketFileLimit)
				if e != nil {
					break
				}
				defer os.Remove(tmp)
			} else {
				val, err := io.ReadAll(io.LimitReader(part, 4097))
				if err != nil || len(val) > 4096 {
					e = errors.New("字段过长")
					break
				}
				fields[part.FormName()] = string(val)
			}
			part.Close()
		}
		if e != nil {
			break
		}
		if b == nil {
			e = errors.New("请添加文件")
			break
		}

		var p marketInput
		if e = json.Unmarshal([]byte(fields["order"]), &p); e != nil {
			break
		}
		if !hexID(p.ID, 16) || !hexID(p.Owner, 32) || !m.enabled() {
			e = errors.New("无效订单")
			break
		}
		if e = checkTrialMP4(tmp); e != nil {
			break
		}
		b.Name = "video.mp4"
		result, e = a.marketRPC(r.Context(), p.Owner, marketPacket{Op: "upload", ID: p.ID, Attempt: p.Attempt, Slot: "result", Blob: b}, tmp, nil)
	case r.Method == "POST":
		var p marketInput
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&p)
		if err != nil {
			e = err
			break
		}
		result, e = a.marketAction(op, p)
	default:
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func validMarketOrder(o marketOrder, owner string) bool {
	if o.BudgetCents < 0 || o.BudgetCents > 100000000 || o.Owner != owner || !hexID(owner, 32) || !hexID(o.ID, 16) || !validKind(o.Kind) || !validText(o.Title, 180) || !validText(o.Brief, 4096) || o.Revision < 1 || o.Attempt < 0 {
		return false
	}
	if (o.Kind == "project") != (o.Input != nil) || o.Checkpoint != nil && o.Kind != "video" {
		return false
	}
	for _, b := range []*marketBlob{o.Input, o.Checkpoint, o.Result} {
		if b != nil && (!safeName(b.Name) || !hexID(b.Hash, 32) || b.Size <= 0 || b.Size > marketFileLimit) {
			return false
		}
	}
	if o.Input != nil {
		ext := strings.ToLower(filepath.Ext(o.Input.Name))
		if ext != ".wasm" && ext != ".zip" {
			return false
		}
	}
	switch o.Status {
	case "open", "cancelled":
		return o.Worker == "" && o.Until == 0
	case "running":
		return hexID(o.Worker, 32) && o.Attempt > 0 && o.Until > 0
	case "review", "done":
		return hexID(o.Worker, 32) && o.Result != nil && o.Until == 0
	}
	return false
}
func checkDeliverable(kind, name, file string) error {
	if kind != "video" {
		return nil
	}
	if !strings.EqualFold(filepath.Ext(name), ".mp4") {
		return errors.New("视频需求请交付 MP4 文件")
	}
	return checkTrialMP4(file)
}
