//go:build !windows

package main

import (
	"context"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// Go reads environment proxy variables, while a Mac user typically sets an
// HTTPS proxy in System Settings. Only the public title directory uses it.
func directorySystemProxy(ctx context.Context) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(line, " : ")
		if ok {
			values[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if values["HTTPSEnable"] != "1" || values["HTTPSProxy"] == "" {
		return ""
	}
	port, e := strconv.Atoi(values["HTTPSPort"])
	if e != nil || port < 1 || port > 65535 {
		return ""
	}
	return "http://" + net.JoinHostPort(strings.Trim(values["HTTPSProxy"], "[]"), strconv.Itoa(port))
}
