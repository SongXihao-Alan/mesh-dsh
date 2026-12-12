package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"golang.org/x/net/http/httpproxy"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"time"
)

const trialSite = "https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site"

type directoryCard struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

func visibleOnWebsite(o marketOrder) bool {
	return eligibleTrial(o) && !o.Confidential && (o.Status == "open" || o.Status == "running" || o.Status == "review")
}
func (m *marketStore) hasWebsiteCardsLocked() bool {
	if !m.db.PublicDiscovery || !m.db.Enabled {
		return false
	}
	for _, o := range m.db.Orders {
		if visibleOnWebsite(o) {
			return true
		}
	}
	return false
}
func (a *app) syncTrialDirectory() {
	m := &a.market
	target := trialSite
	if v, ok := os.LookupEnv("MESH_TRIAL_DIRECTORY"); ok {
		target = v
	} else if _, testing := os.LookupEnv("MESH_MARKET_BOOTSTRAP"); testing {
		return
	}
	if target == "" {
		return
	}
	m.mu.Lock()
	if !m.db.DirectoryUsed || m.closing || m.websiteBusy || time.Now().Before(m.websiteNext) {
		m.mu.Unlock()
		return
	}
	cards := []directoryCard{}
	if m.db.Enabled && m.db.PublicDiscovery {
		for _, o := range m.db.Orders {
			if visibleOnWebsite(o) {
				cards = append(cards, directoryCard{o.ID, o.Title, o.Status})
			}
		}
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	m.websiteBusy = true
	m.websiteNext = time.Now().Add(60 * time.Second)
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.ctxOrBackground(), 8*time.Second)
		defer cancel()
		raw, _ := json.Marshal(struct {
			At     int64           `json:"at"`
			Orders []directoryCard `json:"orders"`
		}{time.Now().UnixMilli(), cards})
		key := a.cert.PrivateKey.(ed25519.PrivateKey)
		msg, _ := json.Marshal(map[string][]byte{"key": key.Public().(ed25519.PublicKey), "message": raw, "signature": ed25519.Sign(key, append([]byte("Mesh video directory v1\n"), raw...))})
		req, e := http.NewRequestWithContext(ctx, "POST", target+"/api/catalog", bytes.NewReader(msg))
		ok := false
		if e == nil {
			req.Header.Set("Content-Type", "application/json")
			transport := http.DefaultTransport.(*http.Transport).Clone()
			defer transport.CloseIdleConnections()
			if target == trialSite {
				proxySettings := httpproxy.FromEnvironment()
				if proxySettings.HTTPSProxy == "" {
					proxySettings.HTTPSProxy = directorySystemProxy(ctx)
				}
				resolveProxy := proxySettings.ProxyFunc()
				transport.Proxy = func(r *http.Request) (*url.URL, error) { return resolveProxy(r.URL) }
			}
			client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			if res, err := client.Do(req); err == nil {
				io.Copy(io.Discard, io.LimitReader(res.Body, 512))
				res.Body.Close()
				ok = res.StatusCode == 200
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.websiteBusy = false
		if ok {
			m.websiteStatus = "网页目录已同步"
			if len(cards) == 0 && !m.hasWebsiteCardsLocked() {
				// Acknowledge the final removal once. An offline or private-only profile
				// then stays silent until it has a public card to advertise again.
				m.db.DirectoryUsed = false
				if err := m.save(); err != nil {
					m.db.DirectoryUsed = true
				}
			}
		} else {
			m.websiteStatus = "网页目录暂未同步，正在重试"
		}
	}()
}
