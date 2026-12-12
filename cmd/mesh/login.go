package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const loginLabel = "local.meshdsh.desktop.background"

func loginFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", loginLabel+".plist"), nil
	}
	if runtime.GOOS == "windows" {
		root := os.Getenv("APPDATA")
		if !filepath.IsAbs(root) {
			return "", errors.New("无法读取登录启动目录")
		}
		return filepath.Join(root, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "Mesh DSH.lnk"), nil
	}
	return "", errors.New("当前系统不支持登录启动")
}
func settingLogin(on bool) error {
	file, err := loginFile()
	if err != nil {
		return err
	}
	if !on {
		err = os.Remove(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		var path bytes.Buffer
		if err := xml.EscapeText(&path, []byte(executable)); err != nil {
			return err
		}
		plist := "<?xml version=\"1.0\" encoding=\"UTF-8\"?><plist version=\"1.0\"><dict><key>Label</key><string>" + loginLabel + "</string><key>ProgramArguments</key><array><string>" + path.String() + "</string><string>serve</string><string>--headless</string></array><key>RunAtLoad</key><true/></dict></plist>"
		return writeFile(file, []byte(plist))
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop';$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:MESH_LOGIN_LINK);$s.TargetPath=$env:MESH_LOGIN_EXE;$s.Arguments='serve --headless';$s.Save()")
	cmd.Env = append(os.Environ(), "MESH_LOGIN_LINK="+file, "MESH_LOGIN_EXE="+executable)
	return cmd.Run()
}
func loginEnabled() bool {
	file, e := loginFile()
	if e != nil {
		return false
	}
	_, e = os.Stat(file)
	return e == nil
}
