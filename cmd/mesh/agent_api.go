package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type agentInput struct {
	Profile                                                           agentProfile
	Part                                                              string
	Reports                                                           []portableReport
	Steps                                                             []stepSpec
	DeviceInfo                                                        bool
	Backup                                                            *workspaceView
	Schedule                                                          schedule
	ID, Thread, Parent, Target, Text, Key, Library, Page, Skill, Name string
	Model                                                             modelSettings
	Extension                                                         extension
	Remember, Allow, Shared                                           bool
	Parallel                                                          int
}

func (a *app) agentState() object {
	v := a.workspace()
	a.mu.Lock()
	grants := map[string]bool{}
	share := map[string]bool{}
	for k, x := range a.cfg.JobPeers {
		grants[k] = x
	}
	for k, x := range a.cfg.AgentPeers {
		share[k] = x
	}
	s := object{"Data": v, "ID": a.cfg.AgentID, "Model": a.cfg.Model, "Library": a.cfg.Library, "Skill": a.cfg.Skill, "Page": a.cfg.Page, "Parallel": a.cfg.Parallel, "Grants": grants, "Sharing": share}
	online := map[string]bool{}
	peers := map[string]availability{}
	for id := range a.cfg.Peers {
		online[id] = time.Since(a.seen[id]) < 25*time.Second
		peers[id] = a.capabilities[id]
	}
	s["Online"] = online
	s["Capabilities"] = peers
	s["DeviceInfo"] = a.cfg.DeviceInfo
	s["Schedules"] = append([]schedule{}, a.cfg.Schedules...)
	s["NetworkStatus"] = a.networkStatus
	s["Router"] = a.cfg.Router
	s["AutoPeers"] = a.cfg.AutoPeers
	list := append([]extension{}, a.cfg.Extensions...)
	for i := range list {
		list[i].Content = ""
	}
	s["Extensions"] = list
	a.mu.Unlock()
	w := &a.worker
	w.mu.Lock()
	s["HasKey"] = w.key != ""
	live := map[string]string{}
	for id, t := range w.run {
		live[id] = t.partial
	}
	w.mu.Unlock()
	s["Live"] = live
	s["LoginEnabled"] = loginEnabled()
	s["RunsToday"] = a.journal.runsToday(a.id, time.Now())
	_, s["Members"], s["Coordination"] = a.coord.status()
	return s
}
func (a *app) turnByID(id string) (turn, bool) {
	for _, t := range a.workspace().Turns {
		if t.Ask.ID == id {
			return t, true
		}
	}
	return turn{}, false
}
func (a *app) agentAction(op string, p agentInput) (any, error) {
	switch op {
	case "extension-save", "extension-remove", "extension-toggle":
		return nil, a.editExtension(op, p.Extension)
	case "login":
		return nil, settingLogin(p.Allow)
	case "backup":
		return a.backupData(), nil
	case "workflow":
		return a.newWorkflow(p)
	case "import":
		return a.restoreBackup(p.Backup, p.Reports)
	case "schedule-add", "schedule-toggle", "schedule-remove":
		return nil, a.scheduleAction(op, p.Schedule)
	case "network":
		err := a.change(func(c *config) error { c.Router = p.Allow; c.AutoPeers = p.Shared; return nil })
		select {
		case a.networkWake <- struct{}{}:
		default:
		}
		return nil, err
	case "coordinate":
		return nil, a.enableCoordination()
	case "ask":
		p.Text = strings.TrimSpace(p.Text)
		if p.Text == "" || len(p.Text) > 48000 || !hexID(p.ID, 16) || !hexID(p.Thread, 16) {
			return nil, errors.New("输入为空、过长或会话无效")
		}
		if p.Target == "" {
			p.Target = a.id
		}
		if p.Target == autoDevice {
			if hash, _, _ := a.coord.status(); hash == "" {
				return nil, errors.New("请先启用协同执行")
			}
		} else if p.Target != a.id && !a.canShare(p.Target) {
			return nil, errors.New("该设备尚未加入当前 Agent 空间")
		}
		if p.Parent != "" {
			prior, ok := a.turnByID(p.Parent)
			if !ok || prior.Ask.Thread != p.Thread {
				return nil, errors.New("无法找到接续位置")
			}
		}
		return a.record(event{Kind: "ask", ID: p.ID, Thread: p.Thread, Parent: p.Parent, Target: p.Target, Text: p.Text, Label: p.Name})
	case "cancel":
		t, ok := a.turnByID(p.ID)
		if !ok || t.Ask.Author != a.id || t.Status != "queued" && t.Status != "running" {
			return nil, errors.New("只能取消这台设备发起的进行中任务")
		}
		return a.record(event{Kind: "cancel", Task: p.ID, Thread: t.Ask.Thread})
	case "remember", "forget":
		if op == "forget" {
			if !hexID(p.ID, 16) {
				return nil, errors.New("无效记忆")
			}
			return a.record(event{Kind: "forget", Task: p.ID})
		}
		if strings.TrimSpace(p.Text) == "" || len(p.Text) > 4096 {
			return nil, errors.New("记忆需要 1 至 4096 字节")
		}
		id := p.ID
		if id == "" {
			id = randomID(16)
		} else {
			found := false
			for _, m := range a.journal.view().Memories {
				if m.Task == id {
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("这条记忆已移除")
			}
		}
		return a.record(event{Kind: "memory", Task: id, Text: strings.TrimSpace(p.Text)})
	case "profile":
		return a.saveProfile(p.Part, p.Name, p.Profile)
	case "rename":
		return a.record(event{Kind: "persona", Text: strings.TrimSpace(p.Name)})
	case "archive", "restore":
		return a.record(event{Kind: op, Thread: p.Thread})
	case "grant":
		return nil, a.change(func(c *config) error {
			if _, ok := c.Peers[p.ID]; !ok {
				return errors.New("请选择已配对设备")
			}
			c.AgentPeers[p.ID] = p.Shared
			c.JobPeers[p.ID] = p.Shared && p.Allow
			return nil
		})
	case "choose-folder":
		return pickFolder()
	case "tools":
		if p.Library != "" {
			path, e := withinLibrary(p.Library, a.dir)
			if e != nil {
				return nil, e
			}
			p.Library = path
		}
		if p.Page != "" {
			u, e := url.Parse(p.Page)
			if e != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
				return nil, errors.New("请登记本机 HTTP 服务地址")
			}
		}
		if len(p.Skill) > 8192 || p.Parallel < 1 || p.Parallel > 4 {
			return nil, errors.New("工作说明过长或并行数量无效")
		}
		e := a.change(func(c *config) error {
			c.DeviceInfo = p.DeviceInfo
			c.Library = p.Library
			c.Page = p.Page
			c.Skill = p.Skill
			c.Parallel = p.Parallel
			return nil
		})
		if e == nil {
			a.worker.mu.Lock()
			for _, j := range a.worker.run {
				if j.library != p.Library || j.page != p.Page {
					j.cancel()
				}
			}
			a.worker.mu.Unlock()
		}
		return nil, e
	case "model":
		m := p.Model
		m.Model = strings.TrimSpace(m.Model)
		m.Endpoint = strings.TrimRight(strings.TrimSpace(m.Endpoint), "/")
		if e := m.validate(); e != nil {
			return nil, e
		}
		a.worker.mu.Lock()
		defer a.worker.mu.Unlock()
		a.mu.Lock()
		old := a.cfg.Model
		a.mu.Unlock()
		key := p.Key
		if len(key) > 4096 || strings.ContainsAny(key, "\n\r\x00") {
			return nil, errors.New("密钥格式无效")
		}
		if key == "" && old.Provider == m.Provider && old.Endpoint == m.Endpoint {
			key = a.worker.key
		}
		if m.Provider != "ollama" && m.Provider != "compatible" && key == "" {
			return nil, errors.New("请填写此服务的密钥")
		}
		if m.Remember && key != "" {
			if _, e := vault(a.dir, credentialID(a.id, m), "put", key); e != nil {
				return nil, e
			}
		}
		if e := a.change(func(c *config) error { c.Model = m; return nil }); e != nil {
			return nil, e
		}
		a.worker.key = key
		if old.Remember && (!m.Remember || credentialID(a.id, old) != credentialID(a.id, m)) {
			if _, e := vault(a.dir, credentialID(a.id, old), "delete", ""); e != nil {
				return nil, errors.New("新设置已保存，旧凭据未能从系统保管库清除")
			}
		}
		return nil, nil
	}
	return nil, errors.New("未知操作")
}
func pickFolder() (string, error) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("/usr/bin/osascript", "-e", `POSIX path of (choose folder with prompt "选择此设备供 Agent 读取的资料目录")`)
	case "windows":
		c = exec.Command("powershell.exe", "-NoProfile", "-STA", "-Command", `Add-Type -AssemblyName System.Windows.Forms;$p=New-Object System.Windows.Forms.FolderBrowserDialog;if($p.ShowDialog() -eq 'OK'){[Console]::OutputEncoding=[Text.Encoding]::UTF8;[Console]::Write($p.SelectedPath)}`)
	default:
		return "", errors.New("请直接填写目录路径")
	}
	out, e := c.Output()
	if e != nil {
		return "", errors.New("未选择资料目录")
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", nil
	}
	return filepath.Clean(p), nil
}
func (u *ui) agentHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var v any
	var e error
	switch {
	case r.URL.Path == "/agent" && r.Method == "GET":
		v = u.a.agentState()
	case r.URL.Path == "/agent" && r.Method == "POST":
		var p agentInput
		limit := int64(160 << 10)
		if r.URL.Query().Get("op") == "import" {
			limit = 12 << 20
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		d := json.NewDecoder(r.Body)
		if e = d.Decode(&p); e == nil {
			v, e = u.a.agentAction(r.URL.Query().Get("op"), p)
		}
	case r.URL.Path == "/artifact" && r.Method == "GET":
		j := u.a.journal
		j.mu.RLock()
		f, found := j.byID[r.URL.Query().Get("id")]
		ask := j.byID[f.Task]
		j.mu.RUnlock()
		if !found || f.Kind != "artifact" || !validReport(f.Label) || ask.Target != f.Author || ask.Thread != f.Thread {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Label}))
		io.WriteString(w, f.Text)
		return
	case r.URL.Path == "/report" && r.Method == "GET":
		t, ok := u.a.turnByID(r.URL.Query().Get("id"))
		if !ok || t.Status != "done" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=report.md")
		io.WriteString(w, t.Answer)
		return
	default:
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	json.NewEncoder(w).Encode(v)
}
