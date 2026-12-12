# Reproduce a video handoff

The shipped 0.6.2 run used three client identities on one physical Apple silicon Mac. A useful next measurement uses a publisher and two workers on different computers. The publisher can share a computer with one of the workers.

## Try a physical handoff

1. Install the client from the [public downloads](https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/#download). Prepare the same built-in video model on both workers. Leave the publisher online and check that both workers can reach it.
2. Post a short, non-sensitive text prompt. Claim it on worker A and start generation. On worker B, offer video compute during a window that covers the test.
3. On A, choose **收回本机算力** after sampling begins. Time the interval from that click until B loads the checkpoint. Record A's final completed step and B's first resumed step.
4. At the publisher, preview the MP4 and accept it if it plays correctly. Report the number of physical machines, OS versions, chip models, connectivity, transfer time, steps and result. A failure to connect is also a useful result.

Use **Issues → New issue → Report a video handoff**. Public reports can omit network addresses and private prompts. Include the exact visible error and the stage at which it occurred.

## Repeat the local acceptance test

The test program starts a generic discovery node and three independent desktop processes. It creates throwaway data directories. It can exercise discovery, exclusive claiming, stale submissions, confidential orders and review without downloading the model. It uses the example MP4 as the delivery fixture in this mode.

```sh
node tools/market_acceptance.mjs "/Applications/Mesh DSH.app/Contents/MacOS/mesh"
```

To add real GPU generation, set `MARKET_WAN_PYTHON`, `MARKET_WAN_WEIGHTS` and `MARKET_WAN_SOURCE` to the interpreter, weights directory and MLX example source prepared by the app. Set `MARKET_VIDEO_EVIDENCE` to an output MP4 path if you want to keep the result. The acceptance script checks the saved and resumed sampling steps before accepting the file.

## Use the public directory from an agent

The [plaza skill](skills/mesh-video-plaza/SKILL.md) describes one anonymous HTTP GET. You can also [download the standalone skill ZIP](https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/skill.zip). Try asking “Are there any public video jobs I can take?” A host with HTTP access can look up titles and status. The desktop app handles claiming and approval. You can independently check the same data:

```sh
curl --fail --silent --show-error https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/api/orders
```

To install manually, copy the entire `skills/mesh-video-plaza` folder to the skill directory for your host. For a project, Codex reads `.agents/skills/` and Claude Code reads `.claude/skills/`. Hermes supports a local `~/.hermes/skills/` directory. In Mesh DSH, import the single `SKILL.md` in the personal agent's extension settings. A host without a working HTTP tool can still point you to the website. These are manual installation paths; official directory listings and end-to-end tests inside each external host are separate.

**Claude Code community marketplace.** Add the project's public catalog and install its skill:

```sh
claude plugin marketplace add https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/marketplace.json
claude plugin install mesh-video-plaza@mesh-dsh-tools
```

You can also add a checkout or the extracted [source ZIP](https://mesh-dsh-video-plaza.wiryguppy4100.chatgpt.site/source.zip) with `claude plugin marketplace add "$PWD"`. In a new session the skill appears as `/mesh-video-plaza:mesh-video-plaza`. On 2026-12-12, an isolated Claude Code installation validated the local marketplace manifest, installed the plugin and advertised that command. The local Codex skill list and the installed Hermes skill catalog each discovered the same skill; the shipped Mesh DSH app imported and enabled it. These checks covered loading and registration without a paid model call. The public HTTP endpoint was checked separately.

[Codex skills](https://learn.chatgpt.com/docs/build-skills) · [Claude Code skills](https://code.claude.com/docs/en/skills) · [Hermes skills](https://hermesagent.com/docs/user-guide/features/skills)

## Package the public source

From a committed Git checkout, run `python3 tools/package_source.py`. The two ZIP files in `release/` contain the committed project source and the standalone skill respectively. Desktop installers, local hosting identifiers and the generated ZIP hash manifest are excluded from the source archive. The manifest is written to `plaza/community.json`. A fresh checkout can build and test the web page without that file. To host your own directory, bind a database as `DB` and object storage as `BUCKET` and apply the SQL in `plaza/drizzle/`.
