package main

import (
	"strings"
	"testing"
)

func TestMajorityRecovery(t *testing.T) {
	ids := []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)}
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	peers := make([]*coordination, 3)
	start := func(i int) {
		q := new(coordination)
		if err := q.init(dirs[i], ids[i], "test", ids); err != nil {
			t.Fatal(err)
		}
		peers[i] = q
	}
	for i := range peers {
		start(i)
	}
	link := func(nodes ...int) {
		for round := 0; round < 5; round++ {
			for _, i := range nodes {
				for _, j := range nodes {
					if i == j {
						continue
					}
					g, m := peers[i].batchFor(ids[j])
					if err := peers[j].receive(ids[i], g, m); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	advance := func(steps int, nodes ...int) {
		for range steps {
			for _, i := range nodes {
				peers[i].tick()
			}
			link(nodes...)
		}
	}
	advance(75, 0, 1, 2)
	task := strings.Repeat("4", 32)
	peers[0].propose(proposal{Op: "claim", Task: task})
	link(0, 1, 2)
	first, valid := peers[0].job(task)
	if !valid || first.Owner != ids[0] {
		t.Fatal("first claim missing", first)
	}
	advance(70, 1, 2)
	peers[1].propose(proposal{Op: "claim", Task: task})
	link(1, 2)
	second, valid := peers[2].job(task)
	if !valid || second.Owner != ids[1] || second.Fence <= first.Fence {
		t.Fatal("takeover missing", second)
	}
	peers[0].propose(proposal{Op: "done", Task: task, Fence: first.Fence, Text: "stale"})
	peers[1].propose(proposal{Op: "done", Task: task, Fence: second.Fence, Text: "chosen"})
	link(1, 2)
	advance(30, 0, 1, 2)
	peers[0].propose(proposal{Op: "done", Task: task, Fence: first.Fence, Text: "stale"})
	link(0, 1, 2)
	for i := range peers {
		start(i)
		j, _ := peers[i].job(task)
		if j.Result != "chosen" || j.Owner != ids[1] {
			t.Fatalf("node %d after restart: %+v", i, j)
		}
	}
	advance(45, 0)
	peers[0].propose(proposal{Op: "claim", Task: strings.Repeat("5", 32)})
	advance(20, 0)
	if j, ok := peers[0].job(strings.Repeat("5", 32)); ok || j.Owner != "" {
		t.Fatal("minority acquired task")
	}
}
