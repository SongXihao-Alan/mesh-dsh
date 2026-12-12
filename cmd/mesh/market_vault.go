package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Each object has a fresh salt and its own device-, purpose- and order-bound key.
// Authenticated chunks bound memory usage; the header authenticates the total length.
const vaultChunk = 64 << 10
const vaultMagic = "MSHVLT01"
const vaultHeader = 32

func (m *marketStore) objectCipher(label string, header []byte) (cipher.AEAD, error) {
	key, e := hkdf.Key(sha256.New, m.key, header[8:24], "Mesh DSH market v1/"+label, 32)
	if e != nil {
		return nil, e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(block)
}
func (m *marketStore) seal(path, label string, r io.Reader, size int64) error {
	if size < 1 || size > marketFileLimit {
		return errors.New("文件大小无效")
	}
	var header [vaultHeader]byte
	copy(header[:], vaultMagic)
	if _, e := rand.Read(header[8:24]); e != nil {
		return e
	}
	binary.BigEndian.PutUint64(header[24:], uint64(size))
	aead, e := m.objectCipher(label, header[:])
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".new-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, e = f.Write(header[:]); e != nil {
		return e
	}
	buf := make([]byte, vaultChunk+aead.Overhead())
	var nonce [12]byte
	for left, index := size, uint64(0); left > 0; index++ {
		n := min(int64(vaultChunk), left)
		if _, e = io.ReadFull(r, buf[:n]); e != nil {
			return e
		}
		binary.BigEndian.PutUint64(nonce[4:], index)
		if _, e = f.Write(aead.Seal(buf[:0], nonce[:], buf[:n], header[:])); e != nil {
			return e
		}
		left -= n
	}
	if n, e := io.CopyN(io.Discard, r, 1); n != 0 || e != io.EOF {
		return errors.New("文件长度发生改变")
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDir(filepath.Dir(path))
}

type vaultReader struct {
	file         *os.File
	aead         cipher.AEAD
	header       [vaultHeader]byte
	buf, pending []byte
	left         int64
	index        uint64
}

func (m *marketStore) unseal(path, label string, expected int64) (io.ReadCloser, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	s := &vaultReader{file: f}
	if _, e = io.ReadFull(f, s.header[:]); e != nil {
		f.Close()
		return nil, e
	}
	s.left = int64(binary.BigEndian.Uint64(s.header[24:]))
	if string(s.header[:8]) != vaultMagic || s.left < 1 || s.left > marketFileLimit || expected >= 0 && s.left != expected {
		f.Close()
		return nil, errors.New("加密文件头无效")
	}
	s.aead, e = m.objectCipher(label, s.header[:])
	if e != nil {
		f.Close()
		return nil, e
	}
	st, e := f.Stat()
	chunks := (s.left + vaultChunk - 1) / vaultChunk
	if e != nil || st.Size() != vaultHeader+s.left+chunks*int64(s.aead.Overhead()) {
		f.Close()
		return nil, errors.New("加密文件不完整")
	}
	s.buf = make([]byte, vaultChunk+s.aead.Overhead())
	return s, nil
}
func (s *vaultReader) Close() error { return s.file.Close() }
func (s *vaultReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(s.pending) == 0 {
		if s.left == 0 {
			return 0, io.EOF
		}
		n := min(int64(vaultChunk), s.left)
		block := s.buf[:n+int64(s.aead.Overhead())]
		if _, e := io.ReadFull(s.file, block); e != nil {
			return 0, e
		}
		var nonce [12]byte
		binary.BigEndian.PutUint64(nonce[4:], s.index)
		b, e := s.aead.Open(block[:0], nonce[:], block, s.header[:])
		if e != nil {
			return 0, errors.New("加密文件校验失败")
		}
		s.pending = b
		s.left -= n
		s.index++
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}
func (m *marketStore) save() error {
	b, e := json.Marshal(m.db)
	if e != nil {
		return e
	}
	return m.seal(filepath.Join(m.dir, "ledger.sealed"), "ledger", bytes.NewReader(b), int64(len(b)))
}
func (m *marketStore) loadLedger() error {
	f, e := m.unseal(filepath.Join(m.dir, "ledger.sealed"), "ledger", -1)
	if errors.Is(e, os.ErrNotExist) {
		return readJSON(filepath.Join(m.dir, "ledger.json"), &m.db)
	}
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(f)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, &m.db)
}
func (m *marketStore) install(id, src string, b *marketBlob) error {
	dir := filepath.Join(m.dir, id)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	hash := sha256.New()
	path := m.path(id, b.Hash)
	// Verify before replacement so a failed legacy migration cannot commit a bad copy.
	if n, e := io.Copy(hash, io.LimitReader(f, marketFileLimit+1)); e != nil || n != b.Size || hex.EncodeToString(hash.Sum(nil)) != b.Hash {
		return fmt.Errorf("订单文件校验失败")
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	return m.seal(path, id+"/"+b.Hash, f, b.Size)
}
func (m *marketStore) migrateVault() error {
	for id, o := range m.db.Orders {
		for _, b := range []*marketBlob{o.Input, o.Checkpoint, o.Result} {
			if b == nil {
				continue
			}
			if !hexID(id, 16) || !hexID(b.Hash, 32) {
				return errors.New("订单账本含有无效文件标识")
			}
			old := filepath.Join(m.dir, id, b.Hash)
			if _, e := os.Stat(old); errors.Is(e, os.ErrNotExist) {
				continue
			} else if e != nil {
				return e
			}
			if e := m.install(id, old, b); e != nil {
				return e
			}
			if e := os.Remove(old); e != nil {
				return e
			}
		}
	}
	if e := m.save(); e != nil {
		return e
	}
	if e := os.Remove(filepath.Join(m.dir, "ledger.json")); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return syncDir(m.dir)
}
