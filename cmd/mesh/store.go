package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const blockSize = 256 << 10
const fileLimit = 256 << 20
const boxLimit = 1 << 30

type peer struct {
	ID        string
	Name      string
	Addresses []string
}
type invitation struct {
	AgentID string
	Token   string
	Until   time.Time
	Owner   peer
}
type joining struct {
	Card      invitation
	Requested bool
}
type config struct {
	DeviceInfo           bool
	Schedules            []schedule
	AgentID              string
	GroupBound           bool
	AutoPeers, Router    bool
	Blocked              map[string]bool
	AgentPeers           map[string]bool
	JobPeers             map[string]bool
	Extensions           []extension
	Model                modelSettings
	Library, Page, Skill string
	Parallel             int
	Me                   string
	Peers                map[string]peer
	Invite               *invitation
	Pending              *peer
	Joining              *joining
}
type item struct {
	ID, Peer, Name, Digest string
	Size                   int64
	At                     time.Time
	Receipt                string
	Awaiting, Released     bool
}
type app struct {
	market        marketStore
	seen          map[string]time.Time
	capabilities  map[string]availability
	networkStatus string
	networkWake   chan struct{}
	dir           string
	journal       *journal
	worker        jobWorker
	coord         coordination
	cert          tls.Certificate
	id            string
	local         peer
	mu            sync.Mutex
	cfg           config
	files         sync.Mutex
	busy          map[string]bool
	active        map[string]bool
	notes         map[string]string
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func hexID(s string, n int) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == n && s == hex.EncodeToString(b)
}
func fingerprint(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func readJSON(path string, v any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}
func syncDir(p string) error {
	f, e := os.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	return flushDirectory(f)
}
func writeFile(path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".new-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDir(filepath.Dir(path))
}
func putJSON(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return writeFile(path, b)
}
func identity(dir string) (tls.Certificate, error) {
	path := filepath.Join(dir, "identity.pem")
	data, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return tls.Certificate{}, err
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil {
			return tls.Certificate{}, err
		}
		tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Mesh device"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
		if err != nil {
			return tls.Certificate{}, err
		}
		pk, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return tls.Certificate{}, err
		}
		data = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})...)
		if e = writeFile(path, data); e != nil {
			return tls.Certificate{}, e
		}
	} else if e != nil {
		return tls.Certificate{}, e
	}
	return tls.X509KeyPair(data, data)
}
func openApp(dir, name string) (*app, error) {
	for _, p := range []string{"", "out", "in", "partial"} {
		if e := os.MkdirAll(filepath.Join(dir, p), 0700); e != nil {
			return nil, e
		}
	}
	cert, e := identity(dir)
	if e != nil {
		return nil, e
	}
	a := &app{seen: map[string]time.Time{}, capabilities: map[string]availability{}, networkWake: make(chan struct{}, 1), dir: dir, cert: cert, id: fingerprint(cert.Certificate[0]), cfg: config{Me: name, Peers: map[string]peer{}}, busy: map[string]bool{}, active: map[string]bool{}, notes: map[string]string{}}
	if e = readJSON(filepath.Join(dir, "settings.json"), &a.cfg); e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	if a.cfg.Blocked == nil {
		a.cfg.Blocked = map[string]bool{}
	}
	if a.cfg.Peers == nil {
		a.cfg.Peers = map[string]peer{}
	}
	if a.cfg.AgentID == "" {
		a.cfg.AgentID = randomID(16)
	}
	if a.cfg.AgentPeers == nil {
		a.cfg.AgentPeers = map[string]bool{}
	}
	if a.cfg.JobPeers == nil {
		a.cfg.JobPeers = map[string]bool{}
	}
	marketKey, e := loadMarketKey(dir, a.id, cert.PrivateKey.(ed25519.PrivateKey).Seed())
	if e != nil {
		return nil, e
	}
	if e = a.market.init(dir, marketKey); e != nil {
		return nil, e
	}
	if a.journal, e = loadJournal(dir); e != nil {
		return nil, e
	}
	if e = a.save(); e != nil {
		return nil, e
	}
	// Reclaim staging debris only while this process holds the profile lock.
	for _, box := range []string{"out", "partial", "in"} {
		base := filepath.Join(dir, box)
		entries, e := os.ReadDir(base)
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			path := filepath.Join(base, entry.Name())
			if strings.HasPrefix(entry.Name(), ".new-") {
				if e = os.RemoveAll(path); e != nil {
					return nil, e
				}
				continue
			}
			if !entry.IsDir() {
				continue
			}
			var m item
			if e = readJSON(filepath.Join(path, "meta"), &m); e != nil {
				return nil, e
			}
			if box == "out" && m.Receipt != "" || box == "in" && m.Released {
				if e = os.Remove(filepath.Join(path, "data")); e != nil && !errors.Is(e, os.ErrNotExist) {
					return nil, e
				}
			}
		}
	}
	return a, nil
}
func (a *app) save() error { return putJSON(filepath.Join(a.dir, "settings.json"), a.cfg) }
func (a *app) trusted(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.cfg.Peers[id]
	return ok
}
func safeName(s string) bool {
	return s != "" && s != "." && s != ".." && len(s) <= 255 && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}
func listItems(dir string) ([]item, error) {
	result := []item{}
	ds, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	for _, d := range ds {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		var m item
		if e := readJSON(filepath.Join(dir, d.Name(), "meta"), &m); e != nil {
			return nil, e
		}
		result = append(result, m)
	}
	slices.SortFunc(result, func(a, b item) int { return b.At.Compare(a.At) })
	return result, nil
}
func usage(dir string) (int64, error) {
	items, e := listItems(dir)
	if e != nil {
		return 0, e
	}
	var total int64
	for _, m := range items {
		if !m.Released && (filepath.Base(dir) != "out" || m.Receipt == "") {
			total += m.Size
		}
	}
	return total, nil
}
func (a *app) enqueue(id, name string, r io.Reader) (item, error) {
	if !a.trusted(id) || !safeName(name) {
		return item{}, errors.New("请选择已配对设备和有效文件名")
	}
	a.files.Lock()
	defer a.files.Unlock()
	root := filepath.Join(a.dir, "out")
	used, e := usage(root)
	if e != nil {
		return item{}, e
	}
	tmp, e := os.MkdirTemp(root, ".new-")
	if e != nil {
		return item{}, e
	}
	defer os.RemoveAll(tmp)
	f, e := os.OpenFile(filepath.Join(tmp, "data"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return item{}, e
	}
	h := sha256.New()
	limit := min(int64(fileLimit), int64(boxLimit)-used)
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return item{}, e
	}
	if ce != nil {
		return item{}, ce
	}
	if n > limit {
		return item{}, errors.New("文件超过单件或发件箱容量上限")
	}
	m := item{ID: randomID(16), Peer: id, Name: name, Size: n, Digest: hex.EncodeToString(h.Sum(nil)), At: time.Now()}
	if e = putJSON(filepath.Join(tmp, "meta"), m); e != nil {
		return item{}, e
	}
	if e = os.Rename(tmp, filepath.Join(root, m.ID)); e != nil {
		return item{}, e
	}
	return m, syncDir(root)
}
func sameItem(a, b item) bool {
	return a.ID == b.ID && a.Peer == b.Peer && a.Name == b.Name && a.Size == b.Size && a.Digest == b.Digest
}
func key(id, t string) string { return id + "-" + t }
func (a *app) offer(id string, m item) (int64, string, error) {
	if !hexID(m.ID, 16) || !hexID(m.Digest, 32) || !safeName(m.Name) || m.Size < 0 || m.Size > fileLimit || m.Receipt != "" {
		return 0, "", errors.New("无效文件清单")
	}
	m.Peer = id
	m.Released = false
	m.Awaiting = false
	m.At = time.Now()
	k := key(id, m.ID)
	a.files.Lock()
	defer a.files.Unlock()
	for _, box := range []string{"in", "partial"} {
		path := filepath.Join(a.dir, box, k)
		var old item
		e := readJSON(filepath.Join(path, "meta"), &old)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return 0, "", e
		}
		if !sameItem(old, m) {
			return 0, "", errors.New("投递标识与文件内容冲突")
		}
		if box == "in" {
			return old.Size, old.Receipt, nil
		}
		info, e := os.Stat(filepath.Join(path, "data"))
		if e != nil {
			return 0, "", e
		}
		return info.Size(), "", nil
	}
	used, e := usage(filepath.Join(a.dir, "in"))
	if e != nil {
		return 0, "", e
	}
	partial, e := usage(filepath.Join(a.dir, "partial"))
	if e != nil {
		return 0, "", e
	}
	if used+partial+m.Size > boxLimit {
		return 0, "", errors.New("接收端空间配额不足")
	}
	base := filepath.Join(a.dir, "partial")
	tmp, e := os.MkdirTemp(base, ".new-")
	if e != nil {
		return 0, "", e
	}
	defer os.RemoveAll(tmp)
	if e = writeFile(filepath.Join(tmp, "data"), nil); e != nil {
		return 0, "", e
	}
	if e = putJSON(filepath.Join(tmp, "meta"), m); e != nil {
		return 0, "", e
	}
	if e = os.Rename(tmp, filepath.Join(base, k)); e != nil {
		return 0, "", e
	}
	return 0, "", syncDir(base)
}
func (a *app) finish(id string, m item) (string, error) {
	a.files.Lock()
	defer a.files.Unlock()
	path := filepath.Join(a.dir, "partial", key(id, m.ID))
	f, e := os.Open(filepath.Join(path, "data"))
	if e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.Copy(h, f)
	f.Close()
	if e != nil {
		return "", e
	}
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.Digest {
		if e = os.Truncate(filepath.Join(path, "data"), 0); e != nil {
			return "", e
		}
		return "", errors.New("校验失败，重新传输")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.cfg.Peers[id]; !ok {
		return "", errors.New("设备已移除")
	}
	m.Peer = id
	m.Released = false
	m.Awaiting = false
	m.At = time.Now()
	m.Receipt = fmt.Sprintf("%s.%s", a.id, m.ID)
	if e = putJSON(filepath.Join(path, "meta"), m); e != nil {
		return "", e
	}
	dest := filepath.Join(a.dir, "in")
	if e = os.Rename(path, filepath.Join(dest, key(id, m.ID))); e != nil {
		return "", e
	}
	if e = syncDir(dest); e != nil {
		return "", e
	}
	if e = syncDir(filepath.Dir(path)); e != nil {
		return "", e
	}
	return m.Receipt, nil
}

// Keep the receipt even after the owner removes the local copy.
func (a *app) discard(id, t string) error {
	if !hexID(id, 32) || !hexID(t, 16) {
		return errors.New("无效文件")
	}
	a.files.Lock()
	defer a.files.Unlock()
	dir := filepath.Join(a.dir, "in", key(id, t))
	var m item
	if e := readJSON(filepath.Join(dir, "meta"), &m); e != nil {
		return e
	}
	m.Released = true
	if e := putJSON(filepath.Join(dir, "meta"), m); e != nil {
		return e
	}
	if e := os.Remove(filepath.Join(dir, "data")); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return nil
}
