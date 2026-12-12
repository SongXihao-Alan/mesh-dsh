package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Unit tests use isolated ephemeral profiles and do not write to a user's Keychain.
func init() {
	loadMarketKey = func(_ string, _ string, seed []byte) ([]byte, error) { return seed, nil }
}
func TestPrivateTrialAcrossWorkers(t *testing.T) {
	dir := t.TempDir()
	a, e := openApp(dir, "owner")
	if e != nil {
		t.Fatal(e)
	}
	first, second, other := randomID(32), randomID(32), randomID(32)
	a.cfg.Peers[first] = peer{ID: first, Name: "一"}
	a.cfg.Peers[second] = peer{ID: second, Name: "二"}
	p := marketInput{ID: randomID(16), Kind: "video", Title: "私密标题", Brief: "private-prompt-lake", Confidential: true, Allowed: []string{first, second}}
	if _, e = a.publishVideo(marketInput{Kind: "video", Title: "保密", Brief: "secret", Confidential: true}); e == nil {
		t.Fatal("empty allowlist")
	}
	o, e := a.publishVideo(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.publishVideo(p); e != nil {
		t.Fatal(e)
	}
	list := func(actor string) []marketOrder {
		s, c := net.Pipe()
		defer c.Close()
		go func() {
			defer s.Close()
			l := newLink(s)
			l.public = true
			_ = a.serveMarket(l, actor, &marketPacket{Op: "list"})
		}()
		f, e := newLink(c).expect("market-ok")
		if e != nil {
			t.Fatal(e)
		}
		return f.Market.Orders
	}
	if len(list(other)) != 0 {
		t.Fatal("private title visible")
	}
	allowed := list(first)
	if len(allowed) != 1 || allowed[0].Brief == p.Brief || len(allowed[0].Allowed) > 0 {
		t.Fatal("private fields visible before claim")
	}
	if _, e = a.updateOrder(other, marketPacket{ID: o.ID, Op: "take", Revision: 1, Hours: 1}); e == nil {
		t.Fatal("unlisted device claimed")
	}
	o, e = a.updateOrder(first, marketPacket{ID: o.ID, Op: "take", Revision: 1, Hours: 1})
	if e != nil {
		t.Fatal(e)
	}
	if len(list(second)) != 0 || list(first)[0].Brief != p.Brief {
		t.Fatal("incorrect runtime access")
	}
	tmp, b, e := stagedBlob(a.market.dir, "progress.safetensors", checkpointFixture(t, p.Brief), marketFileLimit)
	if e != nil {
		t.Fatal(e)
	}
	defer os.Remove(tmp)
	open, e := a.market.commitUpload(first, marketPacket{ID: o.ID, Slot: "checkpoint", Attempt: o.Attempt, Blob: b}, tmp)
	if e != nil {
		t.Fatal(e)
	}
	if open.Status != "open" || len(list(other)) != 0 || list(first)[0].Checkpoint != nil {
		t.Fatal("handoff disclosed private progress")
	}
	next, e := a.updateOrder(second, marketPacket{ID: o.ID, Op: "take", Revision: open.Revision, Hours: 1})
	if e != nil {
		t.Fatal(e)
	}
	pck := marketPacket{ID: o.ID, Slot: "checkpoint", Attempt: next.Attempt}
	if _, _, e = a.market.readBlob(first, pck); e == nil {
		t.Fatal("stale worker downloaded the new lease")
	}
	f, _, e := a.market.readBlob(second, pck)
	if e != nil {
		t.Fatal(e)
	}
	plain, e := io.ReadAll(f)
	f.Close()
	if e != nil || !bytes.Contains(plain, []byte(p.Brief)) {
		t.Fatal("could not restore authentic checkpoint", e)
	}
	for _, file := range []string{a.market.path(o.ID, b.Hash), filepath.Join(a.market.dir, "ledger.sealed")} {
		raw, e := os.ReadFile(file)
		if e != nil || bytes.Contains(raw, []byte(p.Brief)) || !bytes.HasPrefix(raw, []byte(vaultMagic)) {
			t.Fatal("private data was not encrypted", file)
		}
	}
	delete(a.cfg.Peers, second)
	if len(list(second)) != 0 || a.permittedTrial(next, second) {
		t.Fatal("removed trusted peer retained access")
	}
	path := a.market.path(o.ID, b.Hash)
	raw, _ := os.ReadFile(path)
	raw[len(raw)-1] ^= 1
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	r, _, e := a.market.readBlob(a.id, pck)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, e := io.ReadAll(r); e == nil {
		t.Fatal("tampering accepted")
	}
}
func TestLegacyMarketStorageMigration(t *testing.T) {
	dir := t.TempDir()
	a, e := openApp(dir, "owner")
	if e != nil {
		t.Fatal(e)
	}
	m := &a.market
	if e = m.enable(false); e != nil {
		t.Fatal(e)
	}
	tmp, b, e := stagedBlob(m.dir, "historical.zip", bytes.NewBufferString("legacy bytes"), marketFileLimit)
	if e != nil {
		t.Fatal(e)
	}
	defer os.Remove(tmp)
	o, e := a.publish("project", "历史记录", "legacy secret", 0, b, tmp)
	if e != nil {
		t.Fatal(e)
	}
	old := filepath.Join(m.dir, o.ID, b.Hash)
	if e = os.WriteFile(old, []byte("legacy bytes"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = putJSON(filepath.Join(m.dir, "ledger.json"), m.db); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{m.path(o.ID, b.Hash), filepath.Join(m.dir, "ledger.sealed")} {
		if e = os.Remove(p); e != nil {
			t.Fatal(e)
		}
	}
	fresh, e := openApp(dir, "owner")
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{old, filepath.Join(m.dir, "ledger.json")} {
		if _, e = os.Stat(p); !os.IsNotExist(e) {
			t.Fatal("plaintext after upgrade", p)
		}
	}
	f, _, e := fresh.market.readBlob(a.id, marketPacket{ID: o.ID, Slot: "input"})
	if e != nil {
		t.Fatal(e)
	}
	read, e := io.ReadAll(f)
	f.Close()
	if e != nil || string(read) != "legacy bytes" {
		t.Fatal("upgrade changed file")
	}
}
func TestRetryEncryptedAndBoundToWorkerAttempt(t *testing.T) {
	a, e := openApp(t.TempDir(), "worker")
	if e != nil {
		t.Fatal(e)
	}
	o := marketOrder{Owner: randomID(32), ID: randomID(16), Attempt: 1}
	m := &a.market
	src, b, e := stagedBlob(m.dir, "video.mp4", bytes.NewBufferString("private frame bytes"), marketFileLimit)
	if e != nil {
		t.Fatal(e)
	}
	defer os.Remove(src)
	if e = m.keepRetry(o, "result", src, b); e != nil {
		t.Fatal(e)
	}
	file, _ := m.retryPath(o, "result")
	raw, _ := os.ReadFile(file)
	if bytes.Contains(raw, []byte("private frame")) {
		t.Fatal("plaintext retry")
	}
	dst := filepath.Join(t.TempDir(), "result")
	if e = m.restoreRetry(o, "result", dst); e != nil {
		t.Fatal(e)
	}
	result, _ := os.ReadFile(dst)
	if string(result) != "private frame bytes" {
		t.Fatal("could not restore retry")
	}
	o.Attempt++
	if e = m.restoreRetry(o, "result", dst+".missing"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(dst + ".missing"); !os.IsNotExist(e) {
		t.Fatal("retry from another lease restored")
	}
}

func TestVideoWorkerSandbox(t *testing.T) {
	python := os.Getenv("MARKET_WAN_PYTHON")
	if python == "" {
		t.Skip("requires a prepared Apple Silicon Wan environment")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "job")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(root, "private.txt")
	if e := os.WriteFile(outside, []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	s := marketSettings{Python: python, Source: os.Getenv("MARKET_WAN_SOURCE"), Weights: os.Getenv("MARKET_WAN_WEIGHTS")}
	script := `
import os, subprocess, sys, socket
from pathlib import Path
import mlx.core as mx

assert int(mx.array([2, 3]).sum()) == 5
assert "MESH_TRIAL_VAULT_SECRET" not in os.environ
for mode in ["r", "a"]:
    try:
        with open(sys.argv[1],mode): pass
    except PermissionError: pass
    else: raise AssertionError("outside file access")
try: socket.socket().bind(("127.0.0.1",0))
except PermissionError: pass
else: raise AssertionError("network access")
try: subprocess.run(["/bin/echo","hello"],check=True)
except PermissionError: pass
else: raise AssertionError("outside program allowed")
Path("result").write_bytes(b"ok")
import numpy as np
np.save("frames.npy", np.zeros((33, 480, 832, 3), dtype=np.uint8), allow_pickle=False)


`
	entry := filepath.Join(dir, "test.py")
	if e := os.WriteFile(entry, []byte(script), 0600); e != nil {
		t.Fatal(e)
	}
	cmd, e := videoCommand(context.Background(), s, dir, entry, outside)
	if e != nil {
		t.Fatal(e)
	}
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("isolated worker: %v: %s", e, out)
	}
	source, e := os.ReadFile("../../tools/verify_wan_resume.py")
	if e != nil {
		t.Fatal(e)
	}
	worker := filepath.Join(dir, "worker.py")
	if e = os.WriteFile(worker, source, 0600); e != nil {
		t.Fatal(e)
	}
	mp4 := filepath.Join(dir, "result.mp4")
	cmd, e = videoCommand(context.Background(), s, dir, worker, "--weights", s.Weights, "--source", s.Source, "encode", "--frames", filepath.Join(dir, "frames.npy"), "--output", mp4)
	if e != nil {
		t.Fatal(e)
	}
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("isolated encoder: %v: %s", e, out)
	}
	if e = checkTrialMP4(mp4); e != nil {
		t.Fatal(e)
	}
}

func TestOSMarketCredential(t *testing.T) {
	if os.Getenv("MESH_CHECK_OS_CREDENTIAL") != "1" {
		t.Skip("uses a disposable isolated OS credential")
	}
	t.Setenv("MESH_TRIAL_VAULT_SECRET", "")
	os.Unsetenv("MESH_TRIAL_VAULT_SECRET")
	id, dir := randomID(32), t.TempDir()
	t.Cleanup(func() {
		if _, e := vault(dir, "trial-"+id, "delete", ""); e != nil {
			t.Error("temporary OS credential cleanup failed")
		}
	})
	a, e := systemMarketKey(dir, id, []byte("test device"))
	if e != nil {
		t.Fatal(e)
	}
	b, e := systemMarketKey(dir, id, []byte("test device"))
	if e != nil || !bytes.Equal(a, b) {
		t.Fatal("credential did not survive restart", e)
	}
}
func TestWebTrialLinks(t *testing.T) {
	id, identity := randomID(16), randomID(32)
	if _, e := trialLaunchPath("meshdsh://video/order?publisher=" + identity + "&id=" + id); e != nil {
		t.Fatal(e)
	}
	if path, e := trialLaunchPath("meshdsh://video/publish"); e != nil || path != "/market?compose=1" {
		t.Fatal(path, e)
	}
	for _, raw := range []string{"https://example.org", "meshdsh://video/accept", "meshdsh://video/publish?prompt=private", "meshdsh://video/order?id=" + id, "meshdsh://video/order?id=" + id + "&publisher=" + identity + "&run=1"} {
		if _, e := trialLaunchPath(raw); e == nil {
			t.Fatal("unsupported URL accepted")
		}
	}
}

func TestTrialDirectoryPublishesOnlyPublicMetadata(t *testing.T) {
	messages := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/catalog" {
			t.Error("wrong catalogue route")
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		messages <- b
	}))
	defer server.Close()
	t.Setenv("MESH_TRIAL_DIRECTORY", server.URL)
	a, e := openApp(t.TempDir(), "owner")
	if e != nil {
		t.Fatal(e)
	}
	insider := randomID(32)
	a.cfg.Peers[insider] = peer{ID: insider, Name: "trusted"}
	if _, e = a.publishVideo(marketInput{Kind: "video", Title: "public card", Brief: "private prompt"}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.publishVideo(marketInput{Kind: "video", Title: "secret card", Brief: "secret prompt", Confidential: true, Allowed: []string{insider}}); e != nil {
		t.Fatal(e)
	}
	a.syncTrialDirectory()
	a.market.wg.Wait()
	var packet struct{ Key, Message, Signature []byte }
	if e = json.Unmarshal(<-messages, &packet); e != nil {
		t.Fatal(e)
	}
	if !ed25519.Verify(packet.Key, append([]byte("Mesh video directory v1\n"), packet.Message...), packet.Signature) {
		t.Fatal("unsigned directory")
	}
	if !bytes.Contains(packet.Message, []byte("public card")) {
		t.Fatal("public card missing")
	}
	for _, word := range []string{"secret", "private", insider, "Brief", "Allowed"} {
		if bytes.Contains(packet.Message, []byte(word)) {
			t.Fatal("private field in public directory")
		}
	}
	if err := a.market.offline(); err != nil {
		t.Fatal(err)
	}
	a.syncTrialDirectory()
	a.market.wg.Wait()
	if e = json.Unmarshal(<-messages, &packet); e != nil {
		t.Fatal(e)
	}
	var empty struct {
		Orders []directoryCard `json:"orders"`
	}
	if e = json.Unmarshal(packet.Message, &empty); e != nil || len(empty.Orders) != 0 {
		t.Fatal("offline status did not withdraw website cards", e)
	}
	if a.market.db.DirectoryUsed {
		t.Fatal("offline device still has a directory heartbeat")
	}
	if err := a.market.enable(true); err != nil {
		t.Fatal(err)
	}
	if !a.market.db.DirectoryUsed {
		t.Fatal("returning online did not restore existing public cards")
	}
}

func TestPublicDirectoryReceipt(t *testing.T) {
	if os.Getenv("MESH_CHECK_LIVE_DIRECTORY") != "1" {
		t.Skip("explicit check of deployed public endpoint, sends zero titles")
	}
	a, e := openApp(t.TempDir(), "probe")
	if e != nil {
		t.Fatal(e)
	}
	a.market.db.DirectoryUsed = true
	t.Setenv("MESH_TRIAL_DIRECTORY", trialSite)
	a.syncTrialDirectory()
	a.market.wg.Wait()
	if a.market.websiteStatus != "网页目录已同步" || a.market.db.DirectoryUsed {
		t.Fatal(a.market.websiteStatus)
	}
}
