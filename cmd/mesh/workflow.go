package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// One durable, replicated record contains the entire graph. Each device derives
// identical step IDs; a crash cannot leave only half of a graph in the queue.
type stepSpec struct {
	Text, Target string
	After        []int
}

func planSteps(v event) ([]event, error) {
	var steps []stepSpec
	if !hexID(v.Thread, 16) || json.Unmarshal([]byte(v.Text), &steps) != nil || len(steps) < 2 || len(steps) > 8 {
		return nil, errors.New("协作任务需要 2 到 8 个步骤")
	}
	out := make([]event, 0, len(steps))
	for i, s := range steps {
		if strings.TrimSpace(s.Text) == "" || len(s.Text) > 8000 || !hexID(s.Target, 32) || len(s.After) > 7 {
			return nil, errors.New("协作步骤缺少说明或执行设备")
		}
		deps := []string{}
		for _, n := range s.After {
			if n < 0 || n >= i || slices.Contains(deps, out[n].ID) {
				return nil, errors.New("步骤只可依赖已定义的不同前置步骤")
			}
			deps = append(deps, out[n].ID)
		}
		id := fingerprint([]byte(fmt.Sprintf("plan/%s/%s/%d", v.Author, v.ID, i)))[:32]
		out = append(out, event{Kind: "ask", Author: v.Author, ID: id, Task: id, Thread: v.Thread, Target: s.Target, Text: s.Text, At: v.At, Label: fmt.Sprintf("协作步骤 %d/%d", i+1, len(steps)), Depends: strings.Join(deps, ","), Step: i + 1})
	}
	return out, nil
}
func dependencyStatus(t turn, known map[string]turn) (ready, blocked bool) {
	for _, id := range strings.FieldsFunc(t.Ask.Depends, func(r rune) bool { return r == ',' }) {
		p, ok := known[id]
		if !ok {
			return false, false
		}
		switch p.Status {
		case "failed", "cancelled":
			return false, true
		case "done":
		default:
			return false, false
		}
	}
	return true, false
}
func (a *app) newWorkflow(p agentInput) (event, error) {
	if !hexID(p.ID, 16) || !hexID(p.Thread, 16) {
		return event{}, errors.New("无效的协作请求")
	}
	for _, s := range p.Steps {
		if s.Target != a.id && !a.canShare(s.Target) {
			return event{}, errors.New("请选择已共享的执行设备")
		}
	}
	b, err := json.Marshal(p.Steps)
	if err != nil {
		return event{}, err
	}
	return a.record(event{Kind: "plan", ID: p.ID, Thread: p.Thread, Text: string(b)})
}
