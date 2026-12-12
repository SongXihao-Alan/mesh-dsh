package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Each device is the sole writer of its sequence. Only its mutually authenticated
// direct connection may introduce that sequence on another member.
type event struct {
	ProfilePart                                         string `json:",omitempty"`
	Style                                               string `json:",omitempty"`
	Character                                           string `json:",omitempty"`
	Work                                                string `json:",omitempty"`
	Depends                                             string `json:",omitempty"`
	Step                                                int    `json:",omitempty"`
	Answer                                              string `json:",omitempty"`
	Author                                              string
	Seq                                                 int
	ID, Kind, Thread, Task, Parent, Target, Text, Label string
	At                                                  time.Time
}
type journal struct {
	mu      sync.RWMutex
	path    string
	authors map[string][]event
	byID    map[string]event
	file    *os.File
	fault   error
	cached  *workspaceView
}

func loadJournal(dir string) (*journal, error) {
	path := filepath.Join(dir, "workspace.jsonl")
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	j := &journal{path: path, authors: map[string][]event{}, byID: map[string]event{}, file: f}
	r := bufio.NewReader(f)
	var end int64
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			if len(line) > 0 {
				err = f.Truncate(end)
				if err != nil {
					f.Close()
					return nil, err
				}
			}
			break
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		var v event
		if err = json.Unmarshal(line, &v); err == nil {
			err = j.check(v)
		}
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("工作区记录损坏（字节 %d）: %w", end, err)
		}
		j.index(v)
		end += int64(len(line))
	}
	_, e = f.Seek(0, io.SeekEnd)
	if e != nil {
		f.Close()
		return nil, e
	}
	return j, nil
}
func (j *journal) index(v event) {
	j.cached = nil
	j.authors[v.Author] = append(j.authors[v.Author], v)
	j.byID[v.ID] = v
	if v.Kind == "plan" {
		steps, _ := planSteps(v)
		for _, step := range steps {
			j.byID[step.ID] = step
		}
	}
}
func (j *journal) check(v event) error {
	if !hexID(v.Author, 32) || !hexID(v.ID, 16) || v.Seq != len(j.authors[v.Author])+1 || len(v.Text) > 100<<10 || len(v.Label) > 256 || v.At.IsZero() {
		return errors.New("记录标识、序号或长度无效")
	}
	if _, ok := j.byID[v.ID]; ok {
		return errors.New("记录标识重复")
	}
	switch v.Kind {
	case "plan":
		steps, e := planSteps(v)
		if e != nil {
			return e
		}
		for _, s := range steps {
			if _, exists := j.byID[s.ID]; exists {
				return errors.New("协作步骤标识重复")
			}
		}
	case "ask", "history":
		if len(v.Answer) > 100<<10 {
			return errors.New("历史回答过长")
		}
		if !hexID(v.Thread, 16) || !hexID(v.Target, 32) || v.Task != v.ID || strings.TrimSpace(v.Text) == "" || v.Parent != "" && !hexID(v.Parent, 16) {
			return errors.New("无效的任务")
		}
	case "artifact", "started", "answer", "failed", "cancelled", "cancel", "trace":
		if !hexID(v.Task, 16) || !hexID(v.Thread, 16) {
			return errors.New("无效的任务更新")
		}
	case "memory", "forget":
		if !hexID(v.Task, 16) {
			return errors.New("无效的记忆")
		}
	case "persona":
		if v.ProfilePart != "" && v.ProfilePart != "character" && v.ProfilePart != "work" && v.ProfilePart != "all" {
			return errors.New("无效的档案更新")
		}
		if err := (agentProfile{v.Style, v.Character, v.Work}).validate(); err != nil {
			return err
		}
		if strings.TrimSpace(v.Text) == "" || len(v.Text) > 120 {
			return errors.New("Agent 名称无效")
		}
	case "archive", "restore":
		if !hexID(v.Thread, 16) {
			return errors.New("无效的会话")
		}
	default:
		return errors.New("不支持的记录类型")
	}
	return nil
}
func (j *journal) appendLocked(v event) error {
	if len(j.byID) >= 200000 {
		return errors.New("本机历史已达到二十万条记录上限，请导出备份")
	}

	if j.fault != nil {
		return j.fault
	}
	if e := j.check(v); e != nil {
		return e
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	b = append(b, '\n')
	if _, e = j.file.Write(b); e == nil {
		e = j.file.Sync()
	}
	if e != nil {
		j.fault = e
		return e
	}
	j.index(v)
	return nil
}
func (a *app) record(v event) (event, error) {
	j := a.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	v.Author = a.id
	if v.ID == "" {
		v.ID = randomID(16)
	}
	v.Seq = len(j.authors[a.id]) + 1
	v.At = time.Now().UTC()
	if v.Kind == "plan" {
		if old, ok := j.byID[v.ID]; ok && old.Author == a.id && old.Kind == "plan" && old.Thread == v.Thread && old.Text == v.Text {
			return old, nil
		}
	}
	if v.Kind == "ask" {
		v.Task = v.ID
		if old, ok := j.byID[v.ID]; ok {
			if old.Author == a.id && old.Kind == "ask" && old.Text == v.Text && old.Target == v.Target && old.Thread == v.Thread && old.Parent == v.Parent {
				return old, nil
			}
			return event{}, errors.New("请求标识重复")
		}
	}
	return v, j.appendLocked(v)
}
func (j *journal) receive(id string, v event) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if v.Author != id {
		return errors.New("记录必须来自创建它的设备")
	}
	if v.Seq > 0 && v.Seq <= len(j.authors[id]) {
		if j.authors[id][v.Seq-1] == v {
			return nil
		}
		return errors.New("设备的记录历史不一致")
	}
	return j.appendLocked(v)
}
func (j *journal) count(id string) int { j.mu.RLock(); defer j.mu.RUnlock(); return len(j.authors[id]) }
func (j *journal) batch(id string, after int) ([]event, error) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	s := j.authors[id]
	if after < 0 || after > len(s) {
		return nil, errors.New("副本水位不匹配")
	}
	return slices.Clone(s[after:min(after+48, len(s))]), nil
}

type attachment struct{ ID, Name string }
type turn struct {
	Artifacts                        []attachment
	Ask                              event
	Status, Answer, Reason, Executor string
	Traces                           []string
	Finished                         time.Time
}
type workspaceView struct {
	Profile    agentProfile
	Name       string
	NameSource string
	Turns      []turn
	Memories   []event
	Archived   map[string]bool
}

func (j *journal) view() workspaceView {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cached != nil {
		return *j.cached
	}
	v := workspaceView{Profile: agentProfile{Style: "balanced"}, Name: "我的 Agent", Turns: []turn{}, Memories: []event{}, Archived: map[string]bool{}}
	all := make([]event, 0, len(j.byID))
	for _, e := range j.byID {
		all = append(all, e)
	}
	slices.SortFunc(all, func(x, y event) int {
		if n := x.At.Compare(y.At); n != 0 {
			return n
		}
		if x.Thread != y.Thread {
			return strings.Compare(x.Thread, y.Thread)
		}
		if x.Step != y.Step {
			return x.Step - y.Step
		}
		return strings.Compare(x.ID, y.ID)
	})
	tasks := map[string]*turn{}
	memory := map[string]event{}
	forgotten := map[string]bool{}
	for _, e := range all {
		if e.Kind == "ask" || e.Kind == "history" {
			t := &turn{Ask: e, Status: "queued"}
			tasks[e.ID] = t
			if e.Kind == "history" {
				t.Status = "done"
				t.Answer = e.Answer
				t.Ask.Answer = ""
				if e.Label != "done" {
					t.Status = "cancelled"
					t.Reason = "从备份恢复的历史任务。 " + e.Answer
					t.Answer = ""
				}
			}
		}
	}
	for _, e := range all {
		switch e.Kind {
		case "persona":
			if e.ProfilePart != "work" {
				v.Name = e.Text
				v.NameSource = e.Author
			}
			if e.ProfilePart == "character" || e.ProfilePart == "all" {
				v.Profile.Style = e.Style
				v.Profile.Character = e.Character
			}
			if e.ProfilePart == "work" || e.ProfilePart == "all" {
				v.Profile.Work = e.Work
			}
		case "archive", "restore":
			v.Archived[e.Thread] = e.Kind == "archive"
		case "memory":
			memory[e.Task] = e
		case "forget":
			forgotten[e.Task] = true
		}
	}
	// Use author sequence for task transitions. A remote timestamp cannot move a final result back to running.
	for _, stream := range j.authors {
		for _, e := range stream {
			t := tasks[e.Task]
			if t == nil || t.Ask.Target != e.Author || t.Ask.Thread != e.Thread {
				continue
			}
			switch e.Kind {
			case "started":
				t.Status = "running"
			case "answer":
				t.Status = "done"
				t.Answer = e.Text
				t.Finished = e.At
			case "failed":
				t.Status = "failed"
				t.Reason = e.Text
				t.Finished = e.At
			case "cancelled":
				t.Status = "cancelled"
				t.Reason = e.Text
			case "artifact":
				if validReport(e.Label) && len(e.Text) <= 64<<10 {
					t.Artifacts = append(t.Artifacts, attachment{e.ID, e.Label})
				}
			case "trace":
				t.Traces = append(t.Traces, e.Text)
			}
		}
	}
	for _, e := range all {
		if e.Kind == "cancel" {
			if t := tasks[e.Task]; t != nil && t.Ask.Author == e.Author && t.Status != "done" && t.Status != "failed" {
				t.Status = "cancelled"
			}
		}
	}
	for _, e := range all {
		if e.Kind == "ask" || e.Kind == "history" {
			v.Turns = append(v.Turns, *tasks[e.ID])
		}
		if e.Kind == "memory" && !forgotten[e.Task] && memory[e.Task].ID == e.ID {
			v.Memories = append(v.Memories, e)
		}
	}
	j.cached = &v
	return v
}
func (view workspaceView) contextFor(t turn) string {
	tasks := map[string]turn{}
	for _, prior := range view.Turns {
		tasks[prior.Ask.ID] = prior
	}
	var prior []turn
	id := t.Ask.Parent
	size := 0
	for len(prior) < 20 && id != "" {
		p, ok := tasks[id]
		if !ok || p.Ask.Thread != t.Ask.Thread {
			break
		}
		n := len(p.Answer) + len(p.Ask.Text)
		if size+n > 64000 {
			break
		}
		size += n
		prior = append(prior, p)
		id = p.Ask.Parent
	}
	slices.Reverse(prior)
	var b strings.Builder
	fmt.Fprintf(&b, "你是用户的个人助手 %q。下面是用户授权共享的历史与资料。只陈述真实的工具结果。\n", view.Name)
	view.Profile.writeContext(&b)
	if len(view.Memories) > 0 {
		b.WriteString("\n长期记忆：\n")
		for _, m := range recall(view.Memories, t.Ask.Text) {
			fmt.Fprintln(&b, m.Text)
		}
	}
	for _, p := range prior {
		fmt.Fprintf(&b, "\n用户：%s\n助手：%s\n", p.Ask.Text, p.Answer)
	}
	if t.Ask.Depends != "" {
		b.WriteString("\n以下是已完成的前置步骤结果：\n")
		for _, id := range strings.Split(t.Ask.Depends, ",") {
			p := tasks[id]
			r := []rune(p.Answer)
			if len(r) > 8000 {
				r = r[:8000]
			}
			fmt.Fprintf(&b, "%s · %s\n%s\n", p.Ask.Label, p.Ask.Text, string(r))
		}
	}
	fmt.Fprintf(&b, "\n本轮用户要求：\n%s", t.Ask.Text)
	return b.String()
}

func (j *journal) attempt(task, author, label string) (event, bool) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	rows := j.authors[author]
	for i := len(rows) - 1; i >= 0; i-- {
		v := rows[i]
		if v.Task == task && v.Label == label && (v.Kind == "started" || v.Kind == "answer" || v.Kind == "failed") {
			return v, true
		}
	}
	return event{}, false
}

func (j *journal) runsToday(author string, now time.Time) int {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	end := start.AddDate(0, 0, 1)
	j.mu.RLock()
	defer j.mu.RUnlock()
	n := 0
	for _, e := range j.authors[author] {
		if e.Kind == "started" && !e.At.Before(start) && e.At.Before(end) {
			n++
		}
	}
	return n
}
