package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func device(t *testing.T, dir, name string) *app {
	t.Helper()
	a, e := openApp(dir, name)
	if e != nil {
		t.Fatal(e)
	}
	a.local = peer{ID: a.id, Name: name, Addresses: []string{"127.0.0.1:45326"}}
	return a
}
func trust(t *testing.T, a, b *app) {
	t.Helper()
	if e := a.change(func(c *config) error { c.Peers[b.id] = b.local; return nil }); e != nil {
		t.Fatal(e)
	}
}

type dropReceipt struct{ net.Conn }

func (d dropReceipt) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"Op":"delivered"`)) {
		d.Conn.Close()
		return 0, io.ErrClosedPipe
	}
	return d.Conn.Write(p)
}
func sendBetween(a, b *app, m item, loseAck bool) error {
	x, y := net.Pipe()
	defer x.Close()
	var receiver net.Conn = y
	if loseAck {
		receiver = dropReceipt{y}
	}
	done := make(chan error, 1)
	go func() {
		defer y.Close()
		l := newLink(receiver)
		f, e := l.expect("offer")
		if e == nil {
			e = b.receiveOne(l, a.id, *f.File)
		}
		done <- e
	}()
	e := a.sendOne(newLink(x), b.id, m)
	x.Close()
	r := <-done
	return errors.Join(e, r)
}
func TestInterruptedReceiptAndRestart(t *testing.T) {
	a := device(t, t.TempDir(), "上海")
	b := device(t, t.TempDir(), "北京")
	trust(t, a, b)
	trust(t, b, a)
	data := bytes.Repeat([]byte("agent"), blockSize)
	m, e := a.enqueue(b.id, "报告.pdf", bytes.NewReader(data))
	if e != nil {
		t.Fatal(e)
	}
	// Break a transfer immediately after the first durable chunk acknowledgement.
	x, y := net.Pipe()
	done := make(chan error, 1)
	go func() { defer y.Close(); done <- b.receiveOne(newLink(y), a.id, m) }()
	l := newLink(x)
	if _, e = l.expect("offset"); e != nil {
		t.Fatal(e)
	}
	if e = l.write(frame{Op: "chunk", Data: data[:blockSize], Hash: fingerprint(data[:blockSize])}); e != nil {
		t.Fatal(e)
	}
	if off, e := l.expect("offset"); e != nil || off.Offset != blockSize {
		t.Fatal(off.Offset, e)
	}
	x.Close()
	if <-done == nil {
		t.Fatal("expected interruption")
	}
	a = device(t, a.dir, "上海")
	b = device(t, b.dir, "北京")
	if off, receipt, e := b.offer(a.id, m); e != nil || off != blockSize || receipt != "" {
		t.Fatalf("resume %d %q %v", off, receipt, e)
	}
	if e = sendBetween(a, b, m, true); e == nil {
		t.Fatal("final receipt should be lost")
	}
	s, e := a.snapshot()
	if e != nil || len(s.Out) != 1 || s.Out[0].Receipt != "" || !s.Out[0].Awaiting {
		t.Fatal("sender falsely acknowledged", e)
	}
	b = device(t, b.dir, "北京")
	a = device(t, a.dir, "上海")
	if e = sendBetween(a, b, m, false); e != nil {
		t.Fatal(e)
	}
	in, e := listItems(filepath.Join(b.dir, "in"))
	if e != nil || len(in) != 1 || in[0].Receipt == "" {
		t.Fatal("missing or duplicate delivery", e)
	}
	body, e := os.ReadFile(filepath.Join(b.dir, "in", key(a.id, m.ID), "data"))
	if e != nil || !bytes.Equal(body, data) {
		t.Fatal("content mismatch", e)
	}
	wrong := m
	wrong.Name = "另一个文件"
	if _, _, e = b.offer(a.id, wrong); e == nil {
		t.Fatal("conflicting manifest accepted")
	}
	if e = b.discard(a.id, m.ID); e != nil {
		t.Fatal(e)
	}
	if _, receipt, e := b.offer(a.id, m); e != nil || receipt != in[0].Receipt {
		t.Fatal("lost receipt after cleanup", e)
	}
	if _, e = os.Stat(filepath.Join(a.dir, "out", m.ID, "data")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("spool left on disk", e)
	}
}
func TestEmptySameNameAndRevocation(t *testing.T) {
	a := device(t, t.TempDir(), "A")
	b := device(t, t.TempDir(), "B")
	trust(t, a, b)
	trust(t, b, a)
	for _, text := range []string{"", "other"} {
		m, e := a.enqueue(b.id, "一样.txt", bytes.NewBufferString(text))
		if e != nil {
			t.Fatal(e)
		}
		if e = sendBetween(a, b, m, false); e != nil {
			t.Fatal(e)
		}
	}
	items, e := listItems(filepath.Join(b.dir, "in"))
	if e != nil || len(items) != 2 || items[0].ID == items[1].ID {
		t.Fatal("same display name collided", e)
	}
	m, e := a.enqueue(b.id, "x.txt", bytes.NewReader(nil))
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = b.offer(a.id, m); e != nil {
		t.Fatal(e)
	}
	if e = b.act("remove", action{ID: a.id}); e != nil {
		t.Fatal(e)
	}
	if _, e = b.finish(a.id, m); e == nil {
		t.Fatal("revoked commit")
	}
}
func TestLocalManagementBoundaries(t *testing.T) {
	a := device(t, t.TempDir(), "A")
	u := ui{a: a, token: "test-secret", host: "127.0.0.1:8123"}
	for _, s := range []struct {
		host, token, origin string
		want                int
	}{{u.host, "", "", 403}, {"foreign.example", u.token, "", 403}, {u.host, u.token, "https://foreign.example", 403}, {u.host, u.token, "", 200}} {
		req := httptest.NewRequest("GET", "http://"+s.host+"/state", nil)
		req.Header.Set("X-Mesh-Token", s.token)
		req.Header.Set("Origin", s.origin)
		w := httptest.NewRecorder()
		u.ServeHTTP(w, req)
		if w.Code != s.want {
			t.Fatalf("got %d expected %d", w.Code, s.want)
		}
	}
}
