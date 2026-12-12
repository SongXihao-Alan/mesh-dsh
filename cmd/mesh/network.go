package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Pairing admits a personal-space member. Introductions only supply pinned
// identities and routes. Permission to use a model or a tool remains local.
func (a *app) localPeer() *peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.local
	v.Addresses = slices.Clone(v.Addresses)
	return &v
}
func (a *app) introductions(other string) []peer {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.cfg.AutoPeers {
		return nil
	}
	var out []peer
	for id, p := range a.cfg.Peers {
		if id != other && a.cfg.AgentPeers[id] && len(out) < 12 {
			out = append(out, p)
		}
	}
	return out
}
func (a *app) learnRoutes(id string, me *peer, intros []peer, shared bool) error {
	if me != nil && (me.ID != id || !validPeer(*me)) {
		return errors.New("对端联系地址无效")
	}
	if len(intros) > 12 {
		return errors.New("介绍的设备过多")
	}
	a.mu.Lock()
	old, known := a.cfg.Peers[id]
	intro := shared && a.cfg.AgentPeers[id] && a.cfg.AutoPeers
	changed := false
	if known && me != nil {
		changed = old.Name != me.Name || !slices.Equal(mergeRoutes(me.Addresses, old.Addresses), old.Addresses)
	}
	if intro {
		for _, p := range intros {
			_, knownPeer := a.cfg.Peers[p.ID]
			if !knownPeer && p.ID != a.id && !a.cfg.Blocked[p.ID] && validPeer(p) {
				changed = true
				break
			}
		}
	}
	a.mu.Unlock()
	if !known || !changed {
		return nil
	}
	return a.change(func(c *config) error {
		old, ok := c.Peers[id]
		if !ok {
			return nil
		}
		if me != nil {
			p := *me
			p.Addresses = mergeRoutes(p.Addresses, old.Addresses)
			c.Peers[id] = p
		}
		if !shared || !c.AutoPeers || !c.AgentPeers[id] {
			return nil
		}
		for _, p := range intros {
			if _, exists := c.Peers[p.ID]; exists || p.ID == a.id || c.Blocked[p.ID] || !validPeer(p) || len(c.Peers) >= 16 {
				continue
			}
			c.Peers[p.ID] = p
			c.AgentPeers[p.ID] = true
		}
		return nil
	})
}
func mergeRoutes(current, previous []string) []string {
	out := slices.Clone(current)
	for _, v := range previous {
		if len(out) >= 16 {
			break
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
func defaultGateway(ctx context.Context) (string, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "/sbin/route", "-n", "get", "default")
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "(Get-NetRoute -AddressFamily IPv4 -DestinationPrefix '0.0.0.0/0' | Sort-Object RouteMetric | Select-Object -First 1).NextHop")
	default:
		return "", errors.New("系统没有提供默认网关")
	}
	data, err := cmd.Output()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if runtime.GOOS == "darwin" {
			k, v, ok := strings.Cut(line, ":")
			if !ok || strings.TrimSpace(k) != "gateway" {
				continue
			}
			line = v
		}
		ip, err := netip.ParseAddr(strings.TrimSpace(line))
		if err == nil && ip.Is4() && ip.IsPrivate() {
			return net.JoinHostPort(ip.String(), "5351"), nil
		}
	}
	return "", errors.New("未找到支持的家庭网关")
}
func pmp(gateway string, request []byte, size int) ([]byte, error) {
	c, err := net.DialTimeout("udp4", gateway, time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	for _, timeout := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second} {
		c.SetDeadline(time.Now().Add(timeout))
		if _, err = c.Write(request); err != nil {
			return nil, err
		}
		buf := make([]byte, 64)
		n, e := c.Read(buf)
		if e != nil {
			continue
		}
		if n != size || buf[0] != 0 || buf[1] != request[1]+128 || binary.BigEndian.Uint16(buf[2:4]) != 0 {
			return nil, errors.New("路由器未接受自动直连请求")
		}
		return buf[:n], nil
	}
	return nil, errors.New("路由器没有响应自动直连请求")
}
func mapPort(gateway string, port, external uint16, lifetime uint32) (uint16, time.Duration, error) {
	if port == 0 {
		return 0, 0, errors.New("设备端口无效")
	}
	req := make([]byte, 12)
	req[1] = 2
	binary.BigEndian.PutUint16(req[4:6], port)
	binary.BigEndian.PutUint16(req[6:8], external)
	binary.BigEndian.PutUint32(req[8:], lifetime)
	rep, e := pmp(gateway, req, 16)
	if e != nil {
		return 0, 0, e
	}
	if binary.BigEndian.Uint16(rep[8:10]) != port {
		return 0, 0, errors.New("路由器返回了其他设备端口")
	}
	return binary.BigEndian.Uint16(rep[10:12]), time.Second * time.Duration(binary.BigEndian.Uint32(rep[12:])), nil
}
func publicV4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("198.18.0.0/15").Contains(ip)
}
func (a *app) networkLoop(ctx context.Context, addr net.Addr, manual string) {
	host, p, _ := net.SplitHostPort(addr.String())
	port, _ := strconv.Atoi(p)
	var gateway, mapped, routeKey string
	var external uint16
	var retry time.Time
	cleanup := func() {
		if external != 0 {
			mapPort(gateway, uint16(port), 0, 0)
		}
		gateway = ""
		mapped = ""
		external = 0
	}
	defer cleanup()
	for {
		routes, e := contacts(addr, manual)
		if e != nil {
			routes = a.localPeer().Addresses
		}
		a.mu.Lock()
		enabled := a.cfg.Router
		a.mu.Unlock()
		key := strings.Join(routes, ",")
		if key != routeKey || !enabled {
			cleanup()
			retry = time.Time{}
			routeKey = key
		}
		msg := ""
		if enabled && (host == "::" || host == "0.0.0.0") && time.Now().After(retry) {
			retry = time.Now().Add(time.Minute)
			lookup, done := context.WithTimeout(ctx, 3*time.Second)
			g, err := defaultGateway(lookup)
			done()
			if err == nil {
				if gateway != "" && g != gateway {
					cleanup()
				}
				gateway = g
				b, x := pmp(g, []byte{0, 0}, 12)
				if x == nil {
					ip := netip.AddrFrom4([4]byte(b[8:12]))
					if publicV4(ip) {
						assigned, life, x := mapPort(g, uint16(port), external, 1800)
						if x == nil && assigned > 0 && life > 0 {
							external = assigned
							mapped = net.JoinHostPort(ip.String(), strconv.Itoa(int(assigned)))
							retry = time.Now().Add(life / 2)
						} else {
							mapped = ""
							msg = "路由器未分配直连端口"
						}
					} else {
						mapped = ""
						msg = "网关位于上级内网，可尝试其他可达地址"
					}
				} else {
					mapped = ""
					msg = "路由器未响应，仍会尝试已有直连地址"
				}
			} else {
				mapped = ""
				msg = "未找到支持自动映射的家庭网关"
			}
		}
		if mapped != "" {
			routes = mergeRoutes([]string{mapped}, routes)
			msg = "路由器已分配直连地址"
		}
		a.mu.Lock()
		a.local.Addresses = routes
		if !enabled || msg != "" {
			a.networkStatus = msg
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-a.networkWake:
		case <-time.After(15 * time.Second):
		}
	}
}

type availability struct {
	Ready, Allow bool
	Model        string
}

func (a *app) availabilityFor(id string) *availability {
	a.worker.mu.Lock()
	key := a.worker.key
	a.worker.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.cfg.Model
	return &availability{Ready: m.Model != "" && (key != "" || m.Provider == "compatible" || m.Provider == "ollama"), Allow: a.cfg.JobPeers[id], Model: m.Model}
}
func (a *app) seenPeer(id string, info *availability) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen[id] = time.Now()
	if info != nil && len(info.Model) < 200 {
		a.capabilities[id] = *info
	}
}
