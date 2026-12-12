package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

func (m *marketStore) retryPath(o marketOrder, slot string) (string, string) {
	name := fmt.Sprintf("%s-%s-%d-%s", o.Owner, o.ID, o.Attempt, slot)
	return filepath.Join(m.dir, "retry", name), "retry/" + name
}
func (m *marketStore) keepRetry(o marketOrder, slot, file string, b *marketBlob) error {
	path, label := m.retryPath(o, slot)
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	return m.seal(path, label, f, b.Size)
}
func (m *marketStore) restoreRetry(o marketOrder, slot, dest string) error {
	path, label := m.retryPath(o, slot)
	r, e := m.unseal(path, label, -1)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = io.Copy(f, r)
	return e
}
func (m *marketStore) cleanRetries() error {
	root := filepath.Join(m.dir, "retry")
	entries, e := os.ReadDir(root)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	keep := make(map[string]bool)
	for key, lease := range m.db.Claims {
		if len(key) != 97 || key[64] != '/' || lease.Until <= time.Now().Unix() {
			continue
		}
		for _, slot := range []string{"result", "checkpoint"} {
			p, _ := m.retryPath(marketOrder{Owner: key[:64], ID: key[65:], Attempt: lease.Attempt}, slot)
			keep[filepath.Base(p)] = true
		}
	}
	for _, e := range entries {
		if e.Type().IsRegular() && !keep[e.Name()] {
			if err := os.Remove(filepath.Join(root, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
