package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Scan only with a locally installed engine. Never upload confidential files
// to an online scanner. The strict MP4/tensor checks apply on every device.
func scanMarketFile(ctx context.Context, path string) error {
	var programs []string
	if runtime.GOOS == "windows" {
		if base := os.Getenv("ProgramFiles"); filepath.IsAbs(base) {
			programs = []string{filepath.Join(base, "Windows Defender", "MpCmdRun.exe")}
		}
	} else {
		programs = []string{"/opt/homebrew/bin/clamscan", "/usr/local/bin/clamscan", "/usr/bin/clamscan"}
	}
	for _, exe := range programs {
		if st, e := os.Stat(exe); e != nil || !st.Mode().IsRegular() {
			continue
		}
		timeout, stop := context.WithTimeout(ctx, 75*time.Second)
		defer stop()
		args := []string{"--no-summary", "--", path}
		if runtime.GOOS == "windows" {
			args = []string{"-Scan", "-ScanType", "3", "-File", path, "-DisableRemediation"}
		}
		if err := exec.CommandContext(timeout, exe, args...).Run(); err != nil {
			return errors.New("本机安全扫描未通过，已拒收文件")
		}
		return nil
	}
	return nil
}
