"""Upload only project release bytes whose SHA-256 is pinned in the deployed Site."""
import hashlib
import argparse
import json
from pathlib import Path
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen
from concurrent.futures import ThreadPoolExecutor

def upload(origin, file):
    data = file.read_bytes()
    base = origin + "/distribution/" + hashlib.sha256(data).hexdigest() + "/"
    def put(item):
        index, body = item
        url = base + str(index)
        try:
            with urlopen(Request(url, method="HEAD"), timeout=12):
                return
        except (HTTPError, URLError, TimeoutError, ConnectionError):
            pass
        req = Request(url, data=body, method="PUT")
        for attempt in range(5):
            try:
                with urlopen(req, timeout=120) as response:
                    if response.read() != b"ok":
                        raise ValueError("Unexpected release receipt")
                return
            except (HTTPError, URLError, TimeoutError, ConnectionError) as error:
                if isinstance(error, HTTPError) and error.code < 500 and error.code != 429:
                    raise
                if attempt == 4:
                    raise
                time.sleep(2 ** attempt)
    chunk = 4 << 20
    with ThreadPoolExecutor(4) as pool:
        list(pool.map(put, ((i // chunk, data[i:i + chunk]) for i in range(0, len(data), chunk))))
    put(("complete", b""))
    print(file.name, hashlib.sha256(data).hexdigest(), flush=True)

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("origin")
    parser.add_argument("--community-only", action="store_true")
    args = parser.parse_args()
    release = Path(__file__).resolve().parents[1] / "release"
    origin = args.origin.rstrip("/")
    if not args.community_only:
        upload(origin,release.parent / "docs/evidence/wan-resume/resumed.mp4")
        for name in ("Mesh-DSH-macOS-arm64.pkg", "Mesh-DSH-Windows-x64-Setup.exe"):
            upload(origin, release / name)
    manifest = release.parent / "plaza/community.json"
    if args.community_only or manifest.is_file():
        for entry in json.loads(manifest.read_text()):
            upload(origin, release / entry["name"])
