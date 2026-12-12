package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// Bootstrap the local interpreter before installing Seatbelt. No job data is
// read until the policy is active. Encoding runs inside the same process.
const videoSandbox = `(version 1)
(allow default)
(deny network*)
(deny appleevent-send)
(deny mach-lookup (global-name "com.apple.securityd") (global-name "com.apple.coreservices.launchservicesd"))
(deny file-read-data)
(allow file-read-data (subpath "/System") (subpath "/usr/lib") (subpath "/usr/share")
 (subpath "/Library/Apple") (subpath "/dev") (literal "/private/etc/localtime")
 (subpath (param "WORK")) (subpath (param "ENV")) (subpath (param "BASE"))
 (literal (param "DIT")) (literal (param "T5")) (literal (param "VAE"))
 (literal (param "TOKENIZER")) (subpath (param "WAN")))
(deny file-write*)
(allow file-write* (subpath (param "WORK")) (literal "/dev/null"))
(deny process-exec)
`
const enterVideoSandbox = `
import ctypes, json, os, runpy, site, sys, sysconfig
lib = ctypes.CDLL("/usr/lib/libsandbox.1.dylib", use_errno=True)
policy = os.environ.pop("MESH_WORKER_POLICY").encode()
params = [p.encode() for p in json.loads(os.environ.pop("MESH_WORKER_PATHS"))]
params.extend([b"BASE", os.path.realpath(sysconfig.get_path("stdlib")).encode()])
argv = (ctypes.c_char_p * (len(params)+1))(*params, None)
err = ctypes.c_char_p()
apply = lib.sandbox_init_with_parameters
apply.argtypes = [ctypes.c_char_p, ctypes.c_uint64, ctypes.POINTER(ctypes.c_char_p), ctypes.POINTER(ctypes.c_char_p)]
apply.restype = ctypes.c_int
if apply(policy, 0, argv, ctypes.byref(err)) != 0:
    raise SystemExit("无法启动隔离运行器")
site.main()
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
`

func videoCommand(ctx context.Context, s marketSettings, dir string, args ...string) (*exec.Cmd, error) {
	work, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return nil, e
	}
	env, e := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(s.Python)))
	if e != nil {
		return nil, e
	}
	if _, e = os.Stat(filepath.Join(env, "pyvenv.cfg")); e != nil {
		return nil, errors.New("请在运行设置选择独立的万相 Python 环境")
	}
	weights, e := filepath.EvalSymlinks(s.Weights)
	if e != nil {
		return nil, e
	}
	source, e := filepath.EvalSymlinks(s.Source)
	if e != nil {
		return nil, e
	}
	tmp := filepath.Join(work, "tmp")
	if e = os.MkdirAll(tmp, 0700); e != nil {
		return nil, e
	}
	params, _ := json.Marshal([]string{"WORK", work, "ENV", env, "DIT", filepath.Join(weights, "diffusion_pytorch_model.safetensors"), "T5", filepath.Join(weights, "models_t5_umt5-xxl-enc-bf16.safetensors"), "VAE", filepath.Join(weights, "Wan2.1_VAE.safetensors"), "TOKENIZER", filepath.Join(weights, "google", "umt5-xxl", "tokenizer.json"), "WAN", filepath.Join(source, "wan")})
	cmd := exec.CommandContext(ctx, s.Python, append([]string{"-I", "-S", "-B", "-c", enterVideoSandbox}, args...)...)
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8", "MESH_WORKER_POLICY=" + videoSandbox, "MESH_WORKER_PATHS=" + string(params), "MESH_ISOLATED_ENCODE=1", "HF_HUB_OFFLINE=1", "TOKENIZERS_PARALLELISM=false"}
	return cmd, nil
}
