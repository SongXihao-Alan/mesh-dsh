# Mesh DSH

**Use one personal AI agent across your own computers.** Start a conversation on one machine, let a trusted device read its local files, then open the same conversation elsewhere. Paired devices can share the agent’s name, personality, work preferences and long-term memory. The executing machine runs DeepSeek Harness and calls the model you chose.

[Shared Agent project and Harness plugin](https://github.com/SongXihao-Alan/mesh-shared-agent) · [Get the desktop app](https://github.com/SongXihao-Alan/mesh-shared-agent/releases/tag/v0.1.0) · [Shared agent guide and screenshot (中文)](docs/shared-agent/README.md) · [简体中文](README.zh-CN.md)

In the desktop acceptance run, one device requested a CSV total, a second computed **12 + 25 = 37** after receiving permission, and a third resumed the conversation after a restart. Three independent clients ran on one physical Mac. Private devices need a reachable network path for synchronization. [Multi-device test](tools/acceptance.mjs) · [Test record](docs/TEST_PLAN.md)

## Public AI video plaza

**Hand off an AI video job when you need your Mac back.** Mesh DSH lets someone post a text-to-video request, another person generate it on their Apple silicon Mac, and a compatible worker finish from the last saved step. The publisher can preview the result, accept it or send it back. The public trial is free.

[Try the plaza](https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/) · [Download the desktop app](https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/#download) · [简体中文](README.zh-CN.md)

![Red sailboat crossing a lake. Preview from the MP4 produced in the handoff test.](docs/evidence/wan-resume/handoff-preview.gif)

### What happened in a real run?

In the 0.6.2 acceptance test, worker A completed step **3 of 16** and returned an **11,160,807-byte** checkpoint. Worker B loaded it **16.8 seconds** after A requested its computer back, continued at **step 4**, and delivered the sailboat clip above. The publisher played the MP4 and accepted it. This test ran three independent identities on **one physical Mac**, over local connections. Handoff latency on two home networks is still an open measurement. [Download the original MP4](docs/evidence/wan-resume/trial-0.6.2.mp4) · [Test record](docs/TEST_PLAN.md)

## Try one order

1. **Publish.** Install the app, open the plaza and choose the option to post from the client. Give the job a public title and a private generation prompt. Choose a public order, or restrict it to trusted devices you have paired.
2. **Generate.** On an Apple silicon Mac, prepare the video model in the worker settings, open the available orders list and claim one. Public orders do not require a pairing code. Model setup downloads about 18 GB. Allow about 45 GB of free disk space for setup.
3. **Hand off.** Choose **收回本机算力** on the running worker. Leave the app open while it finishes the current step and transfers the checkpoint back to the publisher. Another eligible worker with the matching model can take over.
4. **Review.** In **我发布的**, preview or save the MP4 and accept it, or return it for another attempt.

| What runs where | Current support |
| --- | --- |
| Publish, follow an order, review an MP4 | Apple silicon Mac (macOS 14+) or Windows x64 client. The Windows build was cross-compiled and its archive checked. A physical Windows installation is still unverified. |
| Generate and resume | The pinned Wan2.1 T2V 1.3B pipeline on Apple silicon. The trial produces 832 × 480, 33 frames at 16 fps, in 16 sampling steps. |
| Public directory | The website hosts public titles, status and installer downloads. The publisher must be online and directly reachable for claiming, handoff and delivery. Two networks that both block inbound connections can prevent a transfer. |
| Private data | Device-authenticated TLS in transit. The order ledger, committed checkpoints, results and queued retries use AES-256-GCM on disk. A worker can read the prompt and working files during generation. Choose trusted workers for sensitive material. |

The macOS installer has no Apple notarization. The Windows installer has no Authenticode signature. Organization policies may block installation. Compare the installer's SHA-256 with the value on the download page. [Release digests](plaza/release.json)

## Why use it?

A creator can borrow a Mac for part of a job, return it to its owner, and keep the completed sampling steps. A publisher can see who currently holds the job and accept the actual deliverable. Those two features work together in the same desktop workflow.

For comparison, Vast.ai documents renting instances and resuming workloads after interruptions, while Diffusers exposes a Wan inference pipeline for developers. Mesh DSH packages checkpoint transfer, reassignment and publisher review for **this specific video pipeline**. A different model, a paid GPU rental service or a longer video needs a separate evaluation. [Vast.ai instance FAQ](https://github.com/vast-ai/docs/blob/main/guides/reference/faq/instances.mdx) · [Diffusers Wan pipeline](https://huggingface.co/docs/diffusers/api/pipelines/wan)

An abrupt power loss can discard work since the last transferred checkpoint. There is no payment or payout flow. The wider desktop app also has private, paired-device agents with persistent memory, preferences and tool permissions. [Personal agent guide in Chinese](README.zh-CN.md)

## Source map

| Files | Where to start |
| --- | --- |
| [Desktop app](cmd/mesh) | Go service, local browser UI and device identity. The [order API](cmd/mesh/market_api.go), [worker execution](cmd/mesh/market_exec.go) and [checkpoint checks](cmd/mesh/market_checkpoint.go) cover the order lifecycle. |
| [Video runner](tools/verify_wan_resume.py) | Sampling state saved to safetensors, restoration and encoding. [Model setup](tools/prepare_market_video.py) pins upstream files. |
| [Public plaza](plaza) | [Web page](plaza/index.html) and [directory service](plaza/worker.mjs). Signing keys stay on publisher devices. |
| [Platform packaging](tools/package.py) | Mac app bundle and [Windows installer](cmd/setup). |
| [Multi-client acceptance test](tools/market_acceptance.mjs) | Races two claimants, checks late submissions, delivery, review and private orders. Optional model settings enable actual GPU handoff. |
| [Agent skill](skills/mesh-video-plaza/SKILL.md) | A portable, read-only skill for finding public jobs. An HTTP-enabled agent can read the live directory without an account. [Install for Codex, Claude Code, Hermes, or Mesh DSH](CONTRIBUTING.md#use-the-public-directory-from-an-agent). |
| [Design documents](docs/README.md) | Architecture and implementation plans. The [dated test record](docs/TEST_PLAN.md) identifies what shipped. |

## Build, test and contribute

Use Go 1.26+ and Node.js 24. From the repository root:

```sh
go test -race ./...
go vet ./...
node plaza/build.mjs && node --test plaza/worker.test.mjs
```

To build the two desktop installers, run `python3 tools/package.py` on macOS with the Xcode Command Line Tools, Python and Go installed. The script downloads and verifies the pinned DSH runtime. Installers are published separately from the source tree.

The most useful field report right now is a handoff between **two physical Macs**. Report the device models, network types, last saved step, resumed step, elapsed time and whether the publisher played the MP4. The repository includes a [handoff report form](.github/ISSUE_TEMPLATE/handoff.yml) and [instructions for repeating the test](CONTRIBUTING.md).

Original project source is licensed under [Apache-2.0](LICENSE). Third-party runtimes, dependencies and model weights retain their own licenses. [Notices](NOTICE)
