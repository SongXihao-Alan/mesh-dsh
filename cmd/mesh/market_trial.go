package main

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const trialDescription = "832 × 480 · 约 2 秒 · 16 帧/秒"

func (a *app) trustedMarketDevices() []publicNode {
	a.mu.Lock()
	defer a.mu.Unlock()
	nodes := []publicNode{}
	for id, p := range a.cfg.Peers {
		if !a.cfg.Blocked[id] {
			nodes = append(nodes, publicNode{ID: id, Name: p.Name})
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes
}
func (a *app) publishVideo(p marketInput) (marketOrder, error) {
	if !validTrialTitle(p.Title) {
		return marketOrder{}, errors.New("公开标题须为一行短句")
	}
	if p.Kind != "video" || p.BudgetCents != 0 {
		return marketOrder{}, errors.New("公开试用只开放免费 AI 视频订单")
	}
	ids := slices.Clone(p.Allowed)
	sort.Strings(ids)
	ids = slices.Compact(ids)
	if p.Confidential != (len(ids) > 0) || len(ids) > marketPeerLimit {
		return marketOrder{}, errors.New("请为保密订单选择可信设备")
	}
	trusted := a.trustedMarketDevices()
	for _, id := range ids {
		if !slices.ContainsFunc(trusted, func(n publicNode) bool { return n.ID == id }) {
			return marketOrder{}, errors.New("名单中含有未配对或已移除的设备")
		}
	}
	if e := a.market.enable(true); e != nil {
		return marketOrder{}, e
	}
	return a.createOrder("video", p.Title, p.Brief, 0, nil, "", true, p.Confidential, ids, p.ID)
}
func (a *app) permittedTrial(o marketOrder, actor string) bool {
	if !o.Trial || o.Kind != "video" || o.BudgetCents != 0 {
		return false
	}
	if !o.Confidential {
		return true
	}
	if !slices.Contains(o.Allowed, actor) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.cfg.Peers[actor]
	return ok && !a.cfg.Blocked[actor]
}
func viewForWorker(o marketOrder, actor string) marketOrder {
	o.Allowed = nil
	if o.Worker != actor || o.Status != "running" {
		o.Brief = trialDescription
		o.Checkpoint = nil
		o.CheckpointWorker = ""
		o.CheckpointAttempt = 0
	}
	return o
}
func eligibleTrial(o marketOrder) bool {
	return o.Trial && o.Kind == "video" && o.Public && o.BudgetCents == 0 && o.Input == nil
}
func validTrialTitle(s string) bool {
	return validText(s, 180) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (a *app) pairedMarketContacts() map[string]peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]peer, len(a.cfg.Peers))
	for id, p := range a.cfg.Peers {
		if !a.cfg.Blocked[id] {
			out[id] = p
		}
	}
	return out
}
func (a *app) marketContactByID(id string) (peer, error) {
	if p, ok := a.pairedMarketContacts()[id]; ok {
		return p, nil
	}
	return a.market.contact(id)
}
