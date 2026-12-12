package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const proto = "mesh-inbox/1"

type frame struct {
	Market     *marketPacket `json:",omitempty"`
	Capability *availability `json:",omitempty"`
	Members    []peer        `json:",omitempty"`
	Roster     string        `json:",omitempty"`
	Packets    [][]byte      `json:",omitempty"`
	Group      string        `json:",omitempty"`
	Have       int           `json:",omitempty"`
	Entry      *event        `json:",omitempty"`
	Op         string
	Device     *peer  `json:",omitempty"`
	Token      string `json:",omitempty"`
	File       *item  `json:",omitempty"`
	Offset     int64  `json:",omitempty"`
	Data       []byte `json:",omitempty"`
	Hash       string `json:",omitempty"`
	Receipt    string `json:",omitempty"`
	Error      string `json:",omitempty"`
}
type link struct {
	public bool
	c      net.Conn
	r      *bufio.Reader
}

func newLink(c net.Conn) *link { return &link{c: c, r: bufio.NewReader(c)} }
func (l *link) write(m frame) error {
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if len(b) > blockSize*2 {
		return errors.New("消息太长")
	}
	l.c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(b)))
	_, e = io.Copy(l.c, io.MultiReader(bytes.NewReader(size[:]), bytes.NewReader(b)))
	return e
}
func (l *link) read() (frame, error) {
	var m frame
	var hdr [4]byte
	l.c.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, e := io.ReadFull(l.r, hdr[:]); e != nil {
		return m, e
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > blockSize*2 {
		return m, errors.New("消息长度无效")
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(l.r, b); e != nil {
		return m, e
	}
	if e := json.Unmarshal(b, &m); e != nil {
		return m, e
	}
	if m.Op == "error" {
		return m, fmt.Errorf("对端：%s", m.Error)
	}
	return m, nil
}
func (l *link) expect(op string) (frame, error) {
	m, e := l.read()
	if e == nil && m.Op != op {
		e = errors.New("设备协议不匹配")
	}
	return m, e
}
func (a *app) tlsConfig(server bool, pin string) *tls.Config {
	c := &tls.Config{Certificates: []tls.Certificate{a.cert}, MinVersion: tls.VersionTLS13, NextProtos: []string{proto}, SessionTicketsDisabled: true}
	if server {
		c.ClientAuth = tls.RequireAnyClientCert
	} else {
		c.InsecureSkipVerify = true
	} // Direct invitations pin the exact peer certificate instead of a public CA.
	c.VerifyConnection = func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) != 1 || s.NegotiatedProtocol != proto {
			return errors.New("设备身份或协议无效")
		}
		cert := s.PeerCertificates[0]
		now := time.Now()
		if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
			return errors.New("设备证书已过期")
		}
		if !server && fingerprint(cert.Raw) != pin {
			return errors.New("设备指纹不匹配")
		}
		return nil
	}
	return c
}
func validAddress(s string) bool {
	h, p, e := net.SplitHostPort(s)
	if e != nil {
		return false
	}
	ip, e := netip.ParseAddr(h)
	n, err := strconv.Atoi(p)
	return e == nil && err == nil && n > 0 && n <= 65535 && !ip.IsUnspecified() && !ip.IsMulticast() && ip.Zone() == ""
}
func validPeer(p peer) bool {
	if !hexID(p.ID, 32) || !safeName(p.Name) || len(p.Addresses) == 0 || len(p.Addresses) > 16 {
		return false
	}
	for _, s := range p.Addresses {
		if !validAddress(s) {
			return false
		}
	}
	return true
}
func encodeCard(c invitation) string {
	b, _ := json.Marshal(c)
	return "mesh1." + base64.RawURLEncoding.EncodeToString(b)
}
func decodeCard(s string) (invitation, error) {
	var c invitation
	if !strings.HasPrefix(s, "mesh1.") || len(s) > 8192 {
		return c, errors.New("邀请格式无效")
	}
	b, e := base64.RawURLEncoding.DecodeString(s[6:])
	if e != nil {
		return c, e
	}
	if e = json.Unmarshal(b, &c); e != nil {
		return c, e
	}
	if !hexID(c.Token, 32) || !c.Until.After(time.Now()) || !validPeer(c.Owner) {
		return c, errors.New("邀请无效或已过期")
	}
	return c, nil
}
func (a *app) change(fn func(*config) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	backup, e := json.Marshal(a.cfg)
	if e != nil {
		return e
	}
	if e = fn(&a.cfg); e == nil {
		e = a.save()
	}
	if e != nil {
		var old config
		if json.Unmarshal(backup, &old) == nil {
			a.cfg = old
		}
	}
	return e
}
func sameToken(x, y string) bool { return subtle.ConstantTimeCompare([]byte(x), []byte(y)) == 1 }
func (a *app) incomingPair(l *link, id string, m frame) error {
	if m.Device == nil || m.Device.ID != id || id == a.id || !validPeer(*m.Device) {
		return errors.New("加入设备无效")
	}
	a.mu.Lock()
	_, known := a.cfg.Peers[id]
	a.mu.Unlock()
	if known {
		return l.write(frame{Op: "paired"})
	}
	e := a.change(func(c *config) error {
		if c.Invite == nil || !time.Now().Before(c.Invite.Until) || !sameToken(m.Token, c.Invite.Token) {
			return errors.New("邀请无效或已过期")
		}
		if c.Pending != nil && c.Pending.ID != id {
			return errors.New("邀请已在使用")
		}
		c.Pending = m.Device
		return nil
	})
	if e != nil {
		return e
	}
	return l.write(frame{Op: "pending"})
}
func (a *app) claim(k string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy[k] {
		return false
	}
	a.busy[k] = true
	return true
}
func (a *app) release(k string)  { a.mu.Lock(); delete(a.busy, k); a.mu.Unlock() }
func (a *app) note(id, s string) { a.mu.Lock(); a.notes[id] = s; a.mu.Unlock() }
func (a *app) sendOne(l *link, id string, m item) error {
	if !a.trusted(id) {
		return errors.New("设备已移除")
	}
	a.mu.Lock()
	a.active[m.ID] = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.active, m.ID); a.mu.Unlock() }()
	if e := l.write(frame{Op: "offer", File: &m}); e != nil {
		return e
	}
	ack, e := l.expect("offset")
	if e != nil {
		return e
	}
	if ack.Offset < 0 || ack.Offset > m.Size {
		return errors.New("续传位置无效")
	}
	dir := filepath.Join(a.dir, "out", m.ID)
	if ack.Receipt == "" {
		f, e := os.Open(filepath.Join(dir, "data"))
		if e != nil {
			return e
		}
		defer f.Close()
		if _, e = f.Seek(ack.Offset, io.SeekStart); e != nil {
			return e
		}
		buf := make([]byte, blockSize)
		for pos := ack.Offset; pos < m.Size; {
			if !a.trusted(id) {
				return errors.New("设备已移除")
			}
			n, e := io.ReadFull(f, buf[:min(int64(len(buf)), m.Size-pos)])
			if e != nil {
				return e
			}
			if e = l.write(frame{Op: "chunk", Offset: pos, Data: buf[:n], Hash: fingerprint(buf[:n])}); e != nil {
				return e
			}
			got, e := l.expect("offset")
			if e != nil {
				return e
			}
			pos += int64(n)
			if got.Offset != pos {
				return errors.New("持久化位置不匹配")
			}
		}
		if e = f.Close(); e != nil {
			return e
		}
		m.Awaiting = true
		if e = putJSON(filepath.Join(dir, "meta"), m); e != nil {
			return e
		}
		if e = l.write(frame{Op: "finish"}); e != nil {
			return e
		}
		ack, e = l.expect("delivered")
		if e != nil {
			return e
		}
	}
	if ack.Receipt != id+"."+m.ID {
		return errors.New("回执与投递不匹配")
	}
	a.files.Lock()
	defer a.files.Unlock()
	m.Awaiting = false
	m.Receipt = ack.Receipt
	if e = putJSON(filepath.Join(dir, "meta"), m); e != nil {
		return e
	}
	e = os.Remove(filepath.Join(dir, "data"))
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	return e
}
func (a *app) push(l *link, id string, share bool, have int) error {
	if share {
		events, e := a.journal.batch(a.id, have)
		if e != nil {
			return e
		}
		for _, v := range events {
			if !a.canShare(id) {
				return errors.New("共享已关闭")
			}
			if e = l.write(frame{Op: "entry", Entry: &v}); e != nil {
				return e
			}
			if _, e = l.expect("saved"); e != nil {
				return e
			}
		}
	}
	k := "send/" + id
	if a.claim(k) {
		defer a.release(k)
		items, e := listItems(filepath.Join(a.dir, "out"))
		if e != nil {
			return e
		}
		slices.Reverse(items)
		for _, m := range items {
			if m.Peer == id && m.Receipt == "" {
				if e = a.sendOne(l, id, m); e != nil {
					return e
				}
				break
			}
		}
	}
	return l.write(frame{Op: "turn"})
}
func (a *app) receiveOne(l *link, id string, m item) error {
	if !a.trusted(id) {
		return errors.New("设备已移除")
	}
	if !hexID(m.ID, 16) {
		return errors.New("投递标识无效")
	}
	k := "receive/" + key(id, m.ID)
	if !a.claim(k) {
		return errors.New("正在接收该文件")
	}
	defer a.release(k)
	pos, receipt, e := a.offer(id, m)
	if e != nil {
		return e
	}
	if e = l.write(frame{Op: "offset", Offset: pos, Receipt: receipt}); e != nil || receipt != "" {
		return e
	}
	f, e := os.OpenFile(filepath.Join(a.dir, "partial", key(id, m.ID), "data"), os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if _, e = f.Seek(pos, io.SeekStart); e != nil {
		return e
	}
	for pos < m.Size {
		ch, e := l.expect("chunk")
		if e != nil {
			return e
		}
		if !a.trusted(id) {
			return errors.New("设备已移除")
		}
		n := int64(len(ch.Data))
		if ch.Offset != pos || n == 0 || n > blockSize || pos+n > m.Size || fingerprint(ch.Data) != ch.Hash {
			return errors.New("文件分块校验失败")
		}
		if _, e = f.Write(ch.Data); e != nil {
			return e
		}
		if e = f.Sync(); e != nil {
			return e
		}
		pos += n
		if e = l.write(frame{Op: "offset", Offset: pos}); e != nil {
			return e
		}
	}
	if e = f.Close(); e != nil {
		return e
	}
	if _, e = l.expect("finish"); e != nil {
		return e
	}
	receipt, e = a.finish(id, m)
	if e != nil {
		return e
	}
	return l.write(frame{Op: "delivered", Receipt: receipt})
}
func (a *app) pull(l *link, id string, share bool) error {
	for {
		m, e := l.read()
		if e != nil {
			return e
		}
		if m.Op == "turn" {
			return nil
		}
		if m.Op == "entry" {
			if !share || m.Entry == nil || !a.canShare(id) {
				return errors.New("会话共享未授权")
			}
			if e = a.journal.receive(id, *m.Entry); e != nil {
				return e
			}
			if e = l.write(frame{Op: "saved"}); e != nil {
				return e
			}
			continue
		}
		if m.Op != "offer" || m.File == nil {
			return errors.New("预期文件清单")
		}
		if e = a.receiveOne(l, id, *m.File); e != nil {
			return e
		}
	}
}
func (a *app) servePeer(raw net.Conn) {
	defer raw.Close()
	c := tls.Server(raw, a.tlsConfig(true, ""))
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if e := c.Handshake(); e != nil {
		return
	}
	id := fingerprint(c.ConnectionState().PeerCertificates[0].Raw)
	l := newLink(c)
	m, e := l.read()
	if e != nil {
		return
	}
	switch m.Op {
	case "market":
		e = a.serveMarket(l, id, m.Market)
	case "pair":
		e = a.incomingPair(l, id, m)
	case "sync":
		if !a.trusted(id) {
			e = errors.New("设备尚未配对")
			break
		}
		a.note(id, "已连接")
		group := a.group(id)
		share := group != "" && m.Group == group
		if e = a.learnRoutes(id, m.Device, m.Members, share); e != nil {
			break
		}
		a.seenPeer(id, m.Capability)
		reply := frame{Op: "ready", Device: a.localPeer()}
		if share {
			reply.Members = a.introductions(id)
			reply.Capability = a.availabilityFor(id)
			reply.Group = group
			reply.Have = a.journal.count(id)
			if e = a.coord.receive(id, m.Roster, m.Packets); e != nil {
				break
			}
			reply.Roster, reply.Packets = a.coord.batchFor(id)
		}
		if e = l.write(reply); e == nil {
			e = a.pull(l, id, share)
		}
		if e == nil {
			e = a.push(l, id, share, m.Have)
		}
	default:
		e = errors.New("未知请求")
	}
	if e != nil {
		l.write(frame{Op: "error", Error: e.Error()})
		if a.trusted(id) {
			a.note(id, e.Error())
		}
	}
}
func (a *app) dial(p peer, join *joining) error {
	var last error
	for _, address := range p.Addresses {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: a.tlsConfig(false, p.ID)}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		conn, e := d.DialContext(ctx, "tcp", address)
		cancel()
		if e != nil {
			last = e
			continue
		}
		defer conn.Close()
		l := newLink(conn)
		if join != nil {
			if e = l.write(frame{Op: "pair", Device: a.localPeer(), Token: join.Card.Token}); e != nil {
				return e
			}
			reply, e := l.read()
			if e != nil {
				return e
			}
			if reply.Op == "pending" {
				if !join.Requested {
					return a.change(func(c *config) error {
						if c.Joining != nil && c.Joining.Card.Token == join.Card.Token {
							c.Joining.Requested = true
						}
						return nil
					})
				}
				return nil
			}
			if reply.Op != "paired" {
				return errors.New("配对响应无效")
			}
			return a.change(func(c *config) error {
				if c.Joining == nil || c.Joining.Card.Token != join.Card.Token {
					return errors.New("邀请已取消")
				}
				delete(c.Blocked, p.ID)
				c.Peers[p.ID] = p
				if join.Card.AgentID != "" {
					c.AgentID = join.Card.AgentID
					c.GroupBound = true
					c.AgentPeers[p.ID] = true
				}
				c.Joining = nil
				return nil
			})
		}
		group := a.group(p.ID)
		hello := frame{Op: "sync", Device: a.localPeer(), Group: group, Have: a.journal.count(p.ID)}
		if group != "" {
			hello.Capability = a.availabilityFor(p.ID)
			hello.Members = a.introductions(p.ID)
			hello.Roster, hello.Packets = a.coord.batchFor(p.ID)
		}
		if e = l.write(hello); e != nil {
			return e
		}
		ready, e := l.expect("ready")
		if e != nil {
			return e
		}
		a.note(p.ID, "已连接")
		a.seenPeer(p.ID, ready.Capability)
		share := group != "" && ready.Group == group
		if e = a.learnRoutes(p.ID, ready.Device, ready.Members, share); e != nil {
			return e
		}
		if share {
			if e = a.coord.receive(p.ID, ready.Roster, ready.Packets); e != nil {
				return e
			}
		}
		if e = a.push(l, p.ID, share, ready.Have); e != nil {
			return e
		}
		return a.pull(l, p.ID, share)
	}
	if last == nil {
		return errors.New("缺少对端联系地址")
	}
	return fmt.Errorf("等待连接")
}
func (a *app) poll() {
	a.mu.Lock()
	ps := make([]peer, 0, len(a.cfg.Peers))
	for _, p := range a.cfg.Peers {
		ps = append(ps, p)
	}
	var j *joining
	if a.cfg.Joining != nil {
		v := *a.cfg.Joining
		j = &v
	}
	a.mu.Unlock()
	start := func(p peer, j *joining) {
		k := "dial/" + p.ID
		if !a.claim(k) {
			return
		}
		go func() {
			defer a.release(k)
			if e := a.dial(p, j); e != nil {
				a.note(p.ID, e.Error())
			}
		}()
	}
	if j != nil && time.Now().Before(j.Card.Until) {
		start(j.Card.Owner, j)
	}
	for _, p := range ps {
		start(p, nil)
	}
}

func (a *app) group(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.cfg.Peers[id]; ok && a.cfg.AgentPeers[id] {
		return a.cfg.AgentID
	}
	return ""
}
func (a *app) canShare(id string) bool { return a.group(id) != "" }
