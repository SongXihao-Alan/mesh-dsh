package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"io"
	wan "mesh-dsh/tools"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type marketSettings struct{ Endpoint, Model, Python, Weights, Source string }

func (m *marketStore) settings() (marketSettings, error) {
	s := marketSettings{Endpoint: "http://127.0.0.1:11434/v1", Model: "qwen2.5-coder:7b"}
	e := readJSON(filepath.Join(m.dir, "runners.json"), &s)
	if errors.Is(e, os.ErrNotExist) {
		e = nil
	}
	return s, e
}
func localModelURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "http" && u.User == nil && net.ParseIP(u.Hostname()).IsLoopback() && u.RawQuery == "" && u.Fragment == ""
}
func (m *marketStore) configure(s marketSettings) error {
	if !localModelURL(s.Endpoint) || !validText(s.Model, 240) {
		return errors.New("模型地址须为本机回环 IP 的 HTTP 服务，且需填写模型名")
	}
	for _, v := range []string{s.Python, s.Weights, s.Source} {
		if v != "" && !filepath.IsAbs(v) {
			return errors.New("请使用完整的本机路径")
		}
	}
	return putJSON(filepath.Join(m.dir, "runners.json"), s)
}

type cappedOutput struct {
	b     bytes.Buffer
	limit int
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > c.limit-c.b.Len() {
		return 0, errors.New("运行输出超过上限")
	}
	return c.b.Write(p)
}
func generateCode(ctx context.Context, s marketSettings, brief, dst string) error {
	if !localModelURL(s.Endpoint) {
		return errors.New("请配置本机代码模型")
	}
	body, _ := json.Marshal(map[string]any{"model": s.Model, "stream": false, "max_tokens": 4096, "messages": []map[string]string{
		{"role": "system", "content": "Generate the requested source files. Respond only with a JSON object of the form {\"files\":[{\"path\":\"main.py\",\"content\":\"full source code here\"}]}. Use relative paths and include all required code. No Markdown fences and no commentary."}, {"role": "user", "content": brief}}})
	req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(s.Endpoint, "/")+"/chat/completions", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("本机模型未就绪：%w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("模型服务返回 HTTP %d，请检查本机模型设置", resp.StatusCode)
	}
	var v struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&v); e != nil {
		return e
	}
	if len(v.Choices) == 0 || strings.TrimSpace(v.Choices[0].Message.Content) == "" {
		return errors.New("模型返回了空结果")
	}
	if v.Choices[0].Finish == "length" {
		return errors.New("模型输出达到长度上限，请缩小需求后重试")
	}
	return writeCodeArchive(dst, v.Choices[0].Message.Content)
}
func writeCodeArchive(dst, response string) error {
	text := strings.TrimSpace(response)
	if strings.HasPrefix(text, "```") {
		_, body, ok := strings.Cut(text, "\n")
		if ok {
			text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body), "```"))
		}
	}
	var v struct {
		Files []struct{ Path, Content string }
	}
	if json.Unmarshal([]byte(text), &v) != nil || len(v.Files) == 0 || len(v.Files) > 32 {
		return errors.New("模型未返回有效的源码文件清单，请重试")
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	names := map[string]bool{}
	for _, f := range v.Files {
		name := f.Path
		if !filepath.IsLocal(filepath.FromSlash(name)) || path.Clean(name) != name || name == "." || len(name) > 220 || strings.ContainsAny(name, "\\:\x00") || names[strings.ToLower(name)] || f.Content == "" {
			return errors.New("源码文件名或内容无效")
		}
		names[strings.ToLower(name)] = true
		w, e := z.Create(name)
		if e != nil {
			return e
		}
		if _, e = io.WriteString(w, f.Content); e != nil {
			return e
		}
	}
	if e := z.Close(); e != nil {
		return e
	}
	return writeFile(dst, archive.Bytes())
}
func wasiProject(ctx context.Context, input string, out io.Writer) error {
	s, e := os.Stat(input)
	if e != nil {
		return e
	}
	if s.Size() > 8<<20 {
		return errors.New("WASI 模块上限为 8 MiB")
	}
	b, e := os.ReadFile(input)
	if e != nil {
		return e
	}
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithMemoryLimitPages(1024).WithCloseOnContextDone(true))
	defer r.Close(ctx)
	if _, e = wasi_snapshot_preview1.Instantiate(ctx, r); e != nil {
		return e
	}
	_, e = r.InstantiateWithConfig(ctx, b, wazero.NewModuleConfig().WithStdout(out).WithStderr(out))
	return e
}
func unzipProject(file, dir string) error {
	z, e := zip.OpenReader(file)
	if e != nil {
		return e
	}
	defer z.Close()
	if len(z.File) > 500 {
		return errors.New("项目最多包含 500 个文件")
	}
	var total uint64
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !filepath.IsLocal(filepath.FromSlash(name)) || path.Clean(name) != name || strings.ContainsAny(name, "\\:\x00") {
			return errors.New("项目路径无效")
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if f.FileInfo().IsDir() {
			if e = os.MkdirAll(target, 0755); e != nil {
				return e
			}
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > 32<<20 || total+f.UncompressedSize64 > 64<<20 {
			return errors.New("项目文件类型或解包大小超出限制")
		}
		total += f.UncompressedSize64
		if e = os.MkdirAll(filepath.Dir(target), 0755); e != nil {
			return e
		}
		src, e := f.Open()
		if e != nil {
			return e
		}
		dst, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			src.Close()
			return e
		}
		n, e := io.Copy(dst, io.LimitReader(src, int64(f.UncompressedSize64)+1))
		src.Close()
		ce := dst.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if uint64(n) != f.UncompressedSize64 {
			return errors.New("项目文件长度无效")
		}
	}
	return nil
}
func runProject(ctx context.Context, o marketOrder, input, dir, dst string) error {
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	buf := &cappedOutput{limit: 1 << 20}
	if strings.HasSuffix(strings.ToLower(o.Input.Name), ".wasm") {
		// Keep compilation and guest execution outside the desktop process.
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		cmd := exec.CommandContext(ctx, exe, "market-wasi", input)
		cmd.Env = []string{"GOMEMLIMIT=192MiB", "GOMAXPROCS=1"}
		cmd.Stdout = buf
		cmd.Stderr = buf
		if e = cmd.Run(); e != nil {
			return fmt.Errorf("WASI 项目失败：%v %.400s", e, buf.b.String())
		}
	} else {
		docker, e := exec.LookPath("docker")
		if e != nil {
			return errors.New("运行 ZIP 项目需要 Docker 和预装的项目镜像")
		}
		src, e := os.MkdirTemp(dir, "src-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(src)
		if e = os.Chmod(src, 0755); e != nil {
			return e
		}
		if e = unzipProject(input, src); e != nil {
			return e
		}
		image, entry := "", ""
		if _, e = os.Stat(filepath.Join(src, "main.py")); e == nil {
			image, entry = "python:3.12-alpine", "python"
		} else if _, e = os.Stat(filepath.Join(src, "main.mjs")); e == nil {
			image, entry = "node:22-alpine", "node"
		} else {
			return errors.New("ZIP 根目录须有 main.py 或 main.mjs")
		}
		cid := "mesh-job-" + randomID(12)
		defer func() {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = exec.CommandContext(c, docker, "rm", "-f", cid).Run()
		}()
		script := "/project/main.py"
		if entry == "node" {
			script = "/project/main.mjs"
		}
		cmd := exec.CommandContext(ctx, docker, "run", "--rm", "--name", cid, "--pull=never", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--read-only", "--pids-limit=48", "--memory=256m", "--cpus=1", "--user=65534:65534", "--tmpfs", "/tmp:rw,noexec,nosuid,size=16m", "--mount", "type=bind,source="+src+",target=/project,readonly", "--workdir", "/project", image, entry, script)
		cmd.Stdout = buf
		cmd.Stderr = buf
		if e = cmd.Run(); e != nil {
			return fmt.Errorf("隔离项目失败：%v %.400s", e, buf.b.String())
		}
	}
	if buf.b.Len() == 0 {
		buf.b.WriteString("项目正常退出，无标准输出。\n")
	}
	return writeFile(dst, buf.b.Bytes())
}

type marketRun struct {
	Owner, ID, Kind, Phase, Detail string
	Attempt, Step, ResumedFrom     int
	Active                         bool
	started                        time.Time
	revision                       int
	returning                      bool
	dir                            string
	cancel                         context.CancelFunc
}
type runView struct {
	Owner, ID, Kind, Phase, Detail string
	Attempt, Step, ResumedFrom     int
	Active                         bool
}

func (m *marketStore) runView() *runView {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.run
	if r == nil {
		return nil
	}
	return &runView{r.Owner, r.ID, r.Kind, r.Phase, r.Detail, r.Attempt, r.Step, r.ResumedFrom, r.Active}
}
func (m *marketStore) shutdown() {
	m.mu.Lock()
	m.closing = true
	if m.run != nil && m.run.Active {
		m.run.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
func (m *marketStore) status(r *marketRun, phase, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.Phase = phase
	r.Detail = detail
}
func videoRun(ctx context.Context, s marketSettings, o marketOrder, dir string, progress func(string, int)) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("内置万相运行器需要 Apple 芯片 Mac。也可自行制作再交付 MP4")
	}
	if !filepath.IsAbs(s.Python) || !filepath.IsAbs(s.Weights) || !filepath.IsAbs(s.Source) {
		return errors.New("请在本机运行设置填写视频 Python、权重和源码目录")
	}
	script := filepath.Join(dir, "wan_worker.py")
	if e := writeFile(script, wan.WanWorker); e != nil {
		return e
	}
	run := func(args ...string) error {
		cmd, e := videoCommand(ctx, s, dir, append([]string{script, "--weights", s.Weights, "--source", s.Source}, args...)...)
		if e != nil {
			return e
		}
		cmd.Stdin = strings.NewReader(o.Brief)
		pipe, e := cmd.StdoutPipe()
		if e != nil {
			return e
		}
		errout := &cappedOutput{limit: 48 << 10}
		cmd.Stderr = errout
		if e = cmd.Start(); e != nil {
			return e
		}
		dec := json.NewDecoder(pipe)
		for {
			var ev struct {
				Event     string
				Completed int
			}
			if e = dec.Decode(&ev); e != nil {
				break
			}
			if ev.Event == "step" || ev.Event == "worker_ready" {
				progress(ev.Event, ev.Completed)
			}
		}
		if e = cmd.Wait(); e != nil {
			return fmt.Errorf("内置视频生成失败（%v），请检查模型环境和可用内存", e)
		}
		return nil
	}
	frames := filepath.Join(dir, "frames.npy")
	cp := filepath.Join(dir, "out.safetensors")
	stop := filepath.Join(dir, "stop")
	if o.Checkpoint != nil {
		if e := scanMarketFile(ctx, filepath.Join(dir, "input.safetensors")); e != nil {
			return e
		}
		if e := checkVideoCheckpoint(filepath.Join(dir, "input.safetensors"), o.Brief); e != nil {
			return e
		}
		if e := run("resume", "--checkpoint", filepath.Join(dir, "input.safetensors"), "--sha256", o.Checkpoint.Hash, "--market-prompt-stdin", "--stop-file", stop, "--save-to", cp, "--output", frames); e != nil {
			return e
		}
	} else {
		cond := filepath.Join(dir, "condition.safetensors")
		if e := run("prepare", "--condition", cond, "--prompt-stdin"); e != nil {
			return e
		}
		if e := run("start", "--condition", cond, "--checkpoint", cp, "--stop-file", stop, "--output", frames); e != nil {
			return e
		}
	}
	if _, e := os.Stat(cp); e == nil {
		return nil
	}
	return run("encode", "--frames", frames, "--output", filepath.Join(dir, "draft.mp4"))
}
func resultName(kind string) string {
	switch kind {
	case "video":
		return "video.mp4"
	case "code":
		return "source.zip"
	default:
		return "run.txt"
	}
}
func (a *app) startMarket(o marketOrder, offerUntil int64) error {
	m := &a.market
	m.mu.Lock()
	defer m.mu.Unlock()
	if !eligibleTrial(o) {
		return errors.New("公开试用仅执行内置视频任务")
	}
	if offerUntil != 0 && (m.db.OfferUntil != offerUntil || !m.db.Enabled || offerUntil <= time.Now().Unix()) {
		return errors.New("自动接单时段已结束")
	}
	lease := m.db.Claims[o.Owner+"/"+o.ID]
	if lease.Attempt != o.Attempt || lease.Kind != o.Kind || lease.Until <= time.Now().Unix() {
		return errors.New("本机没有这笔订单的有效接单记录")
	}
	o.Until = min(o.Until, lease.Until)
	if offerUntil != 0 {
		if !slices.Contains(m.db.OfferKinds, o.Kind) {
			return errors.New("该需求超出本机开放的接单类型")
		}
		o.Until = min(o.Until, offerUntil)
	}
	if m.closing || m.run != nil && m.run.Active {
		return errors.New("本机正在执行其他任务")
	}
	if o.Worker != a.id || o.Status != "running" || !hexID(o.Owner, 32) || !hexID(o.ID, 16) {
		return errors.New("请先取得执行权")
	}
	dir := filepath.Join(m.dir, "work", o.Owner+"-"+o.ID+fmt.Sprintf("-%d", o.Attempt))
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	_ = os.Remove(filepath.Join(dir, "stop"))
	ctx, cancel := context.WithDeadline(m.ctxOrBackground(), time.Unix(o.Until, 0))
	r := &marketRun{Owner: o.Owner, ID: o.ID, Kind: o.Kind, Attempt: o.Attempt, revision: o.Revision, started: time.Now(), Phase: "starting", Active: true, dir: dir, cancel: cancel}
	m.run = r
	if offerUntil != 0 && m.db.IdleOnly {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if !computerIsIdle(ctx) {
						m.mu.Lock()
						if m.run == r && r.Active && !r.returning && r.Phase != "sending" {
							_ = m.reclaimLocked(r)
						}
						m.mu.Unlock()
						return
					}
				}
			}
		}()
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		e := a.executeOrder(ctx, o, r)
		m.mu.Lock()
		returning := r.returning
		m.mu.Unlock()
		if offerUntil != 0 && e != nil && ctx.Err() == nil {
			// Pause automatic matching on a local execution failure. Keep completed
			// output or a checkpoint for a delivery retry after a connection fault.
			_ = a.setOffer(0, nil, false)
			resultPath, _ := m.retryPath(o, "result")
			checkpointPath, _ := m.retryPath(o, "checkpoint")
			_, res := os.Stat(resultPath)
			_, cp := os.Stat(checkpointPath)
			if errors.Is(res, os.ErrNotExist) && errors.Is(cp, os.ErrNotExist) {
				c, stop := context.WithTimeout(m.ctxOrBackground(), 12*time.Second)
				_, releaseErr := a.marketRPC(c, o.Owner, marketPacket{Op: "release", ID: o.ID, Attempt: o.Attempt}, "", nil)
				stop()
				if releaseErr == nil {
					os.RemoveAll(r.dir)
				}
			}
		}
		if returning && o.Kind != "video" {
			c, stop := context.WithTimeout(m.ctxOrBackground(), 12*time.Second)
			_, e = a.marketRPC(c, o.Owner, marketPacket{Op: "release", ID: o.ID, Attempt: o.Attempt}, "", nil)
			stop()
			if e == nil {
				m.status(r, "released", "已归还订单")
				os.RemoveAll(r.dir)
			}
		}
		os.RemoveAll(r.dir)
		m.mu.Lock()
		defer m.mu.Unlock()
		r.Active = false
		if e != nil {
			r.Phase = "error"
			r.Detail = e.Error()
		}
	}()
	return nil
}
func (a *app) executeOrder(ctx context.Context, o marketOrder, r *marketRun) error {
	m := &a.market
	dir := r.dir
	s, e := m.settings()
	if e != nil {
		return e
	}
	dst := filepath.Join(dir, "result")
	cp := filepath.Join(dir, "out.safetensors")
	if e = m.restoreRetry(o, "result", dst); e != nil {
		return e
	}
	if e = m.restoreRetry(o, "checkpoint", cp); e != nil {
		return e
	}
	_, resultErr := os.Stat(dst)
	_, checkErr := os.Stat(cp)
	if errors.Is(resultErr, os.ErrNotExist) && errors.Is(checkErr, os.ErrNotExist) {
		b, slot, name := o.Input, "input", "input"
		if o.Checkpoint != nil {
			b, slot, name = o.Checkpoint, "checkpoint", "input.safetensors"
		}
		if b != nil {
			m.status(r, "receiving", "正在校验任务输入")
			f, e := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
			if e != nil {
				return e
			}
			_, e = a.marketRPC(ctx, o.Owner, marketPacket{Op: "get", Slot: slot, ID: o.ID, Attempt: o.Attempt, Blob: b}, "", f)
			f.Close()
			if e != nil {
				return e
			}
		}
		m.status(r, "generating", "正在本机执行")
		switch o.Kind {
		case "code":
			e = generateCode(ctx, s, o.Brief, dst)
		case "project":
			e = runProject(ctx, o, filepath.Join(dir, "input"), dir, dst)
		case "video":
			timer := time.AfterFunc(max(time.Until(time.Unix(o.Until, 0).Add(-3*time.Minute)), 0), func() { _ = writeFile(filepath.Join(dir, "stop"), nil) })
			e = videoRun(ctx, s, o, dir, func(event string, n int) {
				m.mu.Lock()
				defer m.mu.Unlock()
				r.Step = n
				if event == "worker_ready" {
					r.ResumedFrom = n
				}
			})
			timer.Stop()
			if e == nil {
				if _, err := os.Stat(cp); errors.Is(err, os.ErrNotExist) {
					e = os.Rename(filepath.Join(dir, "draft.mp4"), dst)
				}
			}
		default:
			e = errors.New("未知任务类型")
		}
		if e != nil {
			return e
		}
	}
	slot, file, name := "result", dst, resultName(o.Kind)
	if _, e = os.Stat(cp); e == nil {
		slot, file, name = "checkpoint", cp, "progress.safetensors"
	}
	m.status(r, "sending", "正在向发布人传送并校验文件")
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	tmp, b, e := stagedBlob(dir, name, f, marketFileLimit)
	f.Close()
	if e != nil {
		return e
	}
	defer os.Remove(tmp)
	if slot == "checkpoint" {
		e = checkVideoCheckpoint(tmp, o.Brief)
	} else {
		e = checkTrialMP4(tmp)
	}
	if e != nil {
		return e
	}
	if e = m.keepRetry(o, slot, tmp, b); e != nil {
		return e
	}
	_, e = a.marketRPC(ctx, o.Owner, marketPacket{Op: "upload", Slot: slot, ID: o.ID, Attempt: o.Attempt, Blob: b}, tmp, nil)
	if e != nil {
		return fmt.Errorf("文件已留在本机，可重试交付：%w", e)
	}
	retry, _ := m.retryPath(o, slot)
	_ = os.Remove(retry)
	if slot == "checkpoint" {
		m.status(r, "released", "进度已交回，其他接单人可以继续")
	} else {
		m.status(r, "delivered", "文件已交付，等待发布人验收")
	}
	os.RemoveAll(dir)
	return nil
}
func (a *app) reclaim(owner, id string) error {
	m := &a.market
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.run
	if r == nil || !r.Active || r.Owner != owner || r.ID != id {
		return errors.New("本机没有正在执行此订单")
	}
	return m.reclaimLocked(r)
}
func (m *marketStore) reclaimLocked(r *marketRun) error {
	if r.Phase == "sending" {
		return errors.New("文件正在交付，请等候接收回执")
	}
	r.returning = true
	if r.Kind == "video" {
		if e := writeFile(filepath.Join(r.dir, "stop"), nil); e != nil {
			return e
		}
		r.Detail = "正在保存进度并交回"
	} else {
		r.cancel()
		r.Detail = "正在停止本机计算"
	}
	return nil
}
