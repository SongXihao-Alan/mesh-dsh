package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/ipfs/go-cid"
	libp2p "github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	lp "github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	ma "github.com/multiformats/go-multiaddr"
	mh "github.com/multiformats/go-multihash"
)

const plazaProtocol protocol.ID = "/mesh-dsh/video-trial/1.0.0"
const plazaTopic = "mesh-dsh/video-trial/publishers/v1"

type plazaNetwork struct {
	portMap bool
	ctx     context.Context
	cancel  context.CancelFunc
	host    host.Host
	routes  map[string]lp.ID
	found   chan lp.AddrInfo
	slots   chan struct{}
	state   string
}

func (p *plazaNetwork) HandlePeerFound(info lp.AddrInfo) {
	select {
	case p.found <- info:
	default:
	}
}

func publicMember(id string) peer { return peer{ID: id, Name: "创作者 " + id[:6]} }

// Caller holds the market lock. Public routes exist only in the active session.
func (m *marketStore) membersLocked() map[string]peer {
	out := make(map[string]peer, len(m.db.Nodes))
	for id, p := range m.db.Nodes {
		out[id] = p
	}
	if n := m.public; n != nil && n.ctx.Err() == nil {
		for id := range n.routes {
			if _, ok := out[id]; !ok {
				out[id] = publicMember(id)
			}
		}
	}
	return out
}

func (a *app) startPlaza() {
	a.mu.Lock()
	portMap := a.cfg.Router
	a.mu.Unlock()
	m := &a.market
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.public != nil && m.public.portMap != portMap {
		m.public.cancel()
	}
	if !m.db.PublicDiscovery || !m.db.Enabled || m.closing || m.ctx == nil || m.public != nil || time.Now().Before(m.retryDiscovery) {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	p := &plazaNetwork{portMap: portMap, ctx: ctx, cancel: cancel, routes: make(map[string]lp.ID), found: make(chan lp.AddrInfo, 64), slots: make(chan struct{}, 12), state: "searching"}
	m.public = p
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := a.runPlaza(p)
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.public == p {
			for id := range p.routes {
				if _, ok := m.db.Nodes[id]; !ok {
					delete(m.cache, id)
					delete(m.seen, id)
				}
			}
			m.public = nil
			if err != nil {
				m.retryDiscovery = time.Now().Add(20 * time.Second)
			}
		}
	}()
}

type plazaAddr string

func (a plazaAddr) Network() string { return "libp2p" }
func (a plazaAddr) String() string  { return string(a) }

type plazaStream struct{ network.Stream }

func (c plazaStream) LocalAddr() net.Addr  { return plazaAddr(c.Conn().LocalMultiaddr().String()) }
func (c plazaStream) RemoteAddr() net.Addr { return plazaAddr(c.Conn().RemoteMultiaddr().String()) }

// Bind the existing market certificate to the authenticated libp2p stream.
// An untrusted introduction supplies an address, never an order owner identity.
func (a *app) plazaLink(ctx context.Context, stream network.Stream, server bool, pin string) (*link, string, error) {
	key, err := stream.Conn().RemotePublicKey().Raw()
	if err != nil {
		stream.Reset()
		return nil, "", err
	}
	cfg := a.tlsConfig(server, pin)
	check := cfg.VerifyConnection
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) != 1 {
			return errors.New("市场证书无效")
		}
		cert := s.PeerCertificates[0]
		pub, ok := cert.PublicKey.(ed25519.PublicKey)
		if !ok || !bytes.Equal(pub, key) {
			return errors.New("市场身份与发现节点不匹配")
		}
		if !server && pin == "" {
			// This first connection is already authenticated to its libp2p peer ID.
			return a.tlsConfig(false, fingerprint(cert.Raw)).VerifyConnection(s)
		}
		return check(s)
	}
	raw := plazaStream{stream}
	var c *tls.Conn
	if server {
		c = tls.Server(raw, cfg)
	} else {
		c = tls.Client(raw, cfg)
	}
	hs, stop := context.WithTimeout(ctx, 7*time.Second)
	defer stop()
	if err = c.HandshakeContext(hs); err != nil {
		stream.Reset()
		return nil, "", err
	}
	l := newLink(c)
	l.public = true
	return l, fingerprint(c.ConnectionState().PeerCertificates[0].Raw), nil
}

func (a *app) publicStream(ctx context.Context, h host.Host, id lp.ID, pin string) (*link, string, error) {
	st, err := h.NewStream(ctx, id, plazaProtocol)
	if err != nil {
		return nil, "", err
	}
	return a.plazaLink(ctx, st, false, pin)
}
func (a *app) handlePublic(p *plazaNetwork, st network.Stream) {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		st.Reset()
		return
	}
	l, id, err := a.plazaLink(p.ctx, st, true, "")
	if err != nil {
		return
	}
	defer l.c.Close()
	msg, err := l.expect("market")
	if err == nil {
		err = a.serveMarket(l, id, msg.Market)
	}
	if err != nil {
		_ = l.write(frame{Op: "error", Error: err.Error()})
	}
}
func (a *app) discoverMember(p *plazaNetwork, h host.Host, info lp.AddrInfo) {
	if info.ID == h.ID() {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, 8*time.Second)
	defer cancel()
	if err := h.Connect(ctx, info); err != nil {
		return
	}
	l, id, err := a.publicStream(ctx, h, info.ID, "")
	if err != nil {
		return
	}
	defer l.c.Close()
	m := &a.market
	m.mu.Lock()
	if _, known := m.db.Nodes[id]; known || p.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	if err = a.readMarket(ctx, publicMember(id), l); err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ctx.Err() != nil {
		return
	}
	if p.routes[id] == "" && len(p.routes) >= marketPeerLimit {
		// Replace inactive visitors before publishers. Retain current suppliers' orders.
		var evict string
		var oldest time.Time
		for candidate := range p.routes {
			protected := false
			for _, o := range m.cache[candidate] {
				if o.Worker == a.id && o.Status == "running" {
					protected = true
					break
				}
			}
			if protected {
				continue
			}
			fresh := m.seen[candidate]
			if len(m.cache[candidate]) > 0 && time.Since(fresh) < 3*time.Minute {
				continue
			}
			if evict == "" || fresh.Before(oldest) {
				evict, oldest = candidate, fresh
			}
		}
		if evict == "" {
			delete(m.cache, id)
			delete(m.seen, id)
			return
		}
		delete(p.routes, evict)
		delete(m.cache, evict)
		delete(m.seen, evict)
	}
	p.routes[id] = info.ID
}

func (a *app) runPlaza(p *plazaNetwork) error {
	key, err := crypto.UnmarshalEd25519PrivateKey(a.cert.PrivateKey.(ed25519.PrivateKey))
	if err != nil {
		return err
	}
	hostOptions := []libp2p.Option{libp2p.Identity(key), libp2p.DisableRelay(), libp2p.UserAgent("Mesh-DSH/0.6"), libp2p.ListenAddrStrings("/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1", "/ip6/::/udp/0/quic-v1")}
	if p.portMap {
		hostOptions = append(hostOptions, libp2p.NATPortMap())
	}
	h, err := libp2p.New(hostOptions...)
	if err != nil {
		return err
	}
	defer h.Close()
	m := &a.market
	m.mu.Lock()
	p.host = h
	m.mu.Unlock()
	h.SetStreamHandler(plazaProtocol, func(s network.Stream) { a.handlePublic(p, s) })
	// A private DHT can exercise the same catalogue protocol without publishing test jobs.
	seeds := dht.GetDefaultBootstrapPeerAddrInfos()
	opts := []dht.Option{dht.Mode(dht.ModeClient)}
	override, custom := os.LookupEnv("MESH_MARKET_BOOTSTRAP")
	if custom {
		seeds = nil
		if override != "" && override != "local" {
			info, e := lp.AddrInfoFromString(override)
			if e != nil {
				return e
			}
			seeds = []lp.AddrInfo{*info}
		}
		opts = []dht.Option{dht.Mode(dht.ModeServer), dht.ProtocolPrefix("/mesh-dsh/test"), dht.AddressFilter(func(a []ma.Multiaddr) []ma.Multiaddr { return a })}
	}
	opts = append(opts, dht.BootstrapPeers(seeds...))
	k, err := dht.New(h, opts...)
	if err != nil {
		return err
	}
	defer k.Close()
	if os.Getenv("MESH_MARKET_NO_MDNS") != "1" {
		lan := mdns.NewMdnsService(h, "_mesh-dsh-video._udp", p)
		if lan.Start() == nil {
			defer lan.Close()
		}
	}
	if err = k.Bootstrap(p.ctx); err != nil {
		return err
	}
	// DHT work must not hold up local discovery or an order in progress.
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); a.searchPlaza(p, h, k, seeds) }()
	defer func() { p.cancel(); <-workerDone }()
	recent := map[lp.ID]time.Time{}
	var discovery sync.WaitGroup
	slots := make(chan struct{}, 4)
	defer discovery.Wait()
	for {
		select {
		case <-p.ctx.Done():
			return nil
		case info := <-p.found:
			now := time.Now()
			for id, t := range recent {
				if now.Sub(t) > time.Minute {
					delete(recent, id)
				}
			}
			if _, ok := recent[info.ID]; ok || len(recent) >= 96 {
				continue
			}
			select {
			case slots <- struct{}{}:
			case <-p.ctx.Done():
				return nil
			}
			recent[info.ID] = now
			discovery.Add(1)
			go func() { defer discovery.Done(); defer func() { <-slots }(); a.discoverMember(p, h, info) }()
		}
	}
}

func (a *app) searchPlaza(p *plazaNetwork, h host.Host, k *dht.IpfsDHT, seeds []lp.AddrInfo) {
	hash, _ := mh.Sum([]byte(plazaTopic), mh.SHA2_256, -1)
	topic := cid.NewCidV1(cid.Raw, hash)
	var nextProvide, nextConnect time.Time
	for p.ctx.Err() == nil {
		if k.RoutingTable().Size() == 0 && !time.Now().Before(nextConnect) {
			nextConnect = time.Now().Add(time.Minute)
			connected := make(chan struct{}, len(seeds))
			for _, s := range seeds {
				go func(info lp.AddrInfo) {
					c, stop := context.WithTimeout(p.ctx, 8*time.Second)
					defer stop()
					_ = h.Connect(c, info)
					connected <- struct{}{}
				}(s)
			}
			for range seeds {
				<-connected
			}
		}
		ready := k.RoutingTable().Size() > 0
		m := &a.market
		m.mu.Lock()
		p.state = "limited"
		if ready {
			p.state = "online"
		}
		var publish bool
		for _, o := range m.db.Orders {
			if eligibleTrial(o) && !o.Confidential && (o.Status == "open" || o.Status == "running") {
				publish = true
				break
			}
		}
		m.mu.Unlock()
		if ready {
			if publish && !time.Now().Before(nextProvide) {
				ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
				if k.Provide(ctx, topic, true) == nil {
					nextProvide = time.Now().Add(6 * time.Hour)
				}
				cancel()
			}
			ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
			for i := range k.FindProvidersAsync(ctx, topic, marketPeerLimit) {
				if i.ID != h.ID() {
					p.HandlePeerFound(i)
				}
			}
			cancel()
		}
		delay := 8 * time.Second
		if ready {
			delay = 30 * time.Second
		}
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
