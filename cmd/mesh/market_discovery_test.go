package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	ma "github.com/multiformats/go-multiaddr"
)

// Two new profiles know only a generic DHT bootstrapper. It has no market
// protocol, private pairing, participant addresses, orders or balances.
func localTrialSeed(t *testing.T, ctx context.Context) string {
	t.Helper()
	seed, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.DisableRelay())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seed.Close() })
	k, err := dht.New(seed, dht.ProtocolPrefix("/mesh-dsh/test"), dht.Mode(dht.ModeServer), dht.BootstrapPeers(), dht.AddressFilter(func(a []ma.Multiaddr) []ma.Multiaddr { return a }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	if err = k.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	return seed.Addrs()[0].String() + "/p2p/" + seed.ID().String()
}

// Black-box tests can launch a generic discovery service without exchanging
// a participant identity or publishing test titles to the real Internet.
func TestAcceptanceDiscoveryHost(t *testing.T) {
	path := os.Getenv("MESH_ACCEPTANCE_SEED")
	if path == "" {
		t.Skip("only used by the multi-process acceptance test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := localTrialSeed(t, ctx)
	if e := os.WriteFile(path, []byte(addr), 0600); e != nil {
		t.Fatal(e)
	}
	for end := time.Now().Add(25 * time.Minute); time.Now().Before(end); {
		if _, e := os.Stat(path); os.IsNotExist(e) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("acceptance test did not stop its discovery node")
}
func TestPublicSquareColdStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("MESH_MARKET_BOOTSTRAP", localTrialSeed(t, ctx))
	t.Setenv("MESH_MARKET_NO_MDNS", "1")
	root := t.TempDir()
	newNode := func(name string) *app {
		a, e := openApp(filepath.Join(root, name), name)
		if e != nil {
			t.Fatal(e)
		}
		a.local = peer{ID: a.id, Name: name, Addresses: []string{"127.0.0.1:1"}}
		c, stop := context.WithCancel(ctx)
		a.market.ctx = c
		t.Cleanup(func() { stop(); a.market.shutdown() })
		if _, e = a.marketAction("enter", marketInput{}); e != nil {
			t.Fatal(e)
		}
		return a
	}
	a := newNode("发布方")
	o, err := a.publishVideo(marketInput{Kind: "video", Title: "冷启动测试", Brief: "私密提示测试"})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := a.publish("code", "原圈子订单", "旧需求", 2500, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	a.market.mu.Lock()
	legacy.Public = false
	err = a.market.putLocked(legacy)
	a.market.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	b := newNode("陌生接单方")
	deadline := time.Now().Add(105 * time.Second)
	var job marketOrder
	for time.Now().Before(deadline) && job.ID == "" {
		b.market.mu.Lock()
		for _, v := range b.market.cache[a.id] {
			if v.ID == legacy.ID {
				b.market.mu.Unlock()
				t.Fatal("old order leaked into public feed")
			}
			if v.ID == o.ID {
				job = v
			}
		}
		b.market.mu.Unlock()
		if job.ID == "" {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if job.ID == "" {
		t.Fatal("strangers did not discover the order through DHT")
	}
	if _, err = b.marketRPC(ctx, a.id, marketPacket{Op: "take", ID: legacy.ID, Revision: legacy.Revision, Hours: 1}, "", nil); err == nil {
		t.Fatal("unpublished order accepted through public transport")
	}
	if job.Brief == o.Brief || job.Allowed != nil {
		t.Fatal("public catalog leaked private fields")
	}
	taken, err := b.marketAction("take", marketInput{Owner: o.Owner, ID: o.ID, Kind: o.Kind, Hours: 2, Revision: job.Revision})
	if err != nil || taken.(marketOrder).Worker != b.id || taken.(marketOrder).Brief != o.Brief {
		t.Fatal(taken, err)
	}
	if len(a.cfg.Peers)+len(b.cfg.Peers)+len(a.market.db.Nodes)+len(b.market.db.Nodes) != 0 {
		t.Fatal("test relied on private pairing or a contact code")
	}
	if err = b.market.offline(); err != nil {
		t.Fatal(err)
	}
	if _, err = b.marketAction("enter", marketInput{}); err != nil || b.market.enabled() {
		t.Fatal("page refresh ignored intentional offline", err)
	}
}

func TestUpgradeKeepsUnpublishedOrdersInOriginalAudience(t *testing.T) {
	dir := t.TempDir()
	a, err := openApp(dir, "owner")
	if err != nil {
		t.Fatal(err)
	}
	old := peer{ID: randomID(32), Name: "旧参与者", Addresses: []string{"127.0.0.1:1"}}
	newcomer := peer{ID: randomID(32), Name: "新参与者", Addresses: []string{"127.0.0.1:2"}}
	m := &a.market
	m.db.Enabled = true
	m.db.Nodes[old.ID] = old
	o, err := a.publish("code", "历史需求", "旧版可见范围", 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	o.Public = false
	m.db.Orders[o.ID] = o
	m.db.LegacyReaders = nil
	if err = m.save(); err != nil {
		t.Fatal(err)
	}
	a, err = openApp(dir, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if a.market.db.PublicDiscovery {
		t.Fatal("opening a legacy private workspace started public discovery")
	}
	if err = a.market.remember(newcomer); err != nil {
		t.Fatal(err)
	}
	a, err = openApp(dir, "owner")
	if err != nil {
		t.Fatal(err)
	}
	count := func(actor peer, overPublic bool) int {
		s, c := net.Pipe()
		defer c.Close()
		go func() {
			defer s.Close()
			l := newLink(s)
			l.public = overPublic
			_ = a.serveMarket(l, actor.ID, &marketPacket{Op: "list", Node: &actor})
		}()
		f, e := newLink(c).expect("market-ok")
		if e != nil {
			t.Fatal(e)
		}
		return len(f.Market.Orders)
	}
	if count(old, false) != 0 || count(newcomer, false) != 0 || count(old, true) != 0 {
		t.Fatal("incorrect visibility of historical order")
	}
	if _, err = a.updateOrder(a.id, marketPacket{Op: "promote", ID: o.ID, Revision: o.Revision}); err != nil {
		t.Fatal(err)
	}
	if count(newcomer, true) != 0 {
		t.Fatal("legacy order exposed through the new trial protocol")
	}
}
