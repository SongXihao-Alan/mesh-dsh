package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type capability struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"inputSchema"`
}

func capDef(name, desc string, args map[string]string, required ...string) capability {
	if required == nil {
		required = []string{}
	}
	p := map[string]any{}
	for k, v := range args {
		p[k] = map[string]any{"type": "string", "description": v}
	}
	return capability{name, desc, map[string]any{"type": "object", "properties": p, "required": required, "additionalProperties": false}}
}

var libraryTools = []capability{
	capDef("list_files", "列出已授权资料目录的文件，可按文件名筛选。", map[string]string{"query": "文件名片段，可为空"}),
	capDef("read_text", "读取授权目录中的 UTF-8 文本或 CSV，最多 32 KiB。", map[string]string{"path": "相对文件路径"}, "path"),
	capDef("csv_summary", "计算 CSV 指定数值列的合计、均值和有效行数。", map[string]string{"path": "CSV 的相对路径", "column": "精确的列名"}, "path", "column"),
}

func withinLibrary(path, profile string) (string, error) {
	p, e := filepath.Abs(path)
	if e != nil {
		return "", e
	}
	p, e = filepath.EvalSymlinks(p)
	if e != nil {
		return "", e
	}
	s, e := os.Stat(p)
	if e != nil || !s.IsDir() {
		return "", errors.New("请选择已存在的资料文件夹")
	}
	profile, e = filepath.Abs(profile)
	if e != nil {
		return "", e
	}
	profile, e = filepath.EvalSymlinks(profile)
	if e != nil {
		return "", e
	}
	if containsPath(p, profile) || containsPath(profile, p) {
		return "", errors.New("资料目录需要与应用数据目录分开")
	}
	return p, nil
}
func libraryCall(dir, name string, raw json.RawMessage) (string, error) {
	if dir == "" {
		return "", errors.New("这台设备尚未授权资料目录")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return "", e
	}
	defer root.Close()
	var p struct{ Path, Query, Column string }
	if len(raw) > 8192 || json.Unmarshal(raw, &p) != nil {
		return "", errors.New("工具参数无效")
	}
	if name == "list_files" {
		files := []string{}
		scanned := 0
		e = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() != "." && strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			scanned++
			if scanned > 5000 || len(files) >= 120 {
				return fs.SkipAll
			}
			if d.Type().IsRegular() && strings.Contains(strings.ToLower(path), strings.ToLower(p.Query)) {
				files = append(files, path)
			}
			return nil
		})
		if e != nil {
			return "", e
		}
		if len(files) == 0 {
			return "没有匹配文件", nil
		}
		return strings.Join(files, "\n"), nil
	}
	if !filepath.IsLocal(p.Path) || slices.ContainsFunc(strings.FieldsFunc(p.Path, func(r rune) bool { return r == '/' || r == '\\' }), func(s string) bool { return strings.HasPrefix(s, ".") }) {
		return "", errors.New("请选择资料目录中的普通文件")
	}
	stat, e := root.Stat(p.Path)
	if e != nil || !stat.Mode().IsRegular() {
		return "", errors.New("文件不可读取")
	}
	f, e := root.Open(p.Path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	stat, e = f.Stat()
	if e != nil || !stat.Mode().IsRegular() {
		return "", errors.New("文件不可读取")
	}
	switch name {
	case "read_text":
		b, e := io.ReadAll(io.LimitReader(f, 32769))
		if e != nil {
			return "", e
		}
		truncated := len(b) > 32768
		if truncated {
			b = b[:32768]
			for len(b) > 0 && !utf8.RuneStart(b[len(b)-1]) && !utf8.Valid(b) {
				b = b[:len(b)-1]
			}
			if !utf8.Valid(b) && len(b) > 0 {
				b = b[:len(b)-1]
			}
		}
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return "", errors.New("仅支持 UTF-8 文本")
		}
		text := string(b)
		if truncated {
			text += "\n[仅显示前 32 KiB]"
		}
		return text, nil
	case "csv_summary":
		if stat.Size() > 16<<20 {
			return "", errors.New("CSV 超过 16 MiB 上限")
		}
		r := csv.NewReader(bufio.NewReader(f))
		header, e := r.Read()
		if e != nil {
			return "", e
		}
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
		col := slices.Index(header, p.Column)
		if col < 0 {
			return "", fmt.Errorf("没有此列，可选列为 %s", strings.Join(header, ", "))
		}
		var n, missing int
		var sum, comp float64
		for {
			row, e := r.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", e
			}
			v := strings.TrimSpace(row[col])
			if v == "" {
				missing++
				continue
			}
			num, e := strconv.ParseFloat(v, 64)
			if e != nil || math.IsInf(num, 0) || math.IsNaN(num) {
				return "", fmt.Errorf("第 %d 行不是有限数值", n+missing+2)
			}
			y := num - comp
			t := sum + y
			comp = (t - sum) - y
			sum = t
			n++
		}
		if n == 0 {
			return "", errors.New("没有可用数值")
		}
		return fmt.Sprintf("文件 %s，列 %s，有效行 %d，空值 %d，总和 %.12g，平均 %.12g", p.Path, p.Column, n, missing, sum, sum/float64(n)), nil
	}
	return "", errors.New("未知资料工具")
}
func registeredPage(address string) (string, error) {
	u, e := url.Parse(address)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || !(u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") {
		return "", errors.New("网页服务应为已登记的本机 HTTP 地址")
	}
	client := http.Client{Timeout: 7 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Get(address)
	if e != nil {
		return "", e
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("登记的网页返回 HTTP %d", res.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, 32768))
	if e != nil || !utf8.Valid(body) {
		return "", errors.New("服务未返回可读文本")
	}
	return string(body), nil
}

func (a *app) returnFile(dir, peer string, args json.RawMessage) (string, error) {
	var p struct{ Path string }
	if json.Unmarshal(args, &p) != nil || !filepath.IsLocal(p.Path) || slices.ContainsFunc(strings.FieldsFunc(p.Path, func(r rune) bool { return r == '/' || r == '\\' }), func(v string) bool { return strings.HasPrefix(v, ".") }) {
		return "", errors.New("请选择授权目录中的文件")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	s, err := root.Stat(p.Path)
	if err != nil || !s.Mode().IsRegular() || s.Size() > fileLimit {
		return "", errors.New("文件不可投递")
	}
	f, err := root.Open(p.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s, err = f.Stat()
	if err != nil || !s.Mode().IsRegular() {
		return "", errors.New("文件不可投递")
	}
	item, err := a.enqueue(peer, filepath.Base(p.Path), f)
	if err != nil {
		return "", err
	}
	return "已排队，投递编号 " + item.ID, nil
}

func validReport(name string) bool {
	return safeName(name) && (strings.HasSuffix(strings.ToLower(name), ".md") || strings.HasSuffix(strings.ToLower(name), ".txt"))
}
func (a *app) saveReport(task string, args json.RawMessage) (string, error) {
	var data struct{ Filename, Text string }
	if json.Unmarshal(args, &data) != nil || !validReport(data.Filename) || strings.TrimSpace(data.Text) == "" || len(data.Text) > 64<<10 {
		return "", errors.New("报告需要有效的 Markdown 或文本文件名，正文最多 64 KiB")
	}
	id := fingerprint([]byte("artifact/" + a.id + "/" + task + "/" + data.Filename))[:32]
	j := a.journal
	j.mu.RLock()
	prior, exists := j.byID[id]
	ask := j.byID[task]
	j.mu.RUnlock()
	if exists {
		if prior.Kind == "artifact" && prior.Text == data.Text {
			return "已保存 " + data.Filename, nil
		}
		return "", errors.New("已有同名报告，请为新版本使用不同文件名")
	}
	if ask.Target != a.id {
		return "", errors.New("这台设备未获本任务的写入权限")
	}
	_, err := a.record(event{Kind: "artifact", ID: id, Task: task, Thread: ask.Thread, Label: data.Filename, Text: data.Text})
	if err != nil {
		return "", err
	}
	return "已保存 " + data.Filename + "，可从会话下载。", nil
}

func deviceStatus() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "/usr/sbin/sysctl", "hw.machine", "hw.logicalcpu", "hw.memsize", "kern.osproductversion")
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$h=Get-CimInstance Win32_ComputerSystem;[pscustomobject]@{OS=[Environment]::OSVersion.VersionString;LogicalCPUs=$h.NumberOfLogicalProcessors;MemoryBytes=$h.TotalPhysicalMemory}|ConvertTo-Json -Compress")
	default:
		return "", errors.New("此平台没有登记的设备诊断命令")
	}
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("本机未能读取设备状态")
	}
	return strings.TrimSpace(string(out)), nil
}
