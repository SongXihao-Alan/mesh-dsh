package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}
type toolBridge struct {
	root    *os.Root
	to, dir string
}

func (b toolBridge) call(name string, args json.RawMessage) (string, error) {
	ctl, e := getControl(b.dir)
	if e != nil {
		return "", e
	}
	switch name {
	case "send_file":
		var p struct{ Path string }
		if e = json.Unmarshal(args, &p); e != nil {
			return "", e
		}
		if !filepath.IsLocal(p.Path) {
			return "", errors.New("请选择授权产物目录内的相对路径")
		}
		info, e := b.root.Stat(p.Path)
		if e != nil || !info.Mode().IsRegular() {
			return "", errors.New("只能发送授权目录内的普通文件")
		}
		f, e := b.root.Open(p.Path)
		if e != nil {
			return "", e
		}
		defer f.Close()
		info, e = f.Stat()
		if e != nil || !info.Mode().IsRegular() {
			return "", errors.New("只能发送普通文件")
		}
		m, e := ctl.send(b.to, filepath.Base(p.Path), f)
		if e != nil {
			return "", e
		}
		return "已加入发送队列，投递 ID " + m.ID, nil
	case "file_status":
		var p struct{ ID string }
		if e = json.Unmarshal(args, &p); e != nil || !hexID(p.ID, 16) {
			return "", errors.New("投递 ID 无效")
		}
		r, e := ctl.request("GET", "/state", nil)
		if e != nil {
			return "", e
		}
		defer r.Body.Close()
		var s state
		if e = json.NewDecoder(r.Body).Decode(&s); e != nil {
			return "", e
		}
		for _, m := range s.Out {
			if m.ID == p.ID && m.Peer == b.to {
				if m.Receipt != "" {
					return "已送达", nil
				}
				return "等待送达回执", nil
			}
		}
		return "", errors.New("未找到这项投递")
	}
	return "", errors.New("未知工具")
}
func tool(name, description, field string) any {
	return map[string]any{"name": name, "description": description, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{field: map[string]string{"type": "string"}}, "required": []string{field}, "additionalProperties": false}}
}
func (b toolBridge) protocol(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	out := json.NewEncoder(w)
	ready := false
	for scanner.Scan() {
		var q rpcRequest
		parseErr := json.Unmarshal(scanner.Bytes(), &q)
		resp := rpcResponse{JSONRPC: "2.0", ID: q.ID}
		switch {
		case parseErr != nil:
			resp.Error = &rpcError{-32700, "无效 JSON"}
		case q.JSONRPC != "2.0" || q.Method == "":
			resp.Error = &rpcError{-32600, "无效请求"}
		case q.ID == nil:
			continue
		case q.Method == "initialize":
			ready = true
			resp.Result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "mesh-inbox", "version": "0.1.0"}}
		case q.Method == "ping":
			resp.Result = struct{}{}
		case !ready:
			resp.Error = &rpcError{-32002, "请先初始化"}
		case q.Method == "tools/list":
			resp.Result = map[string]any{"tools": []any{tool("send_file", "把已授权产物发送到指定的已配对设备，返回排队标识。", "path"), tool("file_status", "检查该设备是否已持久接收指定投递。", "id")}}
		case q.Method == "tools/call":
			var p struct {
				Name      string
				Arguments json.RawMessage
			}
			if e := json.Unmarshal(q.Params, &p); e != nil {
				resp.Error = &rpcError{-32602, "无效参数"}
				break
			}
			if p.Name != "send_file" && p.Name != "file_status" {
				resp.Error = &rpcError{-32602, "未知工具"}
				break
			}
			msg, e := b.call(p.Name, p.Arguments)
			if e != nil {
				msg = e.Error()
			}
			resp.Result = map[string]any{"content": []any{map[string]string{"type": "text", "text": msg}}, "isError": e != nil}
		default:
			resp.Error = &rpcError{-32601, "未知方法"}
		}
		if e := out.Encode(resp); e != nil {
			return e
		}
	}
	return scanner.Err()
}
func containsPath(a, b string) bool {
	rel, e := filepath.Rel(a, b)
	return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
func serveMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	dir := fs.String("data", dataDir(), "设备数据目录")
	root := fs.String("allow-dir", "", "授权产物目录")
	to := fs.String("to", "", "唯一接收设备指纹")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if *root == "" || !hexID(*to, 32) {
		return fmt.Errorf("用法：mesh mcp --allow-dir 产物目录 --to 设备指纹")
	}
	artifact, e := filepath.EvalSymlinks(*root)
	if e != nil {
		return e
	}
	artifact, e = filepath.Abs(artifact)
	if e != nil {
		return e
	}
	profile, e := filepath.EvalSymlinks(*dir)
	if e != nil {
		return e
	}
	profile, e = filepath.Abs(profile)
	if e != nil {
		return e
	}
	if containsPath(artifact, profile) || containsPath(profile, artifact) {
		return errors.New("请选取独立于设备配置的产物目录")
	}
	handle, e := os.OpenRoot(artifact)
	if e != nil {
		return e
	}
	defer handle.Close()
	return (toolBridge{root: handle, to: *to, dir: profile}).protocol(os.Stdin, os.Stdout)
}
