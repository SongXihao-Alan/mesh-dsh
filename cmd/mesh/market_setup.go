package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	wan "mesh-dsh/tools"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type videoSetup struct {
	Active  bool
	Message string
}

func (m *marketStore) setupView() videoSetup { m.mu.Lock(); defer m.mu.Unlock(); return m.preparing }
func (m *marketStore) setupNote(s string)    { m.mu.Lock(); m.preparing.Message = s; m.mu.Unlock() }
func (m *marketStore) prepareVideo() error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("自动准备万相环境需要 Apple 芯片 Mac")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || m.preparing.Active {
		return errors.New("环境正在准备，请查看当前进度")
	}
	if m.run != nil && m.run.Active {
		return errors.New("请在本机任务完成后准备环境")
	}
	m.preparing = videoSetup{true, "正在检查本机 Python 环境"}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctxOrBackground(), 3*time.Hour)
		defer cancel()
		e := m.installVideo(ctx)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.preparing.Active = false
		if e == nil {
			m.preparing.Message = "万相已就绪，可以接视频需求。"
		} else {
			m.preparing.Message = e.Error()
		}
	}()
	return nil
}
func setupCommand(ctx context.Context, exe string, args []string, progress func(string)) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1", "PIP_DISABLE_PIP_VERSION_CHECK=1")
	out, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	cmd.Stderr = cmd.Stdout
	if e = cmd.Start(); e != nil {
		return e
	}
	interrupt := context.AfterFunc(ctx, func() { out.Close() })
	defer interrupt()
	s := bufio.NewScanner(out)
	s.Buffer(make([]byte, 4096), 256<<10)
	var last string
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if len(line) > 0 {
			if len(line) > 400 {
				line = line[:400]
			}
			last = line
			if strings.HasPrefix(line, "Verified ") || strings.HasPrefix(line, "下载 ") {
				progress(line)
			}
		}
	}
	if err := s.Err(); err != nil {
		io.Copy(io.Discard, out)
	}
	if e = cmd.Wait(); e != nil {
		return fmt.Errorf("视频环境准备中断，可重试。%s %v", last, e)
	}
	return nil
}
func (m *marketStore) installVideo(ctx context.Context) error {
	root := filepath.Join(m.dir, "video-runtime")
	if e := os.MkdirAll(root, 0700); e != nil {
		return e
	}
	for name, data := range map[string][]byte{"verify_wan_resume.py": wan.WanWorker, "prepare_market_video.py": wan.PrepareWan} {
		if e := writeFile(filepath.Join(root, name), data); e != nil {
			return e
		}
	}
	venv := filepath.Join(root, "env")
	python := filepath.Join(venv, "bin", "python")
	uv, _ := exec.LookPath("uv")
	if uv == "" {
		if user, e := os.UserHomeDir(); e == nil {
			candidate := filepath.Join(user, ".local", "bin", "uv")
			if st, e := os.Stat(candidate); e == nil && st.Mode().IsRegular() {
				uv = candidate
			}
		}
	}
	if _, e := os.Stat(python); e != nil {
		if uv != "" {
			if e = setupCommand(ctx, uv, []string{"venv", "--python", "3.12", venv}, m.setupNote); e != nil {
				return e
			}
		} else {
			var system string
			for _, name := range []string{"python3.12", "python3.11", "python3.13", "python3"} {
				exe, e := exec.LookPath(name)
				if e == nil && exec.CommandContext(ctx, exe, "-c", "import sys;sys.exit(not ((3,11)<=sys.version_info[:2]<=(3,13)))").Run() == nil {
					system = exe
					break
				}
			}
			if system == "" {
				return errors.New("请先安装 uv 或 Python 3.11 至 3.13，或填写已有万相环境的路径")
			}
			if e = setupCommand(ctx, system, []string{"-m", "venv", venv}, m.setupNote); e != nil {
				return e
			}
		}
	}
	deps := []string{"mlx==0.32.4", "einops==0.8.2", "imageio-ffmpeg==0.6.0", "av==16.1.0", "numpy", "tokenizers", "torch", "safetensors"}
	m.setupNote("正在安装本机推理依赖")
	if uv != "" {
		if e := setupCommand(ctx, uv, append([]string{"pip", "install", "--python", python}, deps...), m.setupNote); e != nil {
			return e
		}
	} else if e := setupCommand(ctx, python, append([]string{"-m", "pip", "install"}, deps...), m.setupNote); e != nil {
		return e
	}
	m.setupNote("正在下载并校验万相模型")
	if e := setupCommand(ctx, python, []string{"-B", filepath.Join(root, "prepare_market_video.py"), root}, m.setupNote); e != nil {
		return e
	}
	s, e := m.settings()
	if e != nil {
		return e
	}
	s.Python = python
	s.Source = filepath.Join(root, "source")
	s.Weights = filepath.Join(root, "weights")
	return m.configure(s)
}
