package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func checkpointFixture(t *testing.T, prompt string) io.Reader {
	t.Helper()
	metadata := map[string]any{"format": "mesh-wan-unipc-test-v1", "model": "Wan-AI/Wan2.1-T2V-1.3B", "steps_done": 1, "lower_order_nums": 1, "this_order": 1, "job": map[string]any{"prompt": prompt, "width": 832, "height": 480, "frames": 33, "seed": 73, "steps": 16, "shift": 5, "guidance": 5}}
	metadata["runtime"] = map[string]string{"upstream": "796f5b53cab69a3d48a44233ce21aae889e94a08", "mlx": "0.32.4", "format": "bf16-dit-unipc-v1"}
	state, _ := json.Marshal(metadata)
	h := map[string]any{"__metadata__": map[string]string{"state": string(state)}}
	offset := 0
	add := func(k, d string, shape []int, n int) {
		h[k] = map[string]any{"dtype": d, "shape": shape, "data_offsets": []int{offset, offset + n}}
		offset += n
	}
	for _, k := range []string{"positive", "negative"} {
		add(k, "BF16", []int{1, 4096}, 8192)
	}
	for _, k := range []string{"latent", "last_sample", "history_1"} {
		add(k, "F32", []int{9, 60, 104, 16}, 9*60*104*16*4)
	}
	add("time_1", "I32", []int{}, 4)
	header, _ := json.Marshal(h)
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, uint64(len(header)))
	b.Write(header)
	b.Write(make([]byte, offset))
	return &b
}
func TestMarketLeaseAndDurableHandoff(t *testing.T) {
	dir := t.TempDir()
	publisher, e := openApp(dir, "publisher")
	if e != nil {
		t.Fatal(e)
	}
	m := &publisher.market
	if e = m.enable(true); e != nil {
		t.Fatal(e)
	}
	o, e := publisher.publish("video", "帆船", "湖上帆船", 1800, nil, "")
	if e != nil {
		t.Fatal(e)
	}
	first, second := randomID(32), randomID(32)
	take := func(w string, rev int) marketOrder {
		t.Helper()
		v, e := publisher.updateOrder(w, marketPacket{Op: "take", ID: o.ID, Revision: rev, Hours: 1})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	job := take(first, o.Revision)
	badPath := filepath.Join(dir, "incomplete.safetensors")
	if err := os.WriteFile(badPath, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if checkVideoCheckpoint(badPath, o.Brief) == nil {
		t.Fatal("incomplete checkpoint accepted")
	}
	if _, e = publisher.updateOrder(second, marketPacket{Op: "take", ID: o.ID, Revision: o.Revision, Hours: 1}); e == nil {
		t.Fatal("duplicate claim")
	}
	tmp, b, e := stagedBlob(m.dir, "progress.safetensors", checkpointFixture(t, o.Brief), marketFileLimit)
	if e != nil {
		t.Fatal(e)
	}
	msg := marketPacket{ID: o.ID, Attempt: job.Attempt, Slot: "checkpoint", Blob: b}
	if _, e = m.commitUpload(second, msg, tmp); e == nil {
		t.Fatal("non-worker uploaded data")
	}
	if checkVideoCheckpoint(tmp, "另一个订单") == nil {
		t.Fatal("checkpoint accepted under a different prompt")
	}
	open, e := m.commitUpload(first, msg, tmp)
	if e != nil || open.Status != "open" {
		t.Fatal(open, e)
	}
	again, e := m.commitUpload(first, msg, tmp)
	if e != nil || again.Revision != open.Revision {
		t.Fatal("receipt retry changed ledger", e)
	}
	publisher, e = openApp(dir, "publisher")
	if e != nil {
		t.Fatal(e)
	}
	m = &publisher.market
	job = take(second, open.Revision)
	if job.Attempt != 2 || job.Checkpoint.Hash != b.Hash {
		t.Fatal("checkpoint not recovered after restart")
	}
	msg.Attempt = job.Attempt
	if _, _, e = m.readBlob(first, msg); e == nil {
		t.Fatal("old worker read private input")
	}
	f, _, e := m.readBlob(second, msg)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	m.mu.Lock()
	job.Until = time.Now().Add(-time.Second).Unix()
	e = m.putLocked(job)
	m.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = publisher.updateOrder(second, marketPacket{Op: "release", ID: o.ID, Attempt: job.Attempt}); e == nil {
		t.Fatal("expired lease accepted")
	}
	v, e := m.catalog()
	if e != nil || len(v) != 1 || v[0].Status != "open" || v[0].Checkpoint.Hash != b.Hash {
		t.Fatal("lease expiry lost checkpoint", v, e)
	}
	if len(publisher.cfg.Peers) != 0 || len(publisher.cfg.JobPeers) != 0 {
		t.Fatal("market altered private permissions")
	}
}

func TestMarketWorkerControlsLocalAllowance(t *testing.T) {
	a, err := openApp(t.TempDir(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.setOffer(1, []string{"code"}, true); err == nil {
		t.Fatal("trial offered executable work")
	}
	a.market.db.OfferUntil = time.Now().Add(time.Hour).Unix()
	a.market.db.OfferKinds = []string{"video"}
	a.market.db.IdleOnly = true
	a.market.db.Enabled = true
	m := &a.market
	o := marketOrder{ID: randomID(16), Owner: randomID(32), Worker: a.id, Attempt: 1, Kind: "project", Status: "running", Until: m.db.OfferUntil}
	if a.startMarket(o, m.db.OfferUntil) == nil {
		t.Fatal("publisher assigned an unclaimed order")
	}
	m.db.Claims = map[string]workerLease{o.Owner + "/" + o.ID: {o.Kind, 1, m.db.OfferUntil}}
	if a.startMarket(o, m.db.OfferUntil) == nil {
		t.Fatal("unselected project accepted on a code-only offer")
	}
	m.db.Claims[o.Owner+"/"+o.ID] = workerLease{o.Kind, 1, time.Now().Unix() - 1}
	if a.startMarket(o, 0) == nil {
		t.Fatal("publisher extended the worker's local deadline")
	}
	if !m.db.IdleOnly || !m.db.Enabled {
		t.Fatal("idle preference missing")
	}
}

func TestMarketFilesAndScopedSettings(t *testing.T) {
	if localModelURL("http://localhost.example/v1") || !localModelURL("http://127.0.0.1:11434/v1") {
		t.Fatal("model endpoint scope")
	}
	dst := filepath.Join(t.TempDir(), "code.zip")
	if e := writeCodeArchive(dst, `{"files":[{"path":"pkg/main.py","content":"print(42)"}]}`); e != nil {
		t.Fatal(e)
	}
	if e := writeCodeArchive(dst, `{"files":[{"path":"../escape.py","content":"pass"}]}`); e == nil {
		t.Fatal("archive traversal accepted")
	}
	z, e := zip.OpenReader(dst)
	if e != nil {
		t.Fatal(e)
	}
	if len(z.File) != 1 || z.File[0].Name != "pkg/main.py" {
		t.Fatal("invalid source archive")
	}
	z.Close()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	member, _ := w.Create("../outside")
	member.Write([]byte("x"))
	w.Close()
	root := t.TempDir()
	zipPath := filepath.Join(root, "test.zip")
	os.WriteFile(zipPath, buf.Bytes(), 0600)
	if e = unzipProject(zipPath, root); e == nil {
		t.Fatal("unsafe ZIP extracted")
	}
}
