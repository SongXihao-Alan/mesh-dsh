package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type modelSettings struct {
	Provider, Model, Endpoint string
	MaxTokens                 int
	DailyRuns                 int
	Remember                  bool
}

func (m modelSettings) validate() error {
	if strings.TrimSpace(m.Model) == "" || len(m.Model) > 160 {
		return errors.New("请输入模型名称")
	}
	if m.MaxTokens < 128 || m.MaxTokens > 32768 {
		return errors.New("输出预算应在 128 到 32768 Token 之间")
	}
	if m.DailyRuns < 0 || m.DailyRuns > 1000 {
		return errors.New("每日任务额度应在 1 到 1000 之间")
	}
	switch m.Provider {
	case "deepseek", "openai", "anthropic", "google", "compatible", "ollama":
	default:
		return errors.New("不支持的模型服务")
	}
	if m.Provider == "compatible" || m.Provider == "ollama" || m.Endpoint != "" {
		u, e := url.Parse(m.Endpoint)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("模型服务地址无效")
		}
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())) {
			return errors.New("远端模型服务需要 HTTPS，本机可使用 HTTP")
		}
	}
	return nil
}
func runtimeBinary() (string, error) {
	if p := os.Getenv("MESH_DSH_RUNTIME"); filepath.IsAbs(p) {
		if s, e := os.Stat(p); e == nil && s.Mode().IsRegular() {
			return p, nil
		}
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	base := filepath.Dir(exe)
	var path string
	if runtime.GOOS == "darwin" {
		path = filepath.Join(base, "..", "Resources", "runtime", "deepseek-harness-sdk-runtime-macos-arm64")
	} else {
		path = filepath.Join(base, "runtime", "deepseek-harness-sdk-runtime-win-x64.exe")
	}
	if _, e := os.Stat(path); e != nil {
		return "", errors.New("未找到随包 DSH 运行时，请从完整程序包启动")
	}
	return path, nil
}
func safeEnv(home string) []string {
	env := []string{}
	for _, k := range []string{"PATH", "SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "LANG", "LC_CTYPE", "TMP", "TEMP", "TMPDIR"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "HOME="+home, "USERPROFILE="+home, "LOCALAPPDATA="+home, "APPDATA="+home, "DSH_HOME="+home, "DSH_TELEMETRY_MODE=OFF")
}

type object = map[string]any

func runtimePatch(m modelSettings, toolExe, controlURL, jobToken string, withTools bool, extras []object) ([]byte, string, error) {
	var rows []object
	for _, id := range []string{"persistent-bash", "persistent-pwsh", "terminal-bash", "terminal-pwsh", "tool-fs", "tool-working-directory", "pty", "mcp-resources"} {
		rows = append(rows, object{"id": id, "disabled": true})
	}
	rows = append(rows, object{"id": "sandbox-policy", "config": object{"mode": "read-only"}})
	insert := extras
	route := m.Provider
	if m.Provider == "deepseek" {
		route = "deepseek-official"
		if m.Endpoint != "" {
			rows = append(rows, object{"id": "llm-deepseek", "config": object{"baseURL": m.Endpoint}})
		}
	} else {
		rows = append(rows, object{"id": "llm-deepseek", "disabled": true})
		opts := object{"apiKeyEnv": "MESH_MODEL_KEY", "models": []object{{"id": m.Model}}, "retryPolicy": object{"mode": "normal", "maxRetries": 0}}
		if m.Endpoint != "" {
			opts["baseURL"] = m.Endpoint
		}
		switch m.Provider {
		case "ollama", "compatible":
			route = "mesh-gateway"
			opts["api"] = "openai-completions"
			opts["defaultContextWindow"] = 32768
			opts["defaultMaxTokens"] = m.MaxTokens
		case "google":
			route = "google"
		case "openai":
			opts["api"] = "openai-completions"
		}
		insert = append(insert, object{"id": "mesh-models", "name": "@deepseek-ai/dsh-llm-pi-ai", "config": object{"providers": object{route: opts}}})
	}
	if withTools {
		insert = append(insert, object{"id": "mesh-task-tools", "name": "@deepseek-ai/dsh-mcp-client", "config": object{"serverName": "workspace", "transport": "stdio", "command": toolExe, "args": []string{"task-tools"}, "env": object{"MESH_TASK_URL": controlURL, "MESH_TASK_TOKEN": jobToken}, "failOnStartupError": true, "startupTimeoutMs": 12000, "reconnect": object{"enabled": false}}})
	}
	if len(insert) > 0 {
		rows = append(rows, object{"insert": insert})
	}
	b, e := json.Marshal(rows)
	return b, route, e
}

type sdkSession struct {
	in           *json.Encoder
	out          *bufio.Scanner
	task         string
	text, reason string
	onActivity   func(string)
}

func (s *sdkSession) request(id int, method string, params any) error {
	if e := s.in.Encode(object{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); e != nil {
		return e
	}
	for s.out.Scan() {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Error  *struct{ Message string }
			Result json.RawMessage
		}
		if e := json.Unmarshal(s.out.Bytes(), &msg); e != nil {
			continue
		}
		if msg.Method != "" && len(msg.ID) > 0 {
			var res any = object{"outcome": "rejected"}
			if msg.Method == "user-question/ask" {
				res = object{"cancelled": true}
			}
			if e := s.in.Encode(object{"jsonrpc": "2.0", "id": msg.ID, "result": res}); e != nil {
				return e
			}
			continue
		}
		if msg.Method == "session.event" {
			s.consume(msg.Params)
			continue
		}
		if string(msg.ID) != fmt.Sprint(id) {
			continue
		}
		if msg.Error != nil {
			return errors.New(msg.Error.Message)
		}
		if method == "initialize" {
			var result struct{ ServerInfo struct{ Name string } }
			if json.Unmarshal(msg.Result, &result) != nil || result.ServerInfo.Name != "deepseek-harness-sdk-runtime" {
				return errors.New("DSH 初始化响应不匹配")
			}
		}
		return nil
	}
	if e := s.out.Err(); e != nil {
		return e
	}
	return io.ErrUnexpectedEOF
}
func (s *sdkSession) consume(raw json.RawMessage) {
	var notification struct {
		SessionID string
		Event     struct {
			Type string
			Data struct {
				Reason  struct{ Kind string }
				Message struct {
					Role    string
					Content []struct{ Type, Text string }
				}
			}
		}
	}
	if json.Unmarshal(raw, &notification) != nil || notification.SessionID != s.task {
		return
	}
	e := notification.Event
	switch e.Type {
	case "assistant/message":
		if e.Data.Message.Role != "assistant" {
			return
		}
		var text strings.Builder
		for _, block := range e.Data.Message.Content {
			if block.Type == "text" {
				text.WriteString(block.Text)
			}
		}
		if text.Len() > 0 {
			s.text = text.String()
			s.onActivity(s.text)
		}
	case "turn/end":
		s.reason = e.Data.Reason.Kind
	}
}

type cappedLog struct{ b bytes.Buffer }

func (l *cappedLog) Write(p []byte) (int, error) {
	n := len(p)
	if l.b.Len() < 4096 {
		l.b.Write(p[:min(len(p), 4096-l.b.Len())])
	}
	return n, nil
}
func runDSH(ctx context.Context, m modelSettings, key, dir, control, token, task, prompt string, tools bool, extensions []extension, partial func(string)) (string, error) {
	bin, e := runtimeBinary()
	if e != nil {
		return "", e
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	home, e := os.MkdirTemp(dir, ".run-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(home)
	cwd := filepath.Join(home, "work")
	if e = os.Mkdir(cwd, 0700); e != nil {
		return "", e
	}
	extras, e := prepareExtensions(home, extensions)
	if e != nil {
		return "", e
	}
	patch, route, e := runtimePatch(m, exe, control, token, tools, extras)
	if e != nil {
		return "", e
	}
	path := filepath.Join(home, "mesh.yml")
	if e = os.WriteFile(path, patch, 0600); e != nil {
		return "", e
	}
	cmd := exec.CommandContext(ctx, bin, "--profile", "sdk-minimal", "--patch", path)
	cmd.Dir = cwd
	cmd.Env = append(safeEnv(home), "DSH_SYSTEM_PROMPT=你是用户的个人 AI Agent。仅使用当前任务提供的工具。引用资料时列出文件名，保留缺失数据与不确定性。", "DEEPSEEK_API_KEY="+key, "MESH_MODEL_KEY="+key)
	out, e := cmd.StdoutPipe()
	if e != nil {
		return "", e
	}
	in, e := cmd.StdinPipe()
	if e != nil {
		return "", e
	}
	var logs cappedLog
	cmd.Stderr = &logs
	cmd.WaitDelay = 2 * time.Second
	if e = cmd.Start(); e != nil {
		return "", e
	}
	session := sdkSession{in: json.NewEncoder(in), out: bufio.NewScanner(out), task: task, onActivity: partial}
	session.out.Buffer(make([]byte, 65536), 4<<20)
	e = session.request(1, "initialize", object{"cwd": cwd, "model": m.Model, "provider": route, "maxTokens": m.MaxTokens, "approvalRequests": true})
	if e == nil {
		e = session.request(2, "session/prompt", object{"sessionId": task, "contentBlocks": []object{{"type": "text", "text": prompt}}})
	}
	if e == nil {
		e = session.request(3, "session/wait", object{"sessionId": task})
	}
	in.Close()
	if e != nil {
		cmd.Process.Kill()
	}
	we := cmd.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e != nil {
		if errors.Is(e, io.ErrUnexpectedEOF) && logs.b.Len() > 0 {
			return "", fmt.Errorf("DSH 启动异常：%s", redact(logs.b.String(), key, token, home, dir))
		}
		return "", fmt.Errorf("DSH：%s", redact(e.Error(), key, token))
	}
	if we != nil && session.text == "" {
		return "", errors.New("DSH 意外退出")
	}
	if session.reason != "completed" || session.text == "" {
		return "", errors.New("模型未返回完整答复，请检查模型名称、服务地址及凭据")
	}
	return session.text, nil
}
func redact(s string, secrets ...string) string {
	for _, v := range secrets {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[已隐藏]")
		}
	}
	r := []rune(s)
	if len(r) > 400 {
		r = r[:400]
	}
	return string(r)
}
