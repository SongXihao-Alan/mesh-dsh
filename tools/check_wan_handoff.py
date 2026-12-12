"""Run a real Wan video job through two isolated local Mesh peers and a continuous control.

Run verify_wan_resume.py's convert and prepare commands first. Use the same MLX
Python for this test. imageio-ffmpeg encodes the preview after pixel comparison.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
from contextlib import ExitStack
from urllib.request import Request, ProxyHandler, build_opener

import numpy as np

WORKER = Path(__file__).with_name("verify_wan_resume.py").resolve()
LOCAL = build_opener(ProxyHandler({}))


def until(check, timeout=75):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = check()
        if result:
            return result
        time.sleep(0.05)
    raise TimeoutError("Local Mesh peer timed out")


def stop(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


class LinkBudget:
    """Share one 1 Mbit/s budget across both directions and all TLS connections."""

    bits_per_second = 1_000_000

    def __init__(self):
        self.lock = threading.Lock()
        self.next_send = 0
        self.bytes = 0

    def forward(self, source, destination):
        try:
            while packet := source.recv(16_384):
                with self.lock:
                    self.next_send = (
                        max(time.monotonic(), self.next_send)
                        + 8 * len(packet) / self.bits_per_second
                    )
                    delay = self.next_send - time.monotonic()
                    self.bytes += len(packet)
                time.sleep(max(0, delay))
                destination.sendall(packet)
        except OSError:
            pass  # The native peers also close idle connections.
        finally:
            try:
                destination.shutdown(socket.SHUT_WR)
            except OSError:
                pass


def limited_endpoint(budget, stack):
    class Forward(socketserver.BaseRequestHandler):
        def handle(self):
            with socket.create_connection(self.server.target, timeout=6) as upstream:
                upstream.settimeout(None)
                other = threading.Thread(
                    target=budget.forward, args=(upstream, self.request), daemon=True
                )
                other.start()
                budget.forward(self.request, upstream)
                other.join()

    server = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Forward)
    server.daemon_threads = True
    stack.callback(server.server_close)
    return server


class Peer:
    def __init__(self, program, root, name, stack, budget=None):
        directory = root / name
        proxy = limited_endpoint(budget, stack) if budget else None
        route = ["--advertise", "127.0.0.1:" + str(proxy.server_address[1])] if proxy else []
        child = subprocess.Popen(
            [
                program,
                "serve",
                "--headless",
                "--data",
                directory,
                "--name",
                name,
                "--listen",
                "127.0.0.1:0",
                *route,
            ],
            stdout=subprocess.DEVNULL,
        )
        stack.callback(stop, child)
        control = directory / "control.json"

        def load():
            if child.poll() is not None:
                raise RuntimeError("Mesh exited before creating its profile")
            if control.exists():
                return json.loads(control.read_text())

        self.control = until(load)
        local = self.call("/state")["Local"]
        self.id = local["ID"]
        if proxy:
            target_port = int(local["Addresses"][1].rsplit(":", 1)[1])
            proxy.target = ("127.0.0.1", target_port)
            threading.Thread(target=proxy.serve_forever, daemon=True).start()
            stack.callback(proxy.shutdown)

    def call(self, path, data=None, binary=False):
        if data is not None and not isinstance(data, bytes):
            data = json.dumps(data).encode()
        req = Request(
            self.control["URL"] + path, data=data, headers={"X-Mesh-Token": self.control["Token"]}
        )
        with LOCAL.open(req, timeout=30) as response:
            body = response.read()
        return body if binary else json.loads(body)

    def action(self, op, **fields):
        return self.call("/action?op=" + op, fields)


def pair(a, b):
    a.action("invite")
    b.action("join", Card=a.call("/state")["Invite"])
    until(lambda: (a.call("/state").get("Pending") or {}).get("ID") == b.id)
    a.action("approve", ID=b.id)
    until(lambda: any(p["ID"] == a.id for p in b.call("/state")["Peers"] or []))


def deliver(a, b, source, target, expected):
    begin = time.monotonic()
    item = a.call("/send?to=" + b.id + "&name=progress.safetensors", source.read_bytes())
    item_id = item["ID"]

    def receipt():
        return next(
            (
                x["Receipt"]
                for x in a.call("/state")["Out"] or []
                if x["ID"] == item_id and x["Peer"] == b.id and x["Receipt"]
            ),
            None,
        )

    signed_off = until(receipt, timeout=240)
    incoming = next(x for x in b.call("/state")["In"] if x["ID"] == item_id and x["Peer"] == a.id)
    if (
        item["Digest"] != expected
        or incoming["Digest"] != expected
        or incoming["Receipt"] != signed_off
    ):
        raise ValueError("Mesh transfer receipt or digest mismatch")
    data = b.call("/file?peer=" + a.id + "&id=" + item_id, binary=True)
    if hashlib.sha256(data).hexdigest() != expected:
        raise ValueError("Delivered content differs from checkpoint")
    with target.open("xb") as stream:
        stream.write(data)
        stream.flush()
        os.fsync(stream.fileno())
    return time.monotonic() - begin


def worker(base, args, directory, watcher=None):
    start = time.monotonic()
    process = subprocess.Popen([*base, *args], cwd=directory, text=True, stdout=subprocess.PIPE)
    events = []
    try:
        with process.stdout:
            for line in process.stdout:
                print(line.rstrip(), flush=True)
                record = json.loads(line)
                events.append(record)
                if watcher is not None:
                    watcher(record)
        if process.wait() != 0:
            raise RuntimeError("GPU worker failed")
    finally:
        stop(process)
    return events, time.monotonic() - start


def one(events, name):
    return next(e for e in events if e["event"] == name)


def steps(events):
    return [e["completed"] for e in events if e["event"] == "step"]


def benchmark(args, root):
    from imageio_ffmpeg import get_ffmpeg_exe

    base = [sys.executable, "-B", WORKER, "--weights", args.weights, "--source", args.source]
    a, b, control = [root / n for n in ("sender", "receiver", "control")]
    for folder in (a, b, control):
        folder.mkdir()
    # These are different test users. Do not use the owner's Mesh identity.
    source = a / "progress.safetensors"
    received = b / source.name
    reclaim = a / "reclaim"
    request_time = None

    def request_reclaim(record):
        nonlocal request_time
        if record["event"] == "step_started" and record["step"] == 8:
            request_time = time.monotonic()
            reclaim.touch(exist_ok=False)

    budget = LinkBudget()
    with ExitStack() as stack:
        first = Peer(args.mesh, root, "mesh-a", stack, budget)
        second = Peer(args.mesh, root, "mesh-b", stack, budget)
        pair(first, second)
        send_events, _ = worker(
            base,
            [
                "start",
                "--condition",
                args.condition,
                "--output",
                a / "unused.npy",
                "--stop-file",
                reclaim,
                "--checkpoint",
                source,
            ],
            a,
            request_reclaim,
        )
        released = time.monotonic()
        if (
            steps(send_events) != list(range(1, 9))
            or (a / "unused.npy").exists()
            or request_time is None
        ):
            raise ValueError("Sender did not exit at halfway")
        saved = one(send_events, "checkpoint")
        prior_bytes = budget.bytes
        transfer_time = deliver(first, second, source, received, saved["sha256"])
        delivered = time.monotonic()
        wire_bytes = budget.bytes - prior_bytes
        if wire_bytes < saved["size"] or transfer_time < saved["size"] * 8 / budget.bits_per_second:
            raise ValueError("Transfer bypassed the test link's speed limit")
        print("Received and verified checkpoint", saved["size"], "bytes", flush=True)
    source.unlink()

    first_resumed_step = []

    def watch_receiver(record):
        if record["event"] == "step_started" and record["step"] == 9:
            first_resumed_step.append(time.monotonic())

    resume_events, resume_wall = worker(
        base,
        [
            "resume",
            "--checkpoint",
            received,
            "--sha256",
            saved["sha256"],
            "--output",
            b / "video.npy",
        ],
        b,
        watch_receiver,
    )
    # Verify corruption is detected before any denoising. Keep the good file intact.
    damaged = b / "damaged.safetensors"
    invalid_payload = bytearray(received.read_bytes())
    invalid_payload[-1] ^= 1
    damaged.write_bytes(invalid_payload)
    negative = subprocess.run(
        [
            *base,
            "resume",
            "--checkpoint",
            damaged,
            "--sha256",
            saved["sha256"],
            "--output",
            b / "invalid.npy",
        ],
        cwd=b,
        capture_output=True,
        text=True,
    )
    if negative.returncode == 0 or "checkpoint SHA-256 mismatch" not in negative.stderr:
        raise ValueError("Corruption control failed")
    damaged.unlink()

    control_events, control_wall = worker(
        base, ["start", "--condition", args.condition, "--output", control / "video.npy"], control
    )
    if steps(resume_events) != list(range(9, 17)) or steps(control_events) != list(range(1, 17)):
        raise ValueError("Unexpected computed steps")
    resumed = np.load(b / "video.npy", allow_pickle=False)
    original = np.load(control / "video.npy", allow_pickle=False)
    latent = np.load(b / "video.latent.npy", allow_pickle=False)
    reference_latent = np.load(control / "video.latent.npy", allow_pickle=False)
    if not np.array_equal(resumed, original) or not np.array_equal(latent, reference_latent):
        raise ValueError("Resumed frames or latent differ from uninterrupted reference")
    hashes = [hashlib.sha256(frame.tobytes()).hexdigest() for frame in resumed]
    if len(set(hashes)) != len(hashes):
        raise ValueError("Clip contains identical frames")

    ready = one(resume_events, "worker_ready")
    if ready["pid"] == saved["pid"] or len(first_resumed_step) != 1:
        raise ValueError("Worker process was reused")
    report = dict(
        runtime=ready["runtime"],
        device=ready["device"],
        model="Wan2.1-T2V-1.3B",
        job=ready["job"],
        topology="one Mac, two local Mesh peers over loopback TCP/TLS",
        sender_steps=steps(send_events),
        receiver_steps=steps(resume_events),
        continuous_steps=steps(control_events),
        sender_pid=saved["pid"],
        receiver_pid=ready["pid"],
        checkpoint_bytes=saved["size"],
        test_link_bits_per_second=budget.bits_per_second,
        test_link_bytes_including_protocol=wire_bytes,
        checkpoint_sha256=saved["sha256"],
        mesh_matching_receipts=True,
        damaged_checkpoint_rejected=True,
        pixels_equal=True,
        final_latent_equal=True,
        frame_count=len(hashes),
        unique_frames=len(set(hashes)),
        frames_per_second=16,
        final_latent_sha256=hashlib.sha256(latent.tobytes()).hexdigest(),
        continuous_pixel_sha256=one(control_events, "video")["pixel_sha256"],
        resumed_pixel_sha256=one(resume_events, "video")["pixel_sha256"],
        frame_sha256=hashes,
        seconds=dict(
            write_checkpoint=saved["save_seconds"],
            request_to_sender_exit=released - request_time,
            mesh_send_to_verified_copy=transfer_time,
            request_to_verified_copy=delivered - request_time,
            request_to_receiver_step_9=first_resumed_step[0] - request_time,
            receiver_start_to_video=resume_wall,
            continuous_start_to_video=control_wall,
        ),
    )
    _, height, width, _ = resumed.shape
    args.output.mkdir(parents=True)
    subprocess.run(
        [
            get_ffmpeg_exe(),
            "-hide_banner",
            "-loglevel",
            "error",
            "-f",
            "rawvideo",
            "-s",
            f"{width}x{height}",
            "-r",
            "16",
            "-pix_fmt",
            "rgb24",
            "-i",
            "pipe:0",
            "-an",
            "-c:v",
            "libx264",
            "-crf",
            "18",
            "-pix_fmt",
            "yuv420p",
            "-movflags",
            "+faststart",
            str(args.output / "resumed.mp4"),
        ],
        input=resumed.tobytes(),
        check=True,
    )
    (args.output / "result.json").write_text(
        json.dumps(report, indent=2, ensure_ascii=False) + "\n"
    )
    print(json.dumps(report["seconds"]), flush=True)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    for arg in ("weights", "source", "mesh", "condition", "output"):
        p.add_argument("--" + arg, type=lambda v: Path(v).resolve(), required=True)
    args = p.parse_args()
    if args.output.exists():
        p.error("--output must name a new result directory")
    with tempfile.TemporaryDirectory(prefix="wan-handoff-") as directory:
        benchmark(args, Path(directory))


if __name__ == "__main__":
    main()
