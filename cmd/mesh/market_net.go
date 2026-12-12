package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

func marketCard(p peer) string {
	b, _ := json.Marshal(p)
	return "market1." + base64.RawURLEncoding.EncodeToString(b)
}
func marketContact(card string) (peer, error) {
	var p peer
	card = strings.TrimSpace(card)
	if len(card) > 4096 || !strings.HasPrefix(card, "market1.") {
		return p, errors.New("请粘贴完整的市场连接码")
	}
	b, e := base64.RawURLEncoding.DecodeString(card[8:])
	if e != nil || json.Unmarshal(b, &p) != nil || !validPeer(p) {
		return peer{}, errors.New("市场连接码无效")
	}
	return p, nil
}
func (m *marketStore) enabled() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.db.Enabled }
func (m *marketStore) remember(p peer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.db.Nodes[p.ID]
	if ok && old.Name == p.Name && slices.Equal(old.Addresses, p.Addresses) {
		return nil
	}
	if !ok && len(m.db.Nodes) >= marketPeerLimit {
		return errors.New("市场节点列表已满")
	}
	m.db.Nodes[p.ID] = p
	if e := m.save(); e != nil {
		if ok {
			m.db.Nodes[p.ID] = old
		} else {
			delete(m.db.Nodes, p.ID)
		}
		return e
	}
	return nil
}
func (m *marketStore) contact(id string) (peer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.db.Nodes[id]
	if !ok && m.public != nil && m.public.ctx.Err() == nil && m.public.routes[id] != "" {
		return publicMember(id), nil
	}
	if !ok {
		return p, errors.New("未找到发布人的市场节点")
	}
	return p, nil
}
func advertised(p peer, observed string, referral bool) peer {
	host, _, _ := net.SplitHostPort(observed)
	seen, _ := netip.ParseAddr(host)
	var addresses []string
	for _, s := range p.Addresses {
		a, e := netip.ParseAddrPort(s)
		if e != nil {
			continue
		}
		ip := a.Addr().Unmap()
		// An introduction may never nominate arbitrary private services on the receiver's LAN.
		if ip == seen.Unmap() || referral && (publicV4(ip) || ip.Is6() && ip.IsGlobalUnicast() && !ip.IsPrivate()) {
			addresses = append(addresses, s)
		}
	}
	p.Addresses = addresses
	return p
}
func (a *app) connectMarket(ctx context.Context, p peer) (*link, error) {
	var last error
	for _, address := range p.Addresses {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: a.tlsConfig(false, p.ID)}
		c, e := d.DialContext(ctx, "tcp", address)
		if e == nil {
			return newLink(c), nil
		}
		last = e
	}
	m := &a.market
	m.mu.Lock()
	pn := m.public
	if pn != nil && pn.ctx.Err() == nil && pn.host != nil && pn.routes[p.ID] != "" {
		h, target := pn.host, pn.routes[p.ID]
		m.mu.Unlock()
		l, _, e := a.publicStream(ctx, h, target, p.ID)
		if e == nil {
			return l, nil
		}
		last = e
	} else {
		m.mu.Unlock()
	}
	return nil, fmt.Errorf("无法直连市场节点 %s：%w", p.Name, last)
}
func (a *app) listMarket(p peer) error {
	ctx, cancel := context.WithTimeout(a.market.ctxOrBackground(), 8*time.Second)
	defer cancel()
	l, e := a.connectMarket(ctx, p)
	if e != nil {
		return e
	}
	defer l.c.Close()
	return a.readMarket(ctx, p, l)
}
func (a *app) readMarket(ctx context.Context, p peer, l *link) error {
	var e error
	began := time.Now()
	query := marketPacket{Op: "list"}
	if !l.public {
		query.Node = a.localPeer()
	}
	if e = l.write(frame{Op: "market", Market: &query}); e != nil {
		return e
	}
	interrupt := context.AfterFunc(ctx, func() { l.c.Close() })
	defer interrupt()
	var v marketPacket
	for {
		f, e := l.read()
		if e != nil {
			return e
		}
		if (f.Op != "market-page" && f.Op != "market-ok") || f.Market == nil || len(f.Market.Orders) > 8 || len(v.Orders)+len(f.Market.Orders) > marketOrdersLimit || len(f.Market.Nodes) > marketPeerLimit {
			return errors.New("无效市场目录")
		}
		for i, o := range f.Market.Orders {
			f.Market.Orders[i].DirectoryOwner = l.directoryOwner()
			if !validMarketOrder(o, p.ID) || !eligibleTrial(o) || len(o.Allowed) > 0 {
				return errors.New("市场订单格式无效")
			}
		}
		v.Orders = append(v.Orders, f.Market.Orders...)
		if f.Op == "market-ok" {
			v.Nodes = f.Market.Nodes
			break
		}
		if len(f.Market.Orders) != 8 {
			return errors.New("无效市场分页")
		}
	}
	m := &a.market
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !l.public {
		if e = m.remember(p); e != nil {
			return e
		}
	} else {
		v.Nodes = nil
	}
	for _, n := range v.Nodes {
		if n.ID == p.ID || n.ID == a.id || !validPeer(n) {
			continue
		}
		n = advertised(n, l.c.RemoteAddr().String(), true)
		if len(n.Addresses) > 0 {
			if _, err := m.contact(n.ID); err != nil {
				_ = m.remember(n)
			}
		}
	}
	m.mu.Lock()
	for i, o := range v.Orders {
		for _, prior := range m.cache[p.ID] {
			if prior.ID == o.ID && prior.Revision > o.Revision {
				v.Orders[i] = prior
				break
			}
		}
	}
	m.cache[p.ID] = v.Orders
	if r := m.run; r != nil && r.Active && r.Owner == p.ID && r.Phase != "sending" && !r.started.After(began) {
		found := false
		for _, o := range v.Orders {
			if o.ID != r.ID {
				continue
			}
			found = true
			if o.Revision > r.revision && !ownsAttempt(o, a.id, marketPacket{Attempt: r.Attempt}) {
				r.cancel()
			}
			break
		}
		if !found {
			r.cancel()
		}
	}
	m.seen[p.ID] = time.Now()
	m.mu.Unlock()
	return nil
}
func (m *marketStore) ctxOrBackground() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}
func (a *app) pollMarket() {
	a.syncTrialDirectory()
	paired := a.pairedMarketContacts()
	a.startPlaza()
	m := &a.market
	m.mu.Lock()
	members := m.membersLocked()
	for id, p := range paired {
		members[id] = p
	}
	if !m.db.Enabled || m.closing || m.refreshing || time.Now().Before(m.next) || len(members) == 0 {
		m.mu.Unlock()
		return
	}
	peers := make([]peer, 0, len(members))
	for _, p := range members {
		peers = append(peers, p)
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	count := min(4, len(peers))
	start := m.cursor % len(peers)
	m.cursor = (start + count) % len(peers)
	m.refreshing = true
	m.next = time.Now().Add(6 * time.Second)
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		defer func() { m.mu.Lock(); m.refreshing = false; m.mu.Unlock() }()
		var batch sync.WaitGroup
		for i := 0; i < count; i++ {
			p := peers[(start+i)%len(peers)]
			batch.Add(1)
			go func() { defer batch.Done(); _ = a.listMarket(p) }()
		}
		batch.Wait()
		a.matchOffer()
	}()
}
func (m *marketStore) observe(o marketOrder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.cache[o.Owner]
	for i := range v {
		if v[i].ID == o.ID {
			if o.Revision >= v[i].Revision {
				v[i] = o
			}
			return
		}
	}
	m.cache[o.Owner] = append(v, o)
}
func stagedBlob(dir, name string, r io.Reader, limit int64) (string, *marketBlob, error) {
	if !safeName(name) {
		return "", nil, errors.New("无效文件名")
	}
	f, e := os.CreateTemp(dir, ".upload-")
	if e != nil {
		return "", nil, e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if e == nil && (n <= 0 || n > limit) {
		e = errors.New("文件为空或超过大小上限")
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		os.Remove(f.Name())
		return "", nil, e
	}
	return f.Name(), &marketBlob{Name: name, Size: n, Hash: hex.EncodeToString(h.Sum(nil))}, nil
}
func (a *app) serveMarket(l *link, actor string, p *marketPacket) error {
	m := &a.market
	if p == nil || !m.enabled() {
		return errors.New("市场未开启")
	}
	if p.Op != "list" {
		m.mu.Lock()
		o, ok := m.db.Orders[p.ID]
		m.mu.Unlock()
		if !ok || !a.permittedTrial(o, actor) {
			return errors.New("该订单不可用")
		}
	}
	reply := marketPacket{}
	switch p.Op {
	case "list":
		if !l.public {
			if p.Node == nil || !validPeer(*p.Node) || p.Node.ID != actor {
				return errors.New("市场节点身份不匹配")
			}
			n := advertised(*p.Node, l.c.RemoteAddr().String(), false)
			if len(n.Addresses) > 0 {
				_ = m.remember(n)
			}
		}
		orders, e := m.catalog()
		if e != nil {
			return e
		}
		visible := orders[:0]
		for _, o := range orders {
			if !a.permittedTrial(o, actor) || !o.Public || o.Status != "open" && o.Worker != actor {
				continue
			}
			visible = append(visible, viewForWorker(o, actor))
		}
		orders = visible
		for len(orders) > 8 {
			if e = l.write(frame{Op: "market-page", Market: &marketPacket{Orders: orders[:8]}}); e != nil {
				return e
			}
			orders = orders[8:]
		}
		reply.Orders = orders
	case "take", "release":
		o, e := a.updateOrder(actor, *p)
		if e != nil {
			return e
		}
		o = viewForWorker(o, actor)
		reply.Order = &o
	case "get":
		f, b, e := m.readBlob(actor, *p)
		if e != nil {
			return e
		}
		defer f.Close()
		if e = l.write(frame{Op: "market-data", Market: &marketPacket{Blob: b}}); e != nil {
			return e
		}
		l.c.SetWriteDeadline(time.Now().Add(30 * time.Minute))
		_, e = io.CopyN(l.c, f, b.Size)
		return e
	case "upload":
		if !a.claim("market-upload/" + p.ID) {
			return errors.New("订单正在接收文件")
		}
		defer a.release("market-upload/" + p.ID)
		m.mu.Lock()
		_, e := m.canUpload(actor, *p)
		m.mu.Unlock()
		if e != nil {
			return e
		}
		if e = l.write(frame{Op: "market-ready"}); e != nil {
			return e
		}
		l.c.SetReadDeadline(time.Now().Add(30 * time.Minute))
		tmp, b, e := stagedBlob(m.dir, p.Blob.Name, io.LimitReader(l.r, p.Blob.Size), marketFileLimit)
		if e != nil {
			return e
		}
		defer os.Remove(tmp)
		if *b != *p.Blob {
			return errors.New("传输校验失败")
		}
		if err := scanMarketFile(m.ctxOrBackground(), tmp); err != nil {
			return err
		}
		if m.mu.Lock(); m.closing {
			m.mu.Unlock()
			return errors.New("市场正在关闭")
		}
		current, ok := m.db.Orders[p.ID]
		m.mu.Unlock()
		if !ok || !a.permittedTrial(current, actor) {
			return errors.New("该订单授权已失效")
		}
		o, e := m.commitUpload(actor, *p, tmp)
		if e != nil {
			return e
		}
		o = viewForWorker(o, actor)
		reply.Order = &o
	default:
		return errors.New("不支持的公开市场请求")
	}
	return l.write(frame{Op: "market-ok", Market: &reply})
}
func (a *app) marketRPC(ctx context.Context, owner string, p marketPacket, src string, dest io.Writer) (marketOrder, error) {
	var o marketOrder
	n, e := a.marketContactByID(owner)
	if e != nil {
		return o, e
	}
	l, e := a.connectMarket(ctx, n)
	if e != nil {
		return o, e
	}
	defer l.c.Close()
	stop := context.AfterFunc(ctx, func() { l.c.Close() })
	defer stop()
	if e = l.write(frame{Op: "market", Market: &p}); e != nil {
		return o, e
	}
	if p.Op == "get" {
		f, e := l.expect("market-data")
		if e != nil {
			return o, e
		}
		if f.Market == nil || f.Market.Blob == nil || p.Blob == nil || *f.Market.Blob != *p.Blob || p.Blob.Size <= 0 || p.Blob.Size > marketFileLimit {
			return o, errors.New("输入文件版本已改变")
		}
		l.c.SetReadDeadline(time.Now().Add(30 * time.Minute))
		h := sha256.New()
		_, e = io.CopyN(io.MultiWriter(dest, h), l.r, p.Blob.Size)
		if e == nil && hex.EncodeToString(h.Sum(nil)) != p.Blob.Hash {
			e = errors.New("文件损坏")
		}
		return o, e
	}
	if p.Op == "upload" {
		if _, e = l.expect("market-ready"); e != nil {
			return o, e
		}
		f, e := os.Open(src)
		if e != nil {
			return o, e
		}
		defer f.Close()
		l.c.SetWriteDeadline(time.Now().Add(30 * time.Minute))
		if _, e = io.CopyN(l.c, f, p.Blob.Size); e != nil {
			return o, e
		}
	}
	f, e := l.expect("market-ok")
	if e != nil {
		return o, e
	}
	if f.Market == nil || f.Market.Order == nil || !validMarketOrder(*f.Market.Order, owner) || f.Market.Order.ID != p.ID || !eligibleTrial(*f.Market.Order) || len(f.Market.Order.Allowed) > 0 {
		return o, errors.New("订单回执无效")
	}
	o = *f.Market.Order
	o.DirectoryOwner = l.directoryOwner()
	a.market.observe(o)
	return o, nil
}

func (l *link) directoryOwner() string {
	if c, ok := l.c.(*tls.Conn); ok {
		certs := c.ConnectionState().PeerCertificates
		if len(certs) == 1 {
			if key, ok := certs[0].PublicKey.(ed25519.PublicKey); ok {
				return fingerprint(key)
			}
		}
	}
	return ""
}
