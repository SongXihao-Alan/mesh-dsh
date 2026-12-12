package main

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Headless installations may inject a secret from their own secret manager.
var loadMarketKey = systemMarketKey

func systemMarketKey(dir, id string, seed []byte) ([]byte, error) {
	secret, provided := os.LookupEnv("MESH_TRIAL_VAULT_SECRET")
	if !provided {
		name := "trial-" + id
		var missing bool
		var err error
		switch runtime.GOOS {
		case "darwin":
			out, e := exec.Command("/usr/bin/security", "find-generic-password", "-s", "MeshDSH-"+name, "-a", "model", "-w").Output()
			secret = strings.TrimSpace(string(out))
			err = e
			var status *exec.ExitError
			missing = errors.As(e, &status) && status.ExitCode() == 44
		case "windows":
			_, e := os.Stat(filepath.Join(dir, "model-"+name+".secret"))
			missing = errors.Is(e, os.ErrNotExist)
			if !missing {
				secret, err = vault(dir, name, "get", "")
			}
		default:
			return nil, errors.New("此系统需要通过密钥管理器提供 MESH_TRIAL_VAULT_SECRET")
		}
		if missing {
			if _, e := os.Stat(filepath.Join(dir, "market", "ledger.sealed")); !errors.Is(e, os.ErrNotExist) {
				return nil, errors.New("缺少该设备原有的市场密钥，请恢复系统凭据")
			}
			secret = randomID(32)
			_, err = vault(dir, name, "put", secret)
			if err == nil {
				var check string
				check, err = vault(dir, name, "get", "")
				if err == nil && check != secret {
					err = errors.New("系统凭据未保存")
				}
			}
		}
		if err != nil {
			return nil, errors.New("无法访问市场加密密钥，请解锁系统凭据后重试")
		}
	}
	master, e := hex.DecodeString(secret)
	if e != nil || len(master) != 32 {
		return nil, errors.New("市场加密密钥无效")
	}
	return hkdf.Key(sha256.New, master, seed, "Mesh DSH private market vault v1", 32)
}
