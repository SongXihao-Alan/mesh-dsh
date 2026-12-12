package main

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// A rule has one owner (the creating device). A date-derived idempotency key prevents
// duplicate runs on repeated ticks, resume from sleep, and restart after a write.
type schedule struct {
	ID, Text, Target, At, From, Last string
	Enabled                          bool
}

func (a *app) scheduleAction(op string, p schedule) error {
	if op == "schedule-add" {
		_, err := time.Parse("15:04", p.At)
		p.Text = strings.TrimSpace(p.Text)
		if err != nil || len(p.At) != 5 || p.Text == "" || len(p.Text) > 48000 {
			return errors.New("请填写有效的时间与任务说明")
		}
		if p.Target == "" {
			p.Target = a.id
		}
		if p.Target != a.id && !a.canShare(p.Target) {
			return errors.New("请选择本机或已共享设备")
		}
		now := time.Now()
		p.From = now.Format("2006-01-02")
		if now.Format("15:04") > p.At {
			p.From = now.AddDate(0, 0, 1).Format("2006-01-02")
		}
		p.ID = randomID(16)
		p.Enabled = true
		p.Last = ""
	}
	return a.change(func(c *config) error {
		if op == "schedule-add" {
			if len(c.Schedules) >= 40 {
				return errors.New("最多可保存 40 个定时任务")
			}
			c.Schedules = append(c.Schedules, p)
			return nil
		}
		at := slices.IndexFunc(c.Schedules, func(x schedule) bool { return x.ID == p.ID })
		if at < 0 {
			return errors.New("规则不存在")
		}
		if op == "schedule-remove" {
			c.Schedules = slices.Delete(c.Schedules, at, at+1)
		} else {
			c.Schedules[at].Enabled = p.Enabled
		}
		return nil
	})
}
func (a *app) runSchedules(now time.Time) {
	today, hour := now.Format("2006-01-02"), now.Format("15:04")
	a.mu.Lock()
	rules := slices.Clone(a.cfg.Schedules)
	a.mu.Unlock()
	for _, r := range rules {
		if !r.Enabled || today < r.From || today <= r.Last || hour < r.At || r.Target != a.id && !a.canShare(r.Target) {
			continue
		}
		id := fingerprint([]byte("scheduled/" + a.id + "/" + r.ID + "/" + today))[:32]
		_, err := a.record(event{Kind: "ask", ID: id, Thread: r.ID, Text: r.Text, Target: r.Target, Label: "定时任务"})
		if err == nil {
			a.change(func(c *config) error {
				for i := range c.Schedules {
					if c.Schedules[i].ID == r.ID {
						c.Schedules[i].Last = today
					}
				}
				return nil
			})
		}
	}
}
