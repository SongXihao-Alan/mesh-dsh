package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRestoreScheduleAndImmutableReport(t *testing.T) {
	a := device(t, t.TempDir(), "home")
	if err := a.scheduleAction("schedule-add", schedule{Target: a.id, At: "08:00", Text: "整理日报"}); err != nil {
		t.Fatal(err)
	}
	tomorrow := time.Now().AddDate(0, 0, 1)
	due := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 8, 0, 0, 0, tomorrow.Location())
	a.runSchedules(due)
	a.runSchedules(due)
	view := a.workspace()
	if len(view.Turns) != 1 {
		t.Fatal("duplicate scheduled task")
	}
	ask := view.Turns[0].Ask
	req := json.RawMessage(`{"filename":"报告.md","text":"已核实 37"}`)
	for range 2 {
		if _, err := a.saveReport(ask.ID, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.saveReport(ask.ID, json.RawMessage(`{"filename":"报告.md","text":"覆盖"}`)); err == nil {
		t.Fatal("replaced an immutable report")
	}
	if _, err := a.saveReport(ask.ID, json.RawMessage(`{"filename":"../报告.md","text":"越界"}`)); err == nil {
		t.Fatal("accepted path")
	}
	a.record(event{Kind: "answer", Task: ask.ID, Thread: ask.Thread, Text: "合计 37"})
	a.record(event{Kind: "memory", Task: randomID(16), Text: "人民币"})
	backup := a.workspace()
	if len(backup.Turns[0].Artifacts) != 1 {
		t.Fatal("missing report")
	}
	if n, e := a.restoreWorkspace(&backup); e != nil || n != 0 {
		t.Fatal("in-place restore duplicated the workspace", n, e)
	}
	b := device(t, t.TempDir(), "away")
	if _, e := b.restoreWorkspace(&backup); e != nil {
		t.Fatal(e)
	}
	if n, e := b.restoreWorkspace(&backup); e != nil || n != 0 {
		t.Fatal("repeated restore", n, e)
	}
	v := b.workspace()
	if len(v.Turns) != 1 || v.Turns[0].Status != "done" || v.Turns[0].Ask.Kind != "history" || v.Turns[0].Answer != "合计 37" || len(v.Memories) != 1 {
		t.Fatal("restore changed history")
	}
}
func TestFileOnlyProfileUpgrade(t *testing.T) {
	dir := t.TempDir()
	a := device(t, dir, "旧设备")
	id := a.id
	if err := a.journal.file.Close(); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"Me":"旧设备","Peers":{}}`)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	b := device(t, dir, "旧设备")
	if b.id != id || b.cfg.AgentID == "" || len(b.workspace().Turns) != 0 {
		t.Fatal("failed legacy migration")
	}
}
func TestRevokedIntroductionAndScope(t *testing.T) {
	a, b, c := device(t, t.TempDir(), "A"), device(t, t.TempDir(), "B"), device(t, t.TempDir(), "C")
	trust(t, a, b)
	a.change(func(v *config) error { v.AutoPeers = true; v.AgentPeers[b.id] = true; return nil })
	if e := a.learnRoutes(b.id, nil, []peer{c.local}, true); e != nil || !a.canShare(c.id) || a.canRun(c.id) {
		t.Fatal("introduction or grant boundary", e)
	}
	a.act("remove", action{ID: c.id})
	a.learnRoutes(b.id, nil, []peer{c.local}, true)
	if a.trusted(c.id) {
		t.Fatal("revoked device reappeared")
	}
}

func TestSharedPersonalityMigrationAndRestore(t *testing.T) {
	a := device(t, t.TempDir(), "home")
	profile := agentProfile{Style: "direct", Character: "指出疑点", Work: "提供出处"}
	if _, err := a.saveProfile("all", "小舟", profile); err != nil {
		t.Fatal(err)
	}
	if _, err := a.record(event{Kind: "persona", Text: "阿舟"}); err != nil {
		t.Fatal(err)
	}
	v := a.workspace()
	if v.Profile != profile || v.Name != "阿舟" {
		t.Fatal("legacy rename discarded profile")
	}
	b := device(t, t.TempDir(), "away")
	if _, err := b.restoreBackup(&v, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := b.restoreBackup(&v, nil); n != 0 || err != nil {
		t.Fatalf("repeated restore: %d, %v", n, err)
	}
	if _, err := b.restoreBackup(&workspaceView{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := b.workspace(); got.Profile != profile || got.Name != v.Name {
		t.Fatal("backup migration lost personality")
	}
	if _, err := b.saveProfile("work", "", agentProfile{}); err != nil {
		t.Fatal(err)
	}
	got := b.workspace()
	if got.Profile.Work != "" || got.Profile.Character != profile.Character || got.Name != v.Name {
		t.Fatal("clearing work affected character")
	}
}

func TestRecallOlderProjectAndForget(t *testing.T) {
	a := device(t, t.TempDir(), "one")
	id := randomID(16)
	if _, err := a.record(event{Kind: "memory", Task: id, Text: "山岚项目交付日期是九月七日"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 34; i++ {
		if _, err := a.record(event{Kind: "memory", Task: randomID(16), Text: fmt.Sprintf("杂项记录 %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	prompt := func() string {
		return a.workspace().contextFor(turn{Ask: event{Text: "山岚项目什么时候交付？"}})
	}
	if got := prompt(); !strings.Contains(got, "九月七日") || !strings.Contains(got, "杂项记录 33") {
		t.Fatal("missing relevant or recent memory")
	}
	if _, err := a.record(event{Kind: "forget", Task: id}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt(), "九月七日") {
		t.Fatal("forgotten memory reached model")
	}
}
