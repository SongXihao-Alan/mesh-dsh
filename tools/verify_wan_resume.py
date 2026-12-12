"""Single-job handoff experiment for Wan2.1 T2V 1.3B and Apple's MLX example.

Use --help for each phase. The matching MLX example, weights and test artifacts
live outside the application. A receiver needs only its model, runtime and the
received safetensors checkpoint. No source process or private profile is reused.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import sys
import time

MODEL = "Wan-AI/Wan2.1-T2V-1.3B"
REV = "796f5b53cab69a3d48a44233ce21aae889e94a08"
SOURCE_HASH = "c8115c5035d188eccfcbea8b7169161d11292185726d71fe0ebb0c35e3fca60e"
FILES = {
    "diffusion_pytorch_model.safetensors": "96b6b242ca1c2f24e9d02cd6596066fab6d310e2d7538f33ae267cb18d957e8f",
    "Wan2.1_VAE.pth": "38071ab59bd94681c686fa51d75a1968f64e470262043be31f7a094e442fd981",
    "models_t5_umt5-xxl-enc-bf16.pth": "7cace0da2b446bbbbc57d031ab6cf163a3d59b366da94e5afe36745b746fd81d",
    "google/umt5-xxl/tokenizer.json": "6e197b4d3dbd71da14b4eb255f4fa91c9c1f2068b20a2de2472967ca3d22602b",
}
FORMAT = "mesh-wan-unipc-test-v1"


def event(kind, **values):
    print(json.dumps(dict(event=kind, time=time.time(), pid=os.getpid(), **values)), flush=True)


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        while block := stream.read(8 << 20):
            h.update(block)
    return h.hexdigest()


def convert(weights, name):
    import torch
    from safetensors.torch import save_file

    src = weights / name
    if digest(src) != FILES[name]:
        raise ValueError(f"Incorrect released weights: {name}")
    data = torch.load(src, weights_only=True, mmap=True, map_location="cpu")
    dest = src.with_suffix(".safetensors")
    tmp = dest.with_suffix(".partial")
    save_file(data, str(tmp), metadata={"original_sha256": FILES[name]})
    tmp.replace(dest)
    event("weights_converted", name=name, tensors=len(data))


def read_converted(mx, weights, name):
    tensors, meta = mx.load((weights / name).with_suffix(".safetensors"), return_metadata=True)
    if meta.get("original_sha256") != FILES[name]:
        raise ValueError("Converted weights do not match model identity")
    return tensors


def prepare(mx, args):
    from wan.t5 import create_umt5_xxl_encoder
    from wan.tokenizers import T5Tokenizer

    tokenizer_path = "google/umt5-xxl/tokenizer.json"
    if digest(args.weights / tokenizer_path) != FILES[tokenizer_path]:
        raise ValueError("Tokenizer identity mismatch")
    tok = T5Tokenizer(str(args.weights / tokenizer_path))
    encoder = create_umt5_xxl_encoder()
    weights = read_converted(mx, args.weights, "models_t5_umt5-xxl-enc-bf16.pth")
    encoder.load_weights(list(encoder.sanitize(weights).items()), strict=True)
    encoder.eval()
    encoded = {}
    for key, text in [("positive", args.prompt), ("negative", "")]:
        tokens = tok(text)
        value = encoder(tokens["input_ids"], mask=tokens["attention_mask"])
        length = int(tokens["attention_mask"].sum().item())
        encoded[key] = value[0, :length].astype(mx.bfloat16)
        mx.eval(encoded[key])
    mx.save_safetensors(args.condition, encoded, metadata={"prompt": args.prompt, "model": MODEL})
    event("prompt_encoded", tokens=int(encoded["positive"].shape[0]))


def checkpoint(mx, path, job, runtime, sampler, latent, ctx):
    started = time.monotonic()
    arrays = dict(ctx, latent=latent, last_sample=sampler.last_sample)
    for i, (output, t) in enumerate(zip(sampler.model_outputs, sampler.timestep_list)):
        if output is not None:
            arrays[f"history_{i}"] = output
            arrays[f"time_{i}"] = t
    state = dict(
        format=FORMAT,
        model=MODEL,
        runtime=runtime,
        job=job,
        steps_done=sampler.step_index,
        lower_order_nums=sampler.lower_order_nums,
        this_order=sampler.this_order,
    )
    tmp = path.with_suffix(".partial")
    with tmp.open("wb") as stream:
        mx.save_safetensors(stream, arrays, metadata={"state": json.dumps(state)})
        stream.flush()
        os.fsync(stream.fileno())
    tmp.replace(path)
    event(
        "checkpoint",
        steps_done=sampler.step_index,
        size=path.stat().st_size,
        save_seconds=time.monotonic() - started,
        sha256=digest(path),
    )


def check_market_checkpoint(path, prompt):
    """Bound peer-supplied tensor sizes before loading them into Metal."""
    import math
    with path.open("rb") as stream:
        length = int.from_bytes(stream.read(8), "little")
        if not 2 <= length <= 65536:
            raise ValueError("Invalid checkpoint header")
        header = json.loads(stream.read(length))
    state = json.loads(header.pop("__metadata__")["state"])
    job = state["job"]
    step = state["steps_done"]
    if (job != dict(width=832, height=480, frames=33, steps=16, seed=73,
                    shift=5.0, guidance=5.0, prompt=prompt)
            or type(step) is not int or not 1 <= step < 16
            or state["lower_order_nums"] != min(step, 2) or state["this_order"] != min(step, 2)):
        raise ValueError("Checkpoint does not match the order")
    history = [1] if step == 1 else [0, 1]
    keys = {"latent", "last_sample", "positive", "negative"}
    keys.update(f"{kind}_{i}" for i in history for kind in ("time", "history"))
    if set(header) != keys:
        raise ValueError("Invalid checkpoint tensor list")
    regions = []
    for key, tensor in header.items():
        shape, dtype = tensor["shape"], tensor["dtype"]
        if key in ("positive", "negative"):
            valid = len(shape)==2 and 1 <= shape[0] <= 512 and shape[1]==4096 and dtype=="BF16"
        elif key.startswith("time_"):
            valid = shape==[] and dtype=="I32"
        else:
            valid = shape==[9,60,104,16] and dtype in ("BF16","F32")
        if not valid or not all(type(x) is int for x in shape):
            raise ValueError("Invalid checkpoint tensor dimensions")
        start, end = tensor["data_offsets"]
        if start < 0 or end-start != math.prod(shape) * (2 if dtype=="BF16" else 4):
            raise ValueError("Invalid checkpoint buffer length")
        regions.append((start,end))
    cursor = 0
    for start,end in sorted(regions):
        if start != cursor:
            raise ValueError("Invalid checkpoint buffer layout")
        cursor=end
    if 8+length+cursor!=path.stat().st_size:
        raise ValueError("Truncated checkpoint")


def restore(mx, args, runtime):
    from wan.sampler import FlowUniPCMultistepScheduler

    if digest(args.checkpoint) != args.sha256:
        raise ValueError("Received checkpoint SHA-256 mismatch")
    if args.market_prompt is not None:
        check_market_checkpoint(args.checkpoint, args.market_prompt)
    arrays, meta = mx.load(args.checkpoint, return_metadata=True)
    state = json.loads(meta["state"])
    if (state["format"], state["model"], state["runtime"]) != (FORMAT, MODEL, runtime):
        raise ValueError("Incompatible model or runtime")
    job = state["job"]
    completed = state["steps_done"]
    if not 0 < completed < job["steps"]:
        raise ValueError("Invalid checkpoint step")
    sampler = FlowUniPCMultistepScheduler()
    sampler.set_timesteps(job["steps"], shift=job["shift"])
    sampler._step_index = completed
    sampler.last_sample = arrays["last_sample"]
    sampler.lower_order_nums = state["lower_order_nums"]
    sampler.this_order = state["this_order"]
    for i in range(sampler.solver_order):
        sampler.model_outputs[i] = arrays.get(f"history_{i}")
        sampler.timestep_list[i] = arrays.get(f"time_{i}")
    ctx = {k: arrays[k] for k in ("positive", "negative")}
    return job, completed, sampler, arrays["latent"], ctx


def inference(mx, args, runtime):
    import numpy as np
    from wan.sampler import FlowUniPCMultistepScheduler
    from wan.utils import load_dit
    from wan.vae import WanVAE

    if args.mode == "resume":
        job, completed, sampler, latent, ctx = restore(mx, args, runtime)
    else:
        ctx, meta = mx.load(args.condition, return_metadata=True)
        if meta["model"] != MODEL:
            raise ValueError("Prompt model mismatch")
        if (
            min(args.width, args.height, args.frames) <= 0
            or args.width % 16
            or args.height % 16
            or args.frames % 4 != 1
            or args.steps < 2
        ):
            raise ValueError("Use multiples of 16 pixels and 4n+1 frames")
        job = dict(
            width=args.width,
            height=args.height,
            frames=args.frames,
            steps=args.steps,
            shift=5.0,
            guidance=5.0,
            seed=args.seed,
            prompt=meta["prompt"],
        )
        completed = 0
        sampler = FlowUniPCMultistepScheduler()
        sampler.set_timesteps(job["steps"], shift=job["shift"])
        shape = ((job["frames"] - 1) // 4 + 1, job["height"] // 8, job["width"] // 8, 16)
        mx.random.seed(job["seed"])
        latent = mx.random.normal(shape).astype(mx.bfloat16)
    dit = args.weights / "diffusion_pytorch_model.safetensors"
    if digest(dit) != FILES[dit.name]:
        raise ValueError("Denoiser weights mismatch")
    flow = load_dit("t2v-1.3B", checkpoint=str(dit))
    flow.set_dtype(mx.bfloat16)
    flow.eval()
    mx.eval(flow.parameters())
    denoise = mx.compile(flow.__call__, inputs=[flow.state])
    padded = {k: mx.pad(v, [(0, 512 - v.shape[0]), (0, 0)]) for k, v in ctx.items()}
    event(
        "worker_ready",
        completed=completed,
        first_step=completed + 1,
        job=job,
        runtime=runtime,
        device=mx.device_info().get("device_name"),
    )
    for i in range(completed, job["steps"]):
        event("step_started", step=i + 1)
        timestep = sampler.timesteps[i]
        t = timestep.reshape(1).astype(mx.float32)
        positive, _ = denoise(latent, t=t, context=padded["positive"])
        negative, _ = denoise(latent, t=t, context=padded["negative"])
        pred = negative + job["guidance"] * (positive - negative)
        latent = sampler.step(pred, timestep, latent)
        # Complete all work for this step before reporting it as recoverable.
        history = [value for value in sampler.model_outputs if value is not None]
        mx.eval(latent, sampler.last_sample, *history)
        event("step", completed=i + 1)
        if args.stop_file and args.stop_file.exists() and i + 1 < job["steps"]:
            destination = args.save_to if args.mode == "resume" else args.checkpoint
            checkpoint(mx, destination, job, runtime, sampler, latent, ctx)
            return
    # The benchmark records the uncompressed pixels as well as the final latent.
    if not bool(mx.all(mx.isfinite(latent)).item()):
        raise ValueError("Nonfinite final latent")
    np.save(
        args.output.with_suffix(".latent.npy"),
        np.array(latent.astype(mx.float32)),
        allow_pickle=False,
    )
    del denoise, flow, sampler
    mx.clear_cache()
    vae = WanVAE()
    values = read_converted(mx, args.weights, "Wan2.1_VAE.pth")
    # Every learned tensor must match. The two normalization constants are
    # defined by the pinned VAE implementation rather than its weight file.
    values = vae.sanitize(values)
    vae.load_weights(list(dict(values, mean=vae.mean, std=vae.std).items()), strict=True)
    vae.eval()
    decoded = vae.decode(latent.astype(mx.float32))
    if not bool(mx.all(mx.isfinite(decoded)).item()):
        raise ValueError("Nonfinite decoded frames")
    frames = np.array(mx.round(mx.clip((decoded + 1) * 127.5, 0, 255)).astype(mx.uint8))
    if frames.shape != (job["frames"], job["height"], job["width"], 3) or np.std(frames) < 1:
        raise ValueError(f"Invalid decoded video: {frames.shape}")
    np.save(args.output, frames, allow_pickle=False)
    event(
        "video", shape=list(frames.shape), pixel_sha256=hashlib.sha256(frames.tobytes()).hexdigest()
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--weights", required=True, type=Path)
    parser.add_argument(
        "--source", type=Path, help="Directory containing the pinned upstream wan/ package"
    )
    subs = parser.add_subparsers(dest="mode", required=True)
    cv = subs.add_parser("convert")
    cv.add_argument("name", choices=["Wan2.1_VAE.pth", "models_t5_umt5-xxl-enc-bf16.pth"])
    prep = subs.add_parser("prepare")
    input_prompt = prep.add_mutually_exclusive_group(required=True)
    input_prompt.add_argument("--prompt")
    input_prompt.add_argument("--prompt-stdin", action="store_true")
    prep.add_argument("--condition", type=Path, required=True)
    start = subs.add_parser("start")
    start.add_argument("--condition", required=True, type=Path)
    start.add_argument("--width", default=832, type=int)
    start.add_argument("--height", default=480, type=int)
    start.add_argument("--frames", default=33, type=int)
    start.add_argument("--steps", default=16, type=int)
    start.add_argument("--seed", default=73, type=int)
    start.add_argument("--stop-file", type=Path)
    start.add_argument("--checkpoint", type=Path)
    resume = subs.add_parser("resume")
    resume.add_argument("--checkpoint", required=True, type=Path)
    resume.add_argument("--sha256", required=True)
    resume.add_argument("--stop-file", type=Path)
    resume.add_argument("--save-to", type=Path)
    resume.add_argument("--market-prompt")
    resume.add_argument("--market-prompt-stdin", action="store_true")
    encode = subs.add_parser("encode")
    encode.add_argument("--frames", type=Path, required=True)
    encode.add_argument("--output", type=Path, required=True)
    for sub in (start, resume):
        sub.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if getattr(args, "prompt_stdin", False):
        args.prompt = sys.stdin.buffer.read(4097).decode("utf-8")
    if getattr(args, "market_prompt_stdin", False):
        args.market_prompt = sys.stdin.buffer.read(4097).decode("utf-8")
    if args.mode == "encode":
        import subprocess
        import numpy as np
        from imageio_ffmpeg import get_ffmpeg_exe
        video = np.load(args.frames, allow_pickle=False)
        if video.dtype != np.uint8 or video.shape != (33,480,832,3):
            raise ValueError("Invalid generated frames")
        if os.environ.get("MESH_ISOLATED_ENCODE") == "1":
            import av
            with av.open(str(args.output), "w", format="mp4", options={"movflags":"+faststart"}) as container:
                stream = container.add_stream("libx264", rate=16)
                stream.codec_context.thread_count = 1
                stream.width, stream.height = 832, 480
                stream.pix_fmt = "yuv420p"
                stream.options = {"crf":"18"}
                for pixels in video:
                    frame = av.VideoFrame.from_ndarray(pixels, format="rgb24")
                    for packet in stream.encode(frame):
                        container.mux(packet)
                for packet in stream.encode():
                    container.mux(packet)
            return
        subprocess.run([get_ffmpeg_exe(), "-loglevel", "error", "-y", "-f", "rawvideo",
                        "-s", "832x480", "-r", "16", "-pix_fmt", "rgb24", "-i", "pipe:0",
                        "-an", "-c:v", "libx264", "-crf", "18", "-pix_fmt", "yuv420p",
                        "-movflags", "+faststart", str(args.output)], input=video.tobytes(), check=True)
        return
    if args.mode=="resume" and args.stop_file and not args.save_to:
        parser.error("--stop-file requires --save-to when resuming")
    if args.mode == "convert":
        convert(args.weights, args.name)
        return
    if args.source is None:
        parser.error("provide --source pointing to MLX video/wan2.1")
    if args.mode == "start" and args.stop_file and not args.checkpoint:
        parser.error("--stop-file requires --checkpoint")
    h = hashlib.sha256()
    for file in sorted((args.source / "wan").glob("*.py")):
        h.update(file.name.encode() + b"\0" + file.read_bytes())
    if h.hexdigest() != SOURCE_HASH:
        raise ValueError(f"Use the MLX example at revision {REV}")
    # Load only the verified package; never add its parent to the module search path.
    import importlib.util
    package = (args.source / "wan").resolve()
    spec = importlib.util.spec_from_file_location("wan", package / "__init__.py",
                                                  submodule_search_locations=[str(package)])
    module = importlib.util.module_from_spec(spec)
    sys.modules["wan"] = module
    spec.loader.exec_module(module)
    import mlx.core as mx
    from importlib.metadata import version

    runtime = {"upstream": REV, "mlx": version("mlx"), "format": "bf16-dit-unipc-v1"}
    mx.set_cache_limit(256 << 20)
    if args.mode == "prepare":
        prepare(mx, args)
    else:
        inference(mx, args, runtime)


if __name__ == "__main__":
    main()
