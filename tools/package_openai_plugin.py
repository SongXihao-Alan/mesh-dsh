"""Build the skills-only ZIP accepted by the OpenAI Plugins dashboard."""
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo


ROOT = Path(__file__).resolve().parents[1]


def main():
    skills = ROOT / "skills"
    manifest = json.loads((skills / ".codex-plugin/plugin.json").read_text())
    manifest["skills"] = "./skills/"
    files = {
        ".codex-plugin/plugin.json": (json.dumps(manifest, indent=2) + "\n").encode(),
        "skills/mesh-video-plaza/SKILL.md": (skills / "mesh-video-plaza/SKILL.md").read_bytes(),
        "assets/mesh.png": (skills / "assets/mesh.png").read_bytes(),
        "LICENSE": (ROOT / "LICENSE").read_bytes(),
        "NOTICE": (ROOT / "NOTICE").read_bytes(),
    }
    release = ROOT / "release"
    release.mkdir(exist_ok=True)
    output = release / "mesh-video-plaza-openai.zip"
    with TemporaryDirectory(dir=release) as staging:
        temp = Path(staging) / output.name
        with ZipFile(temp, "w") as archive:
            for name, data in files.items():
                info = ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
                info.create_system = 3
                info.external_attr = 0o100644 << 16
                archive.writestr(info, data, compress_type=ZIP_DEFLATED)
        temp.replace(output)
    print(output)


if __name__ == "__main__":
    main()
