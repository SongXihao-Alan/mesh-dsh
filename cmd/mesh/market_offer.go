package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
)

// The worker stores its own time allowance. A publisher's clock or catalogue
// cannot extend the owner's offer or assign work this machine never accepted.
func (a *app) claimMarket(ctx context.Context, owner, kind string, p marketPacket) (marketOrder, error) {
	seconds := p.Seconds
	if seconds == 0 {
		if p.Hours < 1 || p.Hours > 24 {
			return marketOrder{}, errors.New("请选择 1 至 24 小时")
		}
		seconds = p.Hours * 3600
	}
	end := time.Now().Add(time.Duration(seconds) * time.Second).Unix()
	o, err := a.marketRPC(ctx, owner, p, "", nil)
	if err != nil {
		return o, err
	}
	if o.Worker != a.id || o.Status != "running" || o.Until <= time.Now().Unix() || kind != "" && o.Kind != kind {
		return o, errors.New("发布节点返回的执行权与所选需求不一致")
	}
	m := &a.market
	m.mu.Lock()
	if m.db.Claims == nil {
		m.db.Claims = make(map[string]workerLease)
	}
	for key, lease := range m.db.Claims {
		if lease.Until <= time.Now().Unix() {
			delete(m.db.Claims, key)
		}
	}
	key := owner + "/" + o.ID
	lease, known := m.db.Claims[key]
	if known && lease.Attempt == o.Attempt {
		end = min(end, lease.Until)
	}
	m.db.Claims[key] = workerLease{o.Kind, o.Attempt, min(end, o.Until)}
	err = m.save()
	if err != nil {
		if known {
			m.db.Claims[key] = lease
		} else {
			delete(m.db.Claims, key)
		}
	}
	m.mu.Unlock()
	if err != nil {
		_, _ = a.marketRPC(ctx, owner, marketPacket{Op: "release", ID: o.ID, Attempt: o.Attempt}, "", nil)
	}
	return o, err
}

func (a *app) setOffer(hours int, kinds []string, idleOnly bool) error {
	m := &a.market
	if hours < 0 || hours > 24 || len(kinds) > 3 {
		return errors.New("请选择有效时段和类型")
	}
	if hours > 0 {
		if len(kinds) == 0 {
			return errors.New("请勾选愿意自动承接的类型")
		}
		settings, e := m.settings()
		if e != nil {
			return e
		}
		for _, k := range kinds {
			if k != "video" {
				return errors.New("无效任务类型")
			}
			if k == "video" {
				if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
					return errors.New("自动视频任务需要 Apple 芯片 Mac")
				}
				for _, path := range []string{settings.Python, filepath.Join(settings.Weights, "diffusion_pytorch_model.safetensors"), filepath.Join(settings.Source, "wan", "model.py")} {
					if _, e := os.Stat(path); e != nil {
						return errors.New("请先准备并配置万相运行环境")
					}
				}
			}
		}
		if e = m.enable(true); e != nil {
			return e
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	oldEnd, oldKinds, oldIdle := m.db.OfferUntil, m.db.OfferKinds, m.db.IdleOnly
	m.db.IdleOnly = idleOnly
	m.db.OfferUntil = 0
	m.db.OfferKinds = nil
	if hours > 0 {
		m.db.OfferUntil = time.Now().Add(time.Duration(hours) * time.Hour).Unix()
		m.db.OfferKinds = slices.Clone(kinds)
	}
	if e := m.save(); e != nil {
		m.db.IdleOnly = oldIdle
		m.db.OfferUntil = oldEnd
		m.db.OfferKinds = oldKinds
		return e
	}
	return nil
}
func (m *marketStore) offline() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run != nil && m.run.Active {
		return errors.New("请先收回正在执行的任务，等交接完成再下线")
	}
	paused, public := m.db.Paused, m.db.PublicDiscovery
	m.db.PublicDiscovery = false
	m.db.Paused = true
	enabled, kinds, end := m.db.Enabled, m.db.OfferKinds, m.db.OfferUntil
	m.db.Enabled = false
	m.websiteNext = time.Time{}
	m.db.OfferKinds = nil
	m.db.OfferUntil = 0
	if e := m.save(); e != nil {
		m.db.Paused, m.db.PublicDiscovery = paused, public
		m.db.Enabled = enabled
		m.db.OfferKinds = kinds
		m.db.OfferUntil = end
		return e
	}
	if m.public != nil {
		m.public.cancel()
	}
	return nil
}
func (a *app) matchOffer() {
	m := &a.market
	m.mu.Lock()
	end := m.db.OfferUntil
	idleOnly := m.db.IdleOnly
	remaining := end - time.Now().Unix()
	if m.closing || !m.db.Enabled || remaining < 30 || m.run != nil && m.run.Active {
		m.mu.Unlock()
		return
	}
	var available []marketOrder
	for _, orders := range m.cache {
		for _, o := range orders {
			if !eligibleTrial(o) || !slices.Contains(m.db.OfferKinds, o.Kind) {
				continue
			}
			// Reserve the end of the window for handing back video progress.
			if o.Kind == "video" && remaining <= 180 {
				continue
			}
			if o.Status == "open" || o.Status == "running" && o.Worker == a.id {
				if o.Status == "running" {
					lease := m.db.Claims[o.Owner+"/"+o.ID]
					if lease.Attempt != o.Attempt || lease.Kind != o.Kind || lease.Until <= time.Now().Unix() {
						continue
					}
				}
				if m.run != nil && m.run.Owner == o.Owner && m.run.ID == o.ID && m.run.Attempt == o.Attempt && m.run.Phase == "error" {
					continue
				}
				if o.Input != nil && strings.HasSuffix(strings.ToLower(o.Input.Name), ".zip") {
					if _, e := exec.LookPath("docker"); e != nil {
						continue
					}
				}
				available = append(available, o)
			}
		}
	}
	m.mu.Unlock()
	if len(available) == 0 || idleOnly && !computerIsIdle(m.ctxOrBackground()) {
		return
	}
	sort.Slice(available, func(i, j int) bool {
		left, right := available[i], available[j]
		if (left.Worker == a.id) != (right.Worker == a.id) {
			return left.Worker == a.id
		}
		if (left.Checkpoint != nil) != (right.Checkpoint != nil) {
			return left.Checkpoint != nil
		}
		if left.Created == right.Created {
			return left.ID < right.ID
		}
		return left.Created < right.Created
	})
	for _, o := range available {
		newClaim := o.Status == "open"
		if newClaim {
			var e error
			o, e = a.claimMarket(m.ctxOrBackground(), o.Owner, o.Kind, marketPacket{Op: "take", ID: o.ID, Revision: o.Revision, Seconds: int(remaining)})
			if e != nil {
				continue
			}
		}
		if a.startMarket(o, end) == nil {
			return
		}
		r := m.runView()
		if !newClaim || r != nil && r.Active && r.Owner == o.Owner && r.ID == o.ID && r.Attempt == o.Attempt {
			return
		}
		c, cancel := context.WithTimeout(m.ctxOrBackground(), 10*time.Second)
		_, _ = a.marketRPC(c, o.Owner, marketPacket{Op: "release", ID: o.ID, Attempt: o.Attempt}, "", nil)
		cancel()
		return
	}
}
