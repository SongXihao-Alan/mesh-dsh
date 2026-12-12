"""Prepare the pinned Wan2.1 MLX runtime files outside the application directory.

Run with a Python that has torch and safetensors. The inference Python also needs
mlx, numpy, tokenizers, einops>=0.8.2 and imageio-ffmpeg. Downloads resume by chunk.
"""
import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
from urllib.parse import quote

from verify_wan_resume import FILES, REV, SOURCE_HASH, convert, digest

SIZES = {"Wan2.1_VAE.pth": 507609880, "diffusion_pytorch_model.safetensors": 5676070424,
         "models_t5_umt5-xxl-enc-bf16.pth": 11361920418}
HOST = "https://www.modelscope.cn/models/Wan-AI/Wan2.1-T2V-1.3B/resolve/master/"
API = "https://api.github.com/repos/ml-explore/mlx-examples"
CHUNK = 32 << 20


def curl(url, output, *options):
    subprocess.run(["curl", "--fail", "--silent", "--show-error", "--location",
                    "--retry", "3", "--connect-timeout", "12", "--max-time", "150",
                    *options, url, "--output", str(output)], check=True)


def model_file(directory, name):
    target = directory / name
    target.parent.mkdir(parents=True, exist_ok=True)
    if target.exists() and digest(target) == FILES[name]:
        return
    temp = target.with_suffix(".download")
    size = SIZES.get(name)
    if size is None:
        curl(HOST + quote(name), temp)
    else:
        pieces = target.parent / ("." + target.name + ".chunks")
        pieces.mkdir(exist_ok=True)

        def part(offset):
            end = min(size, offset + CHUNK) - 1
            path = pieces / str(offset)
            if not path.exists() or path.stat().st_size != end-offset+1:
                pending = path.with_suffix(".partial")
                curl(HOST + quote(name) + "?marketpart=" + str(offset), pending,
                     "--range", f"{offset}-{end}", "--max-filesize", str(end-offset+1))
                if pending.stat().st_size != end-offset+1:
                    raise ValueError("Incomplete range")
                pending.replace(path)
            return path

        with ThreadPoolExecutor(8) as pool, temp.open("wb") as out:
            for index,chunk in enumerate(pool.map(part, range(0, size, CHUNK)),1):
                with chunk.open("rb") as source:
                    while block := source.read(4 << 20):
                        out.write(block)
                if index % 16 == 0:
                    print(f"下载 {name}　{out.tell()/1e9:.1f} / {size/1e9:.1f} GB", flush=True)
    if digest(temp) != FILES[name]:
        raise ValueError(f"Model checksum failed: {name}")
    temp.replace(target)
    if size is not None:
        for offset in range(0,size,CHUNK):
            (pieces / str(offset)).unlink()
        pieces.rmdir()
    print("Verified", name, flush=True)


def source_files(parent):
    dest = parent / "wan"
    dest.mkdir(parents=True, exist_ok=True)

    def verified():
        h = hashlib.sha256()
        for path in sorted(dest.glob("*.py")):
            h.update(path.name.encode() + b"\0" + path.read_bytes())
        return h.hexdigest() == SOURCE_HASH

    if verified():
        return
    with tempfile.TemporaryDirectory(dir=parent) as tmp:
        tmp = Path(tmp)
        curl(f"{API}/contents/video/wan2.1/wan?ref={REV}", tmp/"files")
        def get(entry):
            name = entry["name"]
            if not name.endswith(".py") or Path(name).name != name:
                return
            curl(f"{API}/git/blobs/{entry['sha']}", tmp/name)
            data = base64.b64decode(json.loads((tmp/name).read_bytes())["content"])
            (dest/name).write_bytes(data)
        with ThreadPoolExecutor(5) as pool:
            list(pool.map(get, json.loads((tmp/"files").read_bytes())))
    if not verified():
        raise ValueError("MLX source checksum mismatch")


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory",type=Path)
    args=parser.parse_args()
    root=args.directory.resolve()
    source_files(root/"source")
    for name in FILES:
        model_file(root/"weights",name)
        if name.endswith(".pth"):
            convert(root/"weights",name)
    print("模型目录",root/"weights","源码目录",root/"source",flush=True)


if __name__=="__main__":
    main()
