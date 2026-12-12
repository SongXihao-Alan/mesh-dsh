package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type liveJob struct {
	token                          string
	cancel                         context.CancelFunc
	source, library, page, partial string
	calls                          int
	fence                          uint64
}
type jobWorker struct {
	mu           sync.Mutex
	run          map[string]*liveJob
	key, control string
	waiting      sync.WaitGroup
}

func (a *app) canRun(source string) bool {
	if source == a.id {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.AgentPeers[source] && a.cfg.JobPeers[source]
}
func (a *app) startWorker(control string) {
	a.worker.run = map[string]*liveJob{}
	a.worker.control = control
	if a.cfg.Model.Remember {
		a.worker.key, _ = vault(a.dir, credentialID(a.id, a.cfg.Model), "get", "")
	}
	entries, _ := os.ReadDir(a.dir)
	for _, f := range entries {
		if f.IsDir() && strings.HasPrefix(f.Name(), ".run-") {
			os.RemoveAll(filepath.Join(a.dir, f.Name()))
		}
	}
	for _, t := range a.journal.view().Turns {
		if t.Ask.Target == a.id && t.Status == "running" {
			a.record(event{Kind: "failed", Task: t.Ask.ID, Thread: t.Ask.Thread, Text: "执行设备已重启，先前运行已中断。可以从此处继续。"})
		}
	}
}
func (a *app) stopWorker() {
	w := &a.worker
	w.mu.Lock()
	for _, job := range w.run {
		job.cancel()
	}
	w.mu.Unlock()
	w.waiting.Wait()
}
func (a *app) dispatch() {
	v := a.workspace()
	w := &a.worker
	a.mu.Lock()
	m, parallel, library, page, skill := a.cfg.Model, a.cfg.Parallel, a.cfg.Library, a.cfg.Page, a.cfg.Skill
	extensions := append([]extension{}, a.cfg.Extensions...)
	a.mu.Unlock()
	if parallel < 1 {
		parallel = 1
	}
	known := map[string]turn{}
	for _, t := range v.Turns {
		known[t.Ask.ID] = t
	}
	today := a.journal.runsToday(a.id, time.Now())
	budget := m.DailyRuns
	if budget == 0 {
		budget = 100
	}
	for _, t := range v.Turns {
		auto := t.Ask.Target == autoDevice
		if !auto && t.Ask.Target != a.id {
			continue
		}
		allowed := a.canRun(t.Ask.Author)
		w.mu.Lock()
		active := w.run[t.Ask.ID]
		if active != nil {
			if auto {
				d, valid := a.coord.job(t.Ask.ID)
				if !valid || d.Fence != active.fence {
					active.cancel()
				} else if allowed && t.Status != "cancelled" {
					a.coord.propose(proposal{Op: "renew", Task: t.Ask.ID, Fence: active.fence})
				}
			}
			if !allowed || t.Status == "cancelled" {
				active.cancel()
			}
			w.mu.Unlock()
			continue
		}
		ready := t.Status == "queued" || auto && t.Status == "running"
		if t.Ask.Parent != "" {
			p, found := known[t.Ask.Parent]
			ready = ready && found && p.Ask.Thread == t.Ask.Thread && p.Status != "queued" && p.Status != "running"
		}
		if ready && t.Ask.Depends != "" {
			ok, blocked := dependencyStatus(t, known)
			ready = ok
			if blocked {
				a.record(event{Kind: "failed", Task: t.Ask.ID, Thread: t.Ask.Thread, Text: "前置步骤未完成，已停止此步骤。"})
			}
		}
		if !ready || len(w.run) >= parallel {
			w.mu.Unlock()
			continue
		}
		if !allowed || today >= budget {
			w.mu.Unlock()
			continue
		}
		key := w.key
		if m.Model == "" || key == "" && m.Provider != "ollama" && m.Provider != "compatible" {
			w.mu.Unlock()
			continue
		}
		if key == "" {
			key = "local"
		}
		label := m.Model
		var fence uint64
		jobLibrary, jobPage := library, page
		var localExtensions []extension
		if t.Ask.Author == a.id && !auto {
			localExtensions = extensions
		}
		if auto {
			jobLibrary, jobPage = "", ""
			d, valid := a.coord.job(t.Ask.ID)
			if !valid {
				a.coord.propose(proposal{Op: "claim", Task: t.Ask.ID})
				w.mu.Unlock()
				continue
			}
			if d.Owner != a.id {
				w.mu.Unlock()
				continue
			}
			fence = d.Fence
			label = fmt.Sprintf("lease-%d", fence)
			if prev, ok := a.journal.attempt(t.Ask.ID, a.id, label); ok {
				op := ""
				if prev.Kind == "answer" {
					op = "done"
				} else if prev.Kind == "failed" {
					op = "failed"
				}
				if op != "" {
					a.coord.propose(proposal{Op: op, Task: t.Ask.ID, Fence: fence, Text: prev.Text})
				}
				w.mu.Unlock()
				continue
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		live := &liveJob{token: randomID(32), source: t.Ask.Author, fence: fence, library: jobLibrary, page: jobPage, cancel: cancel}
		if _, e := a.record(event{Kind: "started", Thread: t.Ask.Thread, Task: t.Ask.ID, Label: label}); e != nil {
			cancel()
			w.mu.Unlock()
			continue
		}
		today++
		w.run[t.Ask.ID] = live
		w.waiting.Add(1)
		w.mu.Unlock()
		go func(t turn, key string) {
			defer w.waiting.Done()
			defer cancel()
			defer func() { w.mu.Lock(); delete(w.run, t.Ask.ID); w.mu.Unlock() }()
			prompt := v.contextFor(t)
			if skill != "" {
				prompt = "用户配置的工作说明：\n" + skill + "\n" + prompt
			}
			text, e := runDSH(ctx, m, key, a.dir, w.control, live.token, t.Ask.ID, prompt, !auto, localExtensions, func(s string) { w.mu.Lock(); live.partial = s; w.mu.Unlock() })
			end := event{Kind: "answer", Thread: t.Ask.Thread, Task: t.Ask.ID, Label: label, Text: text}
			if e != nil || !a.canRun(t.Ask.Author) {
				end.Kind = "failed"
				end.Text = "执行授权已撤销"
				if e != nil {
					end.Text = redact(e.Error(), key, live.token)
				}
			}
			if len(end.Text) > 96000 {
				end.Text = string([]rune(end.Text)[:min(len([]rune(end.Text)), 23000)]) + "\n[输出已达到本轮保存上限]"
			}
			if !auto && errors.Is(e, context.Canceled) {
				end.Kind = "cancelled"
				end.Text = "执行已停止"
			}
			if _, err := a.record(end); err == nil && auto {
				op := "done"
				if end.Kind != "answer" {
					op = "failed"
				}
				a.coord.propose(proposal{Op: op, Task: t.Ask.ID, Fence: fence, Text: end.Text})
			}
		}(t, key)
	}
}
func (a *app) jobTool(r *http.Request) (any, error) {
	tok := r.Header.Get("X-Mesh-Job")
	w := &a.worker
	w.mu.Lock()
	var job *liveJob
	var id string
	for k, v := range w.run {
		if sameToken(tok, v.token) {
			job = v
			id = k
			break
		}
	}
	w.mu.Unlock()
	a.mu.Lock()
	currentLib, currentPage := a.cfg.Library, a.cfg.Page
	a.mu.Unlock()
	if job == nil || job.library != currentLib || job.page != currentPage || !a.canRun(job.source) {
		return nil, errors.New("任务能力已失效")
	}
	var p struct {
		Name      string
		Arguments json.RawMessage
	}
	if e := json.NewDecoder(io.LimitReader(r.Body, 100<<10)).Decode(&p); e != nil {
		return nil, e
	}
	a.mu.Lock()
	infoAllowed := a.cfg.DeviceInfo
	a.mu.Unlock()
	tools := []capability{capDef("save_report", "仅在用户要求保存报告或生成文件时，为本次任务保存新的 Markdown 或文本文件。", map[string]string{"filename": "以 .md 或 .txt 结尾的文件名", "text": "完整的报告正文"}, "filename", "text")}
	if infoAllowed {
		tools = append(tools, capDef("device_status", "查询本任务执行电脑的操作系统、处理器和内存信息。", map[string]string{}))
	}
	if job.library != "" {
		tools = append(tools, libraryTools...)
		if a.id == job.source {
			tools = append(tools, capDef("device_list", "列出可接收文件的个人设备。", map[string]string{}), capDef("send_file", "用户要求发送文件时，从授权目录向指定个人设备投递。", map[string]string{"path": "相对文件路径", "device": "device_list 中的完整设备指纹"}, "path", "device"))
		} else {
			tools = append(tools, capDef("return_file", "将授权目录中的文件发回任务发起设备。", map[string]string{"path": "相对文件路径"}, "path"))
		}
	}
	if job.page != "" {
		tools = append(tools, capDef("read_service", "读取本机用户登记的网页服务内容。", map[string]string{}))
	}
	if p.Name == "" {
		return tools, nil
	}
	valid := false
	for _, t := range tools {
		if t.Name == p.Name {
			valid = true
		}
	}
	if !valid {
		return nil, errors.New("工具未获本机授权")
	}
	w.mu.Lock()
	job.calls++
	count := job.calls
	w.mu.Unlock()
	if count > 16 {
		return nil, errors.New("本轮工具调用已达上限")
	}
	var out string
	var e error
	if p.Name == "device_status" {
		out, e = deviceStatus()
	} else if p.Name == "device_list" {
		a.mu.Lock()
		members := map[string]string{}
		for k, d := range a.cfg.Peers {
			if a.cfg.AgentPeers[k] {
				members[k] = d.Name
			}
		}
		a.mu.Unlock()
		b, _ := json.Marshal(members)
		out = string(b)
	} else if p.Name == "send_file" {
		var dst struct{ Device string }
		if json.Unmarshal(p.Arguments, &dst) != nil || !a.canShare(dst.Device) {
			e = errors.New("请选择已共享的个人设备")
		} else {
			out, e = a.returnFile(job.library, dst.Device, p.Arguments)
		}
	} else if p.Name == "save_report" {
		out, e = a.saveReport(id, p.Arguments)
	} else if p.Name == "return_file" {
		out, e = a.returnFile(job.library, job.source, p.Arguments)
	} else if p.Name == "read_service" {
		out, e = registeredPage(job.page)
	} else {
		out, e = libraryCall(job.library, p.Name, p.Arguments)
	}
	j := a.journal
	j.mu.RLock()
	ask := j.byID[id]
	j.mu.RUnlock()
	status := "完成"
	if e != nil {
		status = "失败"
	}
	a.record(event{Kind: "trace", Task: id, Thread: ask.Thread, Text: p.Name + " · " + status})
	return out, e
}
func serveTaskTools() error {
	endpoint, token := os.Getenv("MESH_TASK_URL"), os.Getenv("MESH_TASK_TOKEN")
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || !hexID(token, 32) {
		return errors.New("任务工具仅由本机运行时启动")
	}
	call := func(input any) (json.RawMessage, error) {
		b, _ := json.Marshal(input)
		req, e := http.NewRequest("POST", endpoint+"/task-tool", strings.NewReader(string(b)))
		if e != nil {
			return nil, e
		}
		req.Header.Set("X-Mesh-Job", token)
		c := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
		r, e := c.Do(req)
		if e != nil {
			return nil, e
		}
		defer r.Body.Close()
		b, e = io.ReadAll(io.LimitReader(r.Body, 200000))
		if e != nil {
			return nil, e
		}
		if r.StatusCode != 200 {
			return nil, fmt.Errorf("%s", strings.TrimSpace(string(b)))
		}
		return b, nil
	}
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		var req rpcRequest
		if e := dec.Decode(&req); e != nil {
			if e == io.EOF {
				return nil
			}
			return e
		}
		if req.ID == nil {
			continue
		}
		res := rpcResponse{JSONRPC: "2.0", ID: req.ID}
		switch req.Method {
		case "initialize":
			res.Result = object{"protocolVersion": "2025-06-18", "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "mesh-workspace", "version": "1.0"}}
		case "ping":
			res.Result = object{}
		case "tools/list":
			list, e := call(object{})
			if e != nil {
				res.Error = &rpcError{-32000, e.Error()}
			} else {
				res.Result = object{"tools": list}
			}
		case "tools/call":
			var in struct {
				Name      string
				Arguments json.RawMessage
			}
			if json.Unmarshal(req.Params, &in) != nil || in.Name == "" {
				res.Error = &rpcError{-32602, "缺少工具参数"}
				break
			}
			raw, e := call(in)
			var s string
			if e != nil {
				s = e.Error()
			} else if e = json.Unmarshal(raw, &s); e != nil {
				s = e.Error()
			}
			res.Result = object{"isError": e != nil, "content": []object{{"type": "text", "text": s}}}
		default:
			res.Error = &rpcError{-32601, "未知方法"}
		}
		if e = enc.Encode(res); e != nil {
			return e
		}
	}
}
