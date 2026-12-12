package main

import (
	"errors"
	"strings"
)

// Restored turns are inert transcript entries. A restore that is interrupted can
// be repeated; deterministic identifiers also preserve branches and cancellations.
func (a *app) restoreWorkspace(v *workspaceView) (int, error) {
	if v == nil || len(v.Turns)+len(v.Memories) > 10000 {
		return 0, errors.New("备份格式无效或超过一万条记录")
	}
	id := func(kind, value string) string {
		return fingerprint([]byte("mesh/import/v1/" + kind + "/" + value))[:32]
	}
	current := a.workspace()
	turns := map[string]turn{}
	threads := map[string]string{}
	memories := map[string]bool{}
	for _, t := range current.Turns {
		turns[t.Ask.ID] = t
		threads[t.Ask.Thread] = t.Ask.Thread
	}
	for _, m := range current.Memories {
		memories[m.Task] = true
	}
	threadID := func(v string) string {
		if existing := threads[v]; existing != "" {
			return existing
		}
		return id("thread", v)
	}
	var events []event
	for _, t := range v.Turns {
		if !hexID(t.Ask.Thread, 16) || !hexID(t.Ask.ID, 16) || t.Ask.Parent != "" && !hexID(t.Ask.Parent, 16) || len(t.Ask.Text) > 48000 || len(t.Answer) > 100<<10 || len(t.Reason) > 5000 || strings.TrimSpace(t.Ask.Text) == "" {
			return 0, errors.New("备份含有无效会话")
		}
		if _, exists := turns[t.Ask.ID]; exists {
			continue
		}
		task, thread := id("turn", t.Ask.ID), threadID(t.Ask.Thread)
		parent := ""
		if t.Ask.Parent != "" {
			parent = id("turn", t.Ask.Parent)
			if _, exists := turns[t.Ask.Parent]; exists {
				parent = t.Ask.Parent
			}
		}
		result := t.Answer
		if result == "" {
			result = t.Reason
		}
		events = append(events, event{Kind: "history", ID: task, Task: task, Thread: thread, Parent: parent, Target: a.id, Text: t.Ask.Text, Answer: result, Label: t.Status})
	}
	for _, m := range v.Memories {
		if !hexID(m.Task, 16) || len(m.Text) > 4096 || strings.TrimSpace(m.Text) == "" {
			return 0, errors.New("备份含有无效记忆")
		}
		if memories[m.Task] {
			continue
		}
		mid := id("memory", m.Task)
		events = append(events, event{Kind: "memory", ID: mid, Task: mid, Text: m.Text})
	}
	for thread, archived := range v.Archived {
		if archived && hexID(thread, 16) && !current.Archived[threadID(thread)] {
			events = append(events, event{Kind: "archive", Thread: threadID(thread), ID: id("archive", thread)})
		}
	}
	count := 0
	for _, ev := range events {
		a.journal.mu.RLock()
		_, present := a.journal.byID[ev.ID]
		a.journal.mu.RUnlock()
		if present {
			continue
		}
		if _, err := a.record(ev); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

type portableReport struct{ Task, Name, Text string }

func (a *app) backupData() object {
	v := a.workspace()
	var reports []portableReport
	j := a.journal
	j.mu.RLock()
	for _, t := range v.Turns {
		for _, f := range t.Artifacts {
			e := j.byID[f.ID]
			reports = append(reports, portableReport{t.Ask.ID, f.Name, e.Text})
		}
	}
	j.mu.RUnlock()
	return object{"Version": 1, "Workspace": v, "Reports": reports}
}
func (a *app) restoreBackup(v *workspaceView, reports []portableReport) (int, error) {
	for _, r := range reports {
		if !hexID(r.Task, 16) || !validReport(r.Name) || len(r.Text) > 64<<10 {
			return 0, errors.New("备份中的报告格式无效")
		}
	}
	if v != nil && v.Profile.Style != "" {
		if err := v.Profile.validate(); err != nil {
			return 0, err
		}
		if strings.TrimSpace(v.Name) == "" || len(v.Name) > 120 {
			return 0, errors.New("备份中的名称无效")
		}
	}
	n, e := a.restoreWorkspace(v)
	if e != nil {
		return n, e
	}
	if v.Profile.Style != "" {
		cur := a.journal.view()
		if cur.Name != v.Name || cur.Profile != v.Profile {
			if _, err := a.saveProfile("all", v.Name, v.Profile); err != nil {
				return n, err
			}
			n++
		}
	}
	for _, r := range reports {
		task := fingerprint([]byte("mesh/import/v1/turn/" + r.Task))[:32]
		j := a.journal
		j.mu.RLock()
		original := j.byID[r.Task]
		t := j.byID[task]
		j.mu.RUnlock()
		if original.ID != "" {
			t = original
		}
		if t.Target != a.id {
			continue
		}
		key := fingerprint([]byte("artifact/" + a.id + "/" + t.ID + "/" + r.Name))[:32]
		j.mu.RLock()
		_, exists := j.byID[key]
		j.mu.RUnlock()
		if exists {
			continue
		}
		if _, e = a.record(event{Kind: "artifact", ID: key, Task: t.ID, Thread: t.Thread, Label: r.Name, Text: r.Text}); e != nil {
			return n, e
		}
		n++
	}
	return n, nil
}
