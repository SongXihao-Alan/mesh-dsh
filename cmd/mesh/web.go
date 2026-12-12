package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"
)

//go:embed index.html
var page []byte

//go:embed app.css
var appCSS []byte

//go:embed app.js
var appJS []byte

//go:embed appearance.js
var appearanceJS []byte

//go:embed brand.png
var brandPNG []byte

//go:embed market.js
var marketJS []byte

//go:embed plaza-art.webp
var plazaArt []byte

//go:embed market.css
var marketCSS []byte

//go:embed market.html
var marketPage []byte

//go:embed files.html
var filePage []byte

type ui struct {
	a           *app
	token, host string
	stop        func()
}
type action struct {
	ID, Card, Address, Peer string
	Allow, Introduce        bool
}
type state struct {
	Local   peer
	Peers   []peer
	Notes   map[string]string
	Invite  string
	Pending *peer
	Joining string
	In, Out []item
	Active  map[string]bool
}

func (a *app) snapshot() (state, error) {
	a.mu.Lock()
	s := state{Local: a.local, Peers: []peer{}, Notes: map[string]string{}, Active: map[string]bool{}}
	for _, p := range a.cfg.Peers {
		s.Peers = append(s.Peers, p)
	}
	slices.SortFunc(s.Peers, func(x, y peer) int {
		if x.Name < y.Name {
			return -1
		}
		if x.Name > y.Name {
			return 1
		}
		return 0
	})
	for id, n := range a.notes {
		s.Notes[id] = n
	}
	for k, v := range a.active {
		s.Active[k] = v
	}
	if c := a.cfg.Invite; c != nil && time.Now().Before(c.Until) {
		s.Invite = encodeCard(*c)
		s.Pending = a.cfg.Pending
	}
	if j := a.cfg.Joining; j != nil {
		s.Joining = "等待 " + j.Card.Owner.Name + " 确认配对"
		if !j.Requested {
			s.Joining = "正在联系 " + j.Card.Owner.Name
		}
		if n := a.notes[j.Card.Owner.ID]; n != "" {
			s.Joining += " · " + n
		}
		if time.Now().After(j.Card.Until) {
			s.Joining = "邀请已过期，请粘贴新邀请"
		}
	}
	a.mu.Unlock()
	var e error
	s.In, e = listItems(filepath.Join(a.dir, "in"))
	if e != nil {
		return s, e
	}
	s.Out, e = listItems(filepath.Join(a.dir, "out"))
	return s, e
}
func (a *app) act(op string, p action) error {
	return a.change(func(c *config) error {
		switch op {
		case "invite":
			me := a.local
			if p.Address != "" {
				if !validAddress(p.Address) {
					return errors.New("请输入 IP 和端口")
				}
				me.Addresses = append([]string{p.Address}, me.Addresses...)
				if len(me.Addresses) > 16 {
					me.Addresses = me.Addresses[:16]
				}
			}
			if p.Introduce {
				c.AutoPeers = true
			}
			c.Invite = &invitation{AgentID: c.AgentID, Token: randomID(32), Until: time.Now().Add(5 * time.Minute), Owner: me}
			c.Pending = nil
		case "join":
			card, e := decodeCard(p.Card)
			if e != nil {
				return e
			}
			if card.Owner.ID == a.id {
				return errors.New("请选择另一台设备的邀请")
			}
			if card.AgentID != "" && (!hexID(card.AgentID, 16) || (c.GroupBound && c.AgentID != card.AgentID)) {
				return errors.New("这台设备已加入其他 Agent 空间，或邀请无效")
			}
			if p.Introduce {
				c.AutoPeers = true
			}
			c.Joining = &joining{Card: card}
			delete(a.notes, card.Owner.ID)
		case "approve":
			if c.Pending == nil || p.ID != c.Pending.ID || c.Invite == nil || !time.Now().Before(c.Invite.Until) {
				return errors.New("没有有效的配对请求")
			}
			delete(c.Blocked, p.ID)
			c.JobPeers[p.ID] = p.Allow
			c.Peers[p.ID] = *c.Pending
			c.GroupBound = true
			c.AgentPeers[p.ID] = true
			c.Pending = nil
			c.Invite = nil
		case "cancel":
			c.Pending = nil
			c.Invite = nil
			c.Joining = nil
		case "remove":
			if _, ok := c.Peers[p.ID]; !ok {
				return errors.New("设备不存在")
			}
			c.Blocked[p.ID] = true
			delete(c.Peers, p.ID)
			delete(c.JobPeers, p.ID)
			delete(c.AgentPeers, p.ID)
			delete(a.notes, p.ID)
			if c.Joining != nil && c.Joining.Card.Owner.ID == p.ID {
				c.Joining = nil
			}
		default:
			return errors.New("未知操作")
		}
		return nil
	})
}
func (u *ui) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	if r.Host != u.host {
		http.Error(w, "无效主机", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/market.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Write(marketJS)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/plaza-art.webp" {
		w.Header().Set("Content-Type", "image/webp")
		w.Write(plazaArt)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/market.css" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(marketCSS)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/brand.png" {
		w.Header().Set("Content-Type", "image/png")
		w.Write(brandPNG)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/app.css" || r.URL.Path == "/app.js" || r.URL.Path == "/appearance.js") {
		if r.URL.Path == "/app.css" {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Write(appCSS)
		} else {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			if r.URL.Path == "/appearance.js" {
				w.Write(appearanceJS)
			} else {
				w.Write(appJS)
			}
		}
		return
	}
	if (r.URL.Path == "/" || r.URL.Path == "/files" || r.URL.Path == "/market") && r.Method == "GET" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/market" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; media-src blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			w.Write(marketPage)
		} else if r.URL.Path == "/files" {
			w.Write(filePage)
		} else {
			w.Write(page)
		}
		return
	}
	if r.URL.Path == "/task-tool" && r.Method == "POST" && r.Header.Get("Origin") == "" {
		r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
		v, e := u.a.jobTool(r)
		if e != nil {
			http.Error(w, e.Error(), 403)
			return
		}
		json.NewEncoder(w).Encode(v)
		return
	}
	if !sameToken(r.Header.Get("X-Mesh-Token"), u.token) {
		http.Error(w, "本机访问凭证失效，请重新打开应用", 403)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+u.host {
		http.Error(w, "来源无效", 403)
		return
	}
	if r.URL.Path == "/market-api" {
		u.marketHTTP(w, r)
		return
	}
	if r.URL.Path == "/agent" || r.URL.Path == "/report" || r.URL.Path == "/artifact" {
		u.agentHTTP(w, r)
		return
	}
	var result any = struct{}{}
	var e error
	switch {
	case r.Method == "GET" && r.URL.Path == "/state":
		result, e = u.a.snapshot()
	case r.Method == "POST" && r.URL.Path == "/send":
		name := r.URL.Query().Get("name")
		r.Body = http.MaxBytesReader(w, r.Body, fileLimit+1)
		if r.ContentLength > fileLimit {
			e = errors.New("单个文件上限 256 MiB")
			break
		}
		result, e = u.a.enqueue(r.URL.Query().Get("to"), name, r.Body)
	case r.Method == "GET" && r.URL.Path == "/file":
		id, t := r.URL.Query().Get("peer"), r.URL.Query().Get("id")
		if !hexID(id, 32) || !hexID(t, 16) {
			e = errors.New("无效文件")
			break
		}
		dir := filepath.Join(u.a.dir, "in", key(id, t))
		var m item
		if e = readJSON(filepath.Join(dir, "meta"), &m); e != nil {
			break
		}
		if m.Released {
			http.Error(w, "本机副本已清理", 410)
			return
		}
		var f *os.File
		f, e = os.Open(filepath.Join(dir, "data"))
		if e != nil {
			break
		}
		defer f.Close()
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": m.Name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, m.Name, m.At, f)
		return
	case r.Method == "POST" && r.URL.Path == "/action":
		op := r.URL.Query().Get("op")
		var p action
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 100<<10))
		if e = d.Decode(&p); e != nil {
			break
		}
		if op == "discard" {
			e = u.a.discard(p.Peer, p.ID)
		} else if op == "quit" {
			u.stop()
		} else {
			e = u.a.act(op, p)
		}
	default:
		http.NotFound(w, r)
		return
	}
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

type localAPI struct{ URL, Token string }

func (c localAPI) request(method, path string, body io.Reader) (*http.Response, error) {
	req, e := http.NewRequest(method, c.URL+path, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("X-Mesh-Token", c.Token)
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, errors.New(string(msg))
	}
	return resp, nil
}
func (c localAPI) send(id, name string, r io.Reader) (item, error) {
	var m item
	resp, e := c.request("POST", "/send?to="+url.QueryEscape(id)+"&name="+url.QueryEscape(name), r)
	if e != nil {
		return m, e
	}
	defer resp.Body.Close()
	e = json.NewDecoder(resp.Body).Decode(&m)
	return m, e
}
