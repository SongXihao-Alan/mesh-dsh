"""Build the two desktop application archives from a Mac with Go and Apple's codesign."""
import hashlib
import os
import plistlib
import shutil
import struct
import subprocess
import tempfile
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile

PROJECT = Path(__file__).resolve().parents[1]
OUTPUT = Path(os.environ.get("MESH_RELEASE_DIR", PROJECT / "release"))
GO = os.environ.get("GO", "go")


def build(system, arch, target, package="./cmd/mesh", extra=""):
    link_flags = "-s -w -H=windowsgui" if system == "windows" else "-s -w"
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0", GOTOOLCHAIN="local")
    subprocess.run(
        [GO, "build", "-trimpath", f"-ldflags={link_flags} {extra}", "-o", str(target), package],
        cwd=PROJECT, env=env, check=True,
    )


def archive(stage, destination):
    OUTPUT.mkdir(exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=destination.parent, delete=False) as tmp:
        name = Path(tmp.name)
    try:
        with ZipFile(name, "w", ZIP_DEFLATED) as out:
            for file in sorted(stage.rglob("*")):
                if file.is_file():
                    out.write(file, file.relative_to(stage))
        with ZipFile(name) as out:
            if out.testzip() is not None:
                raise ValueError("Invalid release archive")
        name.chmod(0o644)
        name.replace(destination)
    finally:
        name.unlink(missing_ok=True)


RUNTIME_VERSION = "0.2.2rc2"
WHEELS = {
    "macosx_14_0_arm64": ("27/3c/3af58301dc7a71e5deb7807fa7f084c82609feca777ee0c3696ce80f27f1", "76ac8fe84e6999e14a2229e20cbcaa819dc22b5bfaa40abb0fe810db8a31abc7"),
    "win_amd64": ("4e/87/cc1080f32f3835637d93d265ff94d2b24a1ec6b96780894a7e7eeb0a0b5a", "a791af95a97be205a73354c6819e95b5fe2ff40a57ef8a78d53c188ee33e9aea"),
}


def install_runtime(tag, destination, temporary):
    remote, expected = WHEELS[tag]
    name = f"deepseek_harness_runtime_bin-{RUNTIME_VERSION}-py3-none-{tag}.whl"
    cache = os.environ.get("MESH_WHEELS")
    wheel = Path(cache, name) if cache else temporary / name
    if not cache:
        subprocess.run(["curl", "-fLsS", "--retry", "2",
                        f"https://files.pythonhosted.org/packages/{remote}/{name}",
                        "-o", str(wheel)], check=True)
    if hashlib.sha256(wheel.read_bytes()).hexdigest() != expected:
        raise ValueError(f"DSH wheel digest mismatch for {tag}")
    with ZipFile(wheel) as source:
        for entry in source.infolist():
            if entry.is_dir():
                continue
            path = entry.filename
            if path.startswith("deepseek_harness_runtime/runtime/"):
                relative = Path("runtime", path.split("/runtime/", 1)[1])
            elif ".dist-info/licenses/" in path:
                relative = Path("DSH-Licenses", Path(path).name)
            else:
                continue
            file = destination / relative
            file.parent.mkdir(parents=True, exist_ok=True)
            with source.open(entry) as reader, file.open("wb") as writer:
                shutil.copyfileobj(reader, writer)
            if file.name.startswith("deepseek-harness-sdk-runtime-"):
                file.chmod(0o755)


def licenses(target, go_root, system, arch):
    shutil.copyfile(PROJECT / "LICENSE", target / "Mesh-DSH-LICENSE.txt")
    shutil.copyfile(PROJECT / "NOTICE", target / "Mesh-DSH-NOTICE.txt")
    shutil.copyfile(go_root / "LICENSE", target / "Go-LICENSE.txt")
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0")
    template = "{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}"
    modules = subprocess.check_output(
        [GO, "list", "-deps", "-f", template, "./cmd/mesh"], cwd=PROJECT, text=True, env=env
    )
    directory = target / "Go-Licenses"
    directory.mkdir(exist_ok=True)
    for row in sorted(set(modules.splitlines())):
        module, _, source = row.partition(" ")
        if source:
            files = [p for p in Path(source).iterdir() if p.is_file()
                     and p.name.lower().startswith(("license", "copying", "notice"))]
            if not files:
                raise ValueError(f"Missing bundled license for {module}")
            for file in files:
                name = module.replace("/", "-") + "-" + file.name + ".txt"
                shutil.copyfile(file, directory / name)


def application_icons(tmp):
    source = PROJECT / "cmd" / "mesh" / "brand.png"
    mac_chunks = []
    for tag, size in [(b"ic07", 128), (b"ic08", 256), (b"ic09", 512), (b"ic10", 1024)]:
        path = source
        if size != 1024:
            path = tmp / f"icon-{size}.png"
            subprocess.run(["sips", "-z", str(size), str(size), str(source), "--out", str(path)],
                           check=True, stdout=subprocess.DEVNULL)
        data = path.read_bytes()
        mac_chunks.append(tag + struct.pack(">I", len(data) + 8) + data)
    payload = b"".join(mac_chunks)
    mac = b"icns" + struct.pack(">I", len(payload) + 8) + payload
    data = (tmp / "icon-256.png").read_bytes()
    win = struct.pack("<HHH", 0, 1, 1) + struct.pack("<BBBBHHII", 0, 0, 0, 0, 1, 32, len(data), 22) + data
    return mac, win


def main():
    go_root = Path(subprocess.check_output([GO, "env", "GOROOT"], text=True).strip())
    with tempfile.TemporaryDirectory() as tmp:
        mac = Path(tmp, "mac")
        bundle = mac / "Mesh DSH.app"
        contents = bundle / "Contents"
        executable = contents / "MacOS" / "mesh"
        executable.parent.mkdir(parents=True)
        resources = contents / "Resources"
        resources.mkdir()
        mac_icon, win_icon = application_icons(Path(tmp))
        (resources / "Mesh.icns").write_bytes(mac_icon)
        install_runtime("macosx_14_0_arm64", resources, Path(tmp))
        video_tools = resources / "video"
        video_tools.mkdir()
        for filename in ("prepare_market_video.py", "verify_wan_resume.py"):
            shutil.copyfile(PROJECT / "tools" / filename, video_tools / filename)
        licenses(resources, go_root, "darwin", "arm64")
        plist = {
            "CFBundleName": "Mesh DSH", "CFBundleDisplayName": "Mesh DSH",
            "CFBundleIconFile": "Mesh.icns", "CFBundleExecutable": "MeshLauncher", "CFBundleIdentifier": "local.meshdsh.inbox",
            "CFBundlePackageType": "APPL", "CFBundleShortVersionString": "0.6.2",
            "CFBundleURLTypes": [{"CFBundleURLName": "local.meshdsh.video", "CFBundleURLSchemes": ["meshdsh"]}],
            "CFBundleVersion": "8", "LSMinimumSystemVersion": "14.0", "LSUIElement": True,
        }
        (contents / "Info.plist").write_bytes(plistlib.dumps(plist))
        build("darwin", "arm64", executable)
        subprocess.run(["xcrun", "clang", "-arch", "arm64", "-mmacosx-version-min=14.0",
                        "-fobjc-arc", "-framework", "Cocoa", str(PROJECT / "tools" / "macos" / "launcher.m"),
                        "-o", str(executable.with_name("MeshLauncher"))], check=True)
        subprocess.run(["codesign", "--force", "--sign", "-", str(executable)], check=True)
        subprocess.run(["codesign", "--force", "--sign", "-", str(bundle)], check=True)
        subprocess.run(["codesign", "--verify", "--strict", str(bundle)], check=True)
        pkg = Path(tmp, "Mesh-DSH-macOS-arm64.pkg")
        subprocess.run(["pkgbuild", "--component", str(bundle), "--install-location", "/Applications",
                        "--identifier", "local.meshdsh.desktop", "--version", "0.6.2", str(pkg)], check=True)

        win = Path(tmp, "win")
        win.mkdir()
        (win / "Mesh.ico").write_bytes(win_icon)
        install_runtime("win_amd64", win, Path(tmp))
        build("windows", "amd64", win / "Mesh DSH.exe")
        licenses(win, go_root, "windows", "amd64")
        payload = Path(tmp, "payload.zip")
        archive(win, payload)
        digest = hashlib.sha256(payload.read_bytes()).hexdigest()
        setup = Path(tmp, "Mesh-DSH-Windows-x64-Setup.exe")
        build("windows", "amd64", setup, "./cmd/setup",
              f"-X main.payloadHash={digest} -X main.payloadSize={payload.stat().st_size}")
        with setup.open("ab") as out, payload.open("rb") as source:
            shutil.copyfileobj(source, out)
        with ZipFile(setup) as installer:
            if installer.testzip() is not None:
                raise ValueError("Invalid installer payload")
        OUTPUT.mkdir(exist_ok=True)
        for result in (pkg, setup):
            staged = OUTPUT / (result.name + ".new")
            try:
                shutil.copyfile(result, staged)
                staged.replace(OUTPUT / result.name)
            finally:
                staged.unlink(missing_ok=True)


if __name__ == "__main__":
    main()
