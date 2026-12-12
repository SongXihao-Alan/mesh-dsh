package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

func dataDir() string {
	if p := os.Getenv("MESH_DSH_DATA"); p != "" {
		return p
	}
	p, e := os.UserConfigDir()
	if e != nil {
		panic(e)
	}
	return filepath.Join(p, "Mesh DSH")
}
func getControl(dir string) (localAPI, error) {
	var ctl localAPI
	e := readJSON(filepath.Join(dir, "control.json"), &ctl)
	if e != nil {
		return ctl, errors.New("请先打开 Mesh DSH 应用")
	}
	return ctl, nil
}
func browser(addr string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", addr)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", addr)
	default:
		c = exec.Command("xdg-open", addr)
	}
	return c.Run()
}
func contacts(listen net.Addr, extra string) ([]string, error) {
	h, port, e := net.SplitHostPort(listen.String())
	if e != nil {
		return nil, e
	}
	var result []string
	add := func(s string) {
		if validAddress(s) && !slices.Contains(result, s) && len(result) < 16 {
			result = append(result, s)
		}
	}
	if extra != "" {
		if !validAddress(extra) {
			return nil, errors.New("advertise 需要 IP:端口")
		}
		add(extra)
	}
	ip, e := netip.ParseAddr(h)
	if e != nil {
		return nil, e
	}
	if ip.IsUnspecified() {
		addrs, e := net.InterfaceAddrs()
		if e != nil {
			return nil, e
		}
		for _, v := range addrs {
			p, e := netip.ParsePrefix(v.String())
			if e != nil {
				continue
			}
			ip := p.Addr().Unmap()
			if ip.IsGlobalUnicast() {
				add(net.JoinHostPort(ip.String(), port))
			}
		}
	} else {
		add(net.JoinHostPort(h, port))
	}
	if len(result) == 0 {
		add(net.JoinHostPort("127.0.0.1", port))
	}
	return result, nil
}
func serve(args []string) error {
	fs := flag.NewFlagSet("mesh", flag.ContinueOnError)
	dir := fs.String("data", dataDir(), "设备数据目录")
	host, _ := os.Hostname()
	name := fs.String("name", host, "此设备名称")
	listen := fs.String("listen", ":45326", "设备直连监听地址")
	extra := fs.String("advertise", "", "额外的可达 IP:端口")
	headless := fs.Bool("headless", false, "后台运行并输出本机入口")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if !safeName(*name) {
		return errors.New("无效设备名称")
	}
	if e := os.MkdirAll(*dir, 0700); e != nil {
		return e
	}
	lock, e := lockProfile(filepath.Join(*dir, "instance.lock"))
	if e != nil {
		ctl, err := getControl(*dir)
		if err == nil {
			if resp, err := ctl.request("GET", "/state", nil); err == nil {
				resp.Body.Close()
				entry := ctl.URL + "/#" + ctl.Token
				if *headless {
					fmt.Println(entry)
					return nil
				}
				return browser(entry)
			}
		}
		return fmt.Errorf("设备数据目录正在使用或无法锁定: %w", e)
	}
	defer lock.Close()
	a, e := openApp(*dir, *name)
	if e != nil {
		return e
	}
	if e = a.coord.init(a.dir, a.id, a.cfg.AgentID, nil); e != nil {
		return e
	}
	wire, e := net.Listen("tcp", *listen)
	if e != nil && *listen == ":45326" {
		wire, e = net.Listen("tcp", ":0")
	}
	if e != nil {
		return fmt.Errorf("设备端口无法监听: %w", e)
	}
	defer wire.Close()
	addresses, e := contacts(wire.Addr(), *extra)
	if e != nil {
		return e
	}
	a.local = peer{ID: a.id, Name: a.cfg.Me, Addresses: addresses}
	loop, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	defer loop.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	networkDone := make(chan struct{})
	go func() { defer close(networkDone); a.networkLoop(ctx, wire.Addr(), *extra) }()
	defer func() { cancel(); <-networkDone }()
	u := &ui{a: a, token: randomID(32), host: loop.Addr().String(), stop: cancel}
	ctl := localAPI{URL: "http://" + u.host, Token: u.token}
	control := filepath.Join(*dir, "control.json")
	if e = putJSON(control, ctl); e != nil {
		return e
	}
	defer os.Remove(control)
	a.market.ctx = ctx
	defer func() { cancel(); a.market.shutdown() }()
	a.startWorker(ctl.URL)
	defer a.stopWorker()
	srv := &http.Server{Handler: u, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	errCh := make(chan error, 2)
	go func() { errCh <- srv.Serve(loop) }()
	go func() {
		slots := make(chan struct{}, 16)
		for {
			c, e := wire.Accept()
			if e != nil {
				errCh <- e
				return
			}
			select {
			case slots <- struct{}{}:
				go func() { defer func() { <-slots }(); a.servePeer(c) }()
			default:
				c.Close()
			}
		}
	}()
	entry := ctl.URL + "/#" + ctl.Token
	if *headless {
		fmt.Println(entry)
	} else if e = browser(entry); e != nil {
		fmt.Println("请在本机浏览器打开", entry)
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	a.poll()
	for {
		select {
		case <-ctx.Done():
			shut, done := context.WithTimeout(context.Background(), 2*time.Second)
			defer done()
			return srv.Shutdown(shut)
		case e := <-errCh:
			return e
		case <-ticker.C:
			a.pollMarket()
			a.runSchedules(time.Now())
			a.coord.tick()
			a.dispatch()
			a.poll()
		}
	}
}
func run() error {
	args := os.Args[1:]
	// Let Launch Services invoke the app again when the browser tab has been closed.
	if runtime.GOOS == "darwin" && len(args) == 0 {
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		if strings.HasSuffix(filepath.Dir(exe), ".app/Contents/MacOS") {
			child := exec.Command(exe, "serve")
			if e = child.Start(); e != nil {
				return e
			}
			return child.Process.Release()
		}
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return serve(args)
	}
	switch args[0] {
	case "video-link":
		if len(args) != 2 {
			return errors.New("视频广场链接无效")
		}
		return launchTrial(args[1])
	case "serve":
		return serve(args[1:])
	case "send":
		fs := flag.NewFlagSet("send", flag.ContinueOnError)
		dir := fs.String("data", dataDir(), "设备数据目录")
		id := fs.String("to", "", "设备指纹")
		if e := fs.Parse(args[1:]); e != nil {
			return e
		}
		if fs.NArg() != 1 || !hexID(*id, 32) {
			return errors.New("用法：mesh send --to 设备指纹 文件")
		}
		c, e := getControl(*dir)
		if e != nil {
			return e
		}
		f, e := os.Open(fs.Arg(0))
		if e != nil {
			return e
		}
		defer f.Close()
		s, e := f.Stat()
		if e != nil || !s.Mode().IsRegular() {
			return errors.New("请选择普通文件")
		}
		m, e := c.send(*id, filepath.Base(f.Name()), f)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(m)
	case "market-wasi":
		if len(args) != 2 {
			return errors.New("需要指定 WASI 模块")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return wasiProject(ctx, args[1], os.Stdout)
	case "task-tools":
		return serveTaskTools()
	case "mcp":
		return serveMCP(args[1:])
	default:
		return errors.New("支持 serve、send、mcp")
	}
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
