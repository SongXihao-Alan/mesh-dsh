//go:build !windows

package main

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

func computerIsIdle(ctx context.Context) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-c", "IOHIDSystem", "-r", "-l", "-d", "1").Output()
	if err != nil {
		return false
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		_, after, found := bytes.Cut(line, []byte(`"HIDIdleTime" = `))
		if found {
			ns, err := strconv.ParseUint(string(bytes.TrimSpace(after)), 10, 64)
			return err == nil && ns >= uint64(5*time.Minute)
		}
	}
	return false
}
