package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func credentialID(device string, m modelSettings) string {
	return fingerprint([]byte(device + "\x00" + m.Provider + "\x00" + m.Endpoint))
}
func vault(dir, id, op, value string) (string, error) {
	if runtime.GOOS == "darwin" {
		service := "MeshDSH-" + id
		var cmd *exec.Cmd
		switch op {
		case "get":
			cmd = exec.Command("/usr/bin/security", "find-generic-password", "-s", service, "-a", "model", "-w")
		case "put":
			if strings.ContainsAny(value, "\r\n\x00") {
				return "", errors.New("密钥格式无效")
			}
			cmd = exec.Command("/usr/bin/security", "-i")
			esc := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(value)
			cmd.Stdin = strings.NewReader("add-generic-password -U -s " + service + " -a model -w \"" + esc + "\"\n")
		case "delete":
			cmd = exec.Command("/usr/bin/security", "delete-generic-password", "-s", service, "-a", "model")
		default:
			return "", errors.New("凭据操作无效")
		}
		out, e := cmd.Output()
		if e != nil {
			return "", errors.New("系统钥匙串操作未完成")
		}
		return strings.TrimSpace(string(out)), nil
	}
	if runtime.GOOS != "windows" {
		return "", errors.New("当前系统不支持持久保存密钥")
	}
	path := filepath.Join(dir, "model-"+id+".secret")
	if op == "delete" {
		e := os.Remove(path)
		if errors.Is(e, os.ErrNotExist) {
			e = nil
		}
		return "", e
	}
	prefix := "Add-Type -AssemblyName System.Security; $s=[Console]::In.ReadToEnd();"
	var script string
	if op == "get" {
		b, e := os.ReadFile(path)
		if e != nil {
			return "", e
		}
		value = string(b)
		script = "[Console]::Write([Text.Encoding]::UTF8.GetString([Security.Cryptography.ProtectedData]::Unprotect([Convert]::FromBase64String($s),$null,'CurrentUser')))"
	} else {
		script = "[Console]::Write([Convert]::ToBase64String([Security.Cryptography.ProtectedData]::Protect([Text.Encoding]::UTF8.GetBytes($s),$null,'CurrentUser')))"
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", prefix+script)
	cmd.Stdin = strings.NewReader(value)
	b, e := cmd.Output()
	if e != nil {
		return "", errors.New("系统凭据保护操作失败")
	}
	if op == "put" {
		return "", writeFile(path, b)
	}
	return string(b), nil
}
