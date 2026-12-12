// The per-user installer carries a hash-pinned ZIP after the Windows GUI executable.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

var payloadHash, payloadSize string

func message(body string, flags uintptr) uintptr {
	title, _ := syscall.UTF16PtrFromString("Mesh DSH")
	text, _ := syscall.UTF16PtrFromString(body)
	value, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags)
	return value
}

const uninstallScript = `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms
if ([Windows.Forms.MessageBox]::Show('卸载 Mesh DSH？会话和个人数据将保留。','Mesh DSH','OKCancel') -ne 'OK') {exit}
$root=$PSScriptRoot
if ((Get-Content -LiteralPath (Join-Path $root '.mesh-install') -Raw) -ne 'local.meshdsh.desktop') {throw '安装标识不匹配'}
$menu=[Environment]::GetFolderPath('Programs')
try {
 Get-ChildItem -LiteralPath $root -Directory | Where-Object { $_.Name -match '^[a-f0-9]{20}$' -and -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } | ForEach-Object {Remove-Item -Recurse -Force -LiteralPath $_.FullName}
 Remove-Item -LiteralPath (Join-Path ([Environment]::GetFolderPath('Startup')) 'Mesh DSH.lnk') -ErrorAction SilentlyContinue
 Remove-Item -LiteralPath (Join-Path $menu 'Mesh DSH.lnk') -ErrorAction SilentlyContinue
 Remove-Item -LiteralPath 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\local.meshdsh.desktop' -Recurse -ErrorAction SilentlyContinue
 Remove-Item -LiteralPath 'HKCU:\Software\Classes\meshdsh' -Recurse -ErrorAction SilentlyContinue
 Remove-Item -LiteralPath (Join-Path $root '.mesh-install')
 Remove-Item -LiteralPath $PSCommandPath
 if (-not (Get-ChildItem -Force -LiteralPath $root)) {Remove-Item -LiteralPath $root}
} catch { [Windows.Forms.MessageBox]::Show('请先在设置中退出 Mesh DSH，然后重新卸载。','Mesh DSH') | Out-Null }
`
const register = `$ErrorActionPreference='Stop'
$s=(New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'Mesh DSH.lnk'))
$s.TargetPath=$env:MESH_EXE
$icon=Join-Path (Split-Path -Parent $env:MESH_EXE) 'Mesh.ico'
$s.IconLocation=$icon
$s.WorkingDirectory=(Split-Path $env:MESH_EXE)
$s.Save()
$login=Join-Path ([Environment]::GetFolderPath('Startup')) 'Mesh DSH.lnk'
if(Test-Path -LiteralPath $login){$l=(New-Object -ComObject WScript.Shell).CreateShortcut($login);$l.TargetPath=$env:MESH_EXE;$l.IconLocation=$icon;$l.Save()}
$scheme='HKCU:\Software\Classes\meshdsh'
New-Item -Path ($scheme+'\shell\open\command') -Force | Out-Null
Set-Item -Path $scheme -Value 'URL:Mesh DSH video'
New-ItemProperty -Path $scheme -Name 'URL Protocol' -Value '' -Force | Out-Null
Set-Item -Path ($scheme+'\shell\open\command') -Value ('"'+$env:MESH_EXE+'" video-link "%1"')
$key='HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\local.meshdsh.desktop'
New-Item -Path $key -Force | Out-Null
Set-ItemProperty $key DisplayName 'Mesh DSH'
Set-ItemProperty $key DisplayVersion '0.6.2'
Set-ItemProperty $key DisplayIcon $icon
Set-ItemProperty $key UninstallString ('"'+$env:MESH_PS+'" -NoProfile -STA -ExecutionPolicy RemoteSigned -File "'+$env:MESH_UNINSTALL+'"')
`

func install() (string, error) {
	own, err := os.Executable()
	if err != nil {
		return "", err
	}
	file, err := os.Open(own)
	if err != nil {
		return "", err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return "", err
	}
	length, err := strconv.ParseInt(payloadSize, 10, 64)
	if err != nil || length <= 0 || length >= st.Size() {
		return "", errors.New("安装载荷无效")
	}
	section := io.NewSectionReader(file, st.Size()-length, length)
	hash := sha256.New()
	if _, err = io.Copy(hash, section); err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != payloadHash {
		return "", errors.New("安装包校验失败，请重新获取")
	}
	files, err := zip.NewReader(section, length)
	if err != nil {
		return "", err
	}
	base := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(base) {
		return "", errors.New("无法读取本机应用目录")
	}
	root := filepath.Join(base, "Programs", "Mesh DSH")
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	final := filepath.Join(root, payloadHash[:20])
	exe := filepath.Join(final, "Mesh DSH.exe")
	if _, err = os.Stat(exe); errors.Is(err, os.ErrNotExist) {
		stage, err := os.MkdirTemp(root, ".install-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(stage)
		for _, item := range files.File {
			if !fs.ValidPath(item.Name) || !filepath.IsLocal(filepath.FromSlash(item.Name)) || !item.Mode().IsRegular() {
				return "", errors.New("包内路径无效")
			}
			path := filepath.Join(stage, filepath.FromSlash(item.Name))
			if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return "", err
			}
			source, err := item.Open()
			if err != nil {
				return "", err
			}
			target, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				source.Close()
				return "", err
			}
			_, err = io.Copy(target, source)
			source.Close()
			closeErr := target.Close()
			if err != nil {
				return "", err
			}
			if closeErr != nil {
				return "", closeErr
			}
		}
		if err = os.Rename(stage, final); err != nil {
			if _, other := os.Stat(exe); other != nil {
				return "", err
			}
		}
	} else if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(root, ".mesh-install"), []byte("local.meshdsh.desktop"), 0600); err != nil {
		return "", err
	}
	uninstall := filepath.Join(root, "Uninstall.ps1")
	if err = os.WriteFile(uninstall, []byte("\xef\xbb\xbf"+uninstallScript), 0600); err != nil {
		return "", err
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", register)
	cmd.Env = append(os.Environ(), "MESH_EXE="+exe, "MESH_PS="+ps, "MESH_UNINSTALL="+uninstall)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err = cmd.Run(); err != nil {
		return "", fmt.Errorf("创建开始菜单和卸载入口失败：%w", err)
	}
	return exe, nil
}
func main() {
	if message("将为当前 Windows 用户安装 Mesh DSH，并创建开始菜单入口。", 0x21) != 1 {
		return
	}
	exe, err := install()
	if err != nil {
		message(strings.TrimSpace(err.Error()), 0x10)
		return
	}
	if message("安装完成。现在打开 Mesh DSH？", 0x24) == 6 {
		if err := exec.Command(exe).Start(); err != nil {
			message(err.Error(), 0x10)
		}
	}
}
