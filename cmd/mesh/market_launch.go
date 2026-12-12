package main

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"time"
)

// A website can open a form or an order. Claiming, running, and publishing
// still require the user's action inside the authenticated local workbench.
func trialLaunchPath(raw string) (string, error) {
	bad := errors.New("视频广场链接无效")
	if len(raw) > 256 {
		return "", bad
	}
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "meshdsh" || u.Host != "video" || u.User != nil || u.Fragment != "" {
		return "", bad
	}
	if u.Path == "/publish" && u.RawQuery == "" {
		return "/market?compose=1", nil
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil || u.Path != "/order" || len(q) != 2 || len(q["id"]) != 1 || len(q["publisher"]) != 1 || !hexID(q.Get("id"), 16) || !hexID(q.Get("publisher"), 32) {
		return "", bad
	}
	return "/market?" + q.Encode(), nil
}
func launchTrial(raw string) error {
	path, e := trialLaunchPath(raw)
	if e != nil {
		return e
	}
	open := func() bool {
		ctl, e := getControl(dataDir())
		if e != nil {
			return false
		}
		u, e := url.Parse(ctl.URL)
		if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || !hexID(ctl.Token, 32) {
			return false
		}
		res, e := ctl.request("GET", "/state", nil)
		if e != nil {
			return false
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			return false
		}
		return browser(ctl.URL+path+"#"+ctl.Token) == nil
	}
	if open() {
		return nil
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	task := exec.Command(exe, "serve", "--headless")
	if e = task.Start(); e != nil {
		return e
	}
	task.Process.Release()
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
		time.Sleep(200 * time.Millisecond)
		if open() {
			return nil
		}
	}
	return errors.New("请打开 Mesh DSH，再进入视频广场")
}
