"""Build the public source and Agent Skill ZIPs from a committed Git tree."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
SOURCE = "Mesh-DSH-0.6.2-source"
SKILL = "mesh-video-plaza"
DEPLOYMENT_FILES = {"plaza/.openai/hosting.json", "plaza/community.json"}


def git(*args):
    return subprocess.check_output(["git", "-C", str(ROOT), *args])


def committed_files():
    for record in git("ls-tree", "-rz", "--full-tree", "HEAD").split(b"\0"):
        if not record:
            continue
        header, path = record.decode("utf-8").split("\t", 1)
        mode, kind, oid = header.split()
        if path in DEPLOYMENT_FILES or path.startswith("release/"):
            continue
        if kind != "blob" or mode not in ("100644", "100755"):
            raise ValueError(f"Expected a regular source file: {path}")
        yield path, oid, int(mode, 8)


def write_archive(path, entries):
    with tempfile.TemporaryDirectory(dir=path.parent) as staging:
        temp = Path(staging) / path.name
        with ZipFile(temp, "w", compression=ZIP_DEFLATED) as archive:
            for name, oid, mode in entries:
                info = ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
                info.create_system = 3
                info.external_attr = mode << 16
                info.compress_type = ZIP_DEFLATED
                archive.writestr(info, git("cat-file", "blob", oid))
        temp.replace(path)


def describe(path, platform):
    body = path.read_bytes()
    part_size = 4 << 20
    parts = []
    for start in range(0, len(body), part_size):
        part = body[start:start + part_size]
        parts.append({"size": len(part), "hash": hashlib.sha256(part).hexdigest()})
    return {"name": path.name, "platform": platform, "parts": parts,
            "size": len(body), "sha256": hashlib.sha256(body).hexdigest()}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, default=ROOT / "release")
    parser.add_argument("--manifest", type=Path, default=ROOT / "plaza" / "community.json")
    args = parser.parse_args()
    args.output.mkdir(exist_ok=True, parents=True)
    files = list(committed_files())
    by_name = {name: (oid, mode) for name, oid, mode in files}
    source_zip = args.output / (SOURCE + ".zip")
    skill_zip = args.output / (SKILL + ".zip")
    write_archive(source_zip, [(SOURCE + "/" + name, oid, mode) for name, oid, mode in files])
    skill = [(SKILL + "/" + name, *by_name[name]) for name in ("LICENSE", "NOTICE")]
    for name in ("SKILL.md", ".claude-plugin/plugin.json"):
        skill.append((SKILL + "/" + name, *by_name["skills/" + SKILL + "/" + name]))
    write_archive(skill_zip, skill)
    skill_release = describe(skill_zip, "skill")
    catalog_oid, _ = by_name[".claude-plugin/marketplace.json"]
    catalog = json.loads(git("cat-file", "blob", catalog_oid))
    entry, = catalog["plugins"]
    entry["source"] = {
        "source": "archive",
        "url": "https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/download/"
               + skill_release["sha256"] + "/" + skill_release["name"],
        "sha256": skill_release["sha256"],
    }
    skill_release["marketplace"] = catalog
    manifest = [describe(source_zip, "source"), skill_release]
    args.manifest.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    for artifact in manifest:
        print(artifact["sha256"], artifact["name"])


if __name__ == "__main__":
    main()
