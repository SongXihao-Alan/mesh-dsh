# 技术可行性与上游尽调

核查日期 2026-11-19。A 为本轮实际运行并通过，B 为阅读到源码实现，C 为项目官方文档或发行、构建元数据，D 为第三方项目对兼容性的自述，E 为工程推断。下表将证据等级标在实际对应的主张上。本轮未启动上游 Runtime、插件或服务，集成与跨城结果留给 Phase 0。

## DeepSeek Harness

项目由 DeepSeek AI 维护。官方发行页首项为 11 月 18 日的预发布 `v0.2.2-rc.5`，tag `dsh-v0.2.2-rc.5`，发行页显示提交 `9c2670d`。源码静态抽查使用官方 HEAD `2e39e70496aa02986ca6a820c5d497e816b69d7e`，其根包也标 `0.2.2-rc.5`。本地浅克隆传输中断，核查改用 GitHub 的指定提交和 tag 源码直读。这两个引用分别记录。可重复原型以发行 tag 和实际解出的完整 commit、锁文件及构建摘要为准。根 MIT 条款允许分发及商业使用，交付应保留版权与许可。第三方包、下载的工具链、品牌和 API 帐号服务条款逐项核对，分发用产品自己的品牌。 [DeepSeek 产品页](https://www.deepseek.com/harness/en/) · [官方仓库](https://github.com/deepseek-ai/deepseek-harness) · [发行](https://github.com/deepseek-ai/deepseek-harness/releases/tag/dsh-v0.2.2-rc.5) · [发行许可](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/LICENSE) · [HEAD 根包](https://github.com/deepseek-ai/deepseek-harness/blob/2e39e70496aa02986ca6a820c5d497e816b69d7e/package.json)

| 核查项 | 已查明及证据 | Phase 0 待验与复用结论 |
|---|---|---|
| Runtime / Agent Loop | B：官方 `core/agent-loop` 实现 scoped Agent 创建和释放。C：Cordis services、events、effects 组成 profile，Loop 可由配置组合替换。 [源码](https://github.com/deepseek-ai/deepseek-harness/blob/2e39e70496aa02986ca6a820c5d497e816b69d7e/packages/core/agent-loop/src/index.ts) · [架构](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/architecture.md) | 保留官方 Loop。验证固定 profile 启动、消息与工具流、预设和卸载；无改核心的方案目前为 E。 |
| 官方进程和 SDK | B：HEAD 的 SDK server 挂载 JSON-RPC stdio。C：发行版支持 TypeScript SDK 启动匹配 `dsh --profile sdk`，也有 Python SDK，headless 是单次执行，ACP 是另一个 profile。 [SDK bundle](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/bundle/sdk-app/README.md) · [SDK server](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/sdk/server/README.md) · [HEAD 源码](https://github.com/deepseek-ai/deepseek-harness/blob/2e39e70496aa02986ca6a820c5d497e816b69d7e/packages/sdk/server/src/index.ts) | SDK 路径首选。先验证初始化、`session/query`、`session.event`、`session/wait`、批准回调及退出。该发行 wire 无每会话 close / prompt cancel，按活跃执行隔离进程并以受监督退出实现取消。进程级终止后的工具状态以 Broker 为准。 |
| Model Provider | C：provider-neutral `ctx.llm` 适配器、流事件、路由元数据和 usage；SDK 仅有 DeepSeek 自动挂载回退，已注册的其他 adapter 可选。 [LLM](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/llm/llm/README.md) · [模型配置](https://deepseek-harness.github.io/deepseek-harness/en/guide/providers) · [SDK](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/sdk/server/README.md) | DeepSeek、OpenAI、Anthropic、Gemini 按官方模块配置做实际验证。Qwen 与 Ollama 先按兼容 API 试验，能力以矩阵为准。每个任务的所有调用都纳入预算和隐私约束。 |
| Plugin Manager / 生命周期 | B：官方 manager 挂载并管理配置及包事务。C：profile bundle 与有序 patch，使用 pnpm，SDK profile 的 HMR 关闭，变更可能需进程重启。官方指出安装的 Host 代码在宿主进程内、workspace sandbox 之外。 [源码](https://github.com/deepseek-ai/deepseek-harness/blob/2e39e70496aa02986ca6a820c5d497e816b69d7e/packages/boot/plugin-manager/src/index.ts) · [文档](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/boot/plugin-manager/README.md) | 复用 profile/包机制，用户从可信 UI 管理，不向模型暴露包管理工具。验证禁用默认高权限插件、安全更新、停用重启、N-1 兼容。 |
| Skills | C：`ctx.skills` 加载器，目录 SKILL.md，也支持部分平铺命名，默认含项目 .dsh/skills 和 .agents/skills 以及用户根。provider 可关闭默认根。 [Skill 文件系统](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/skill/skill-filesystem/README.md) | 优先直接复用格式与 loader。只给产品管理的只读搜索根，验资源链接限制、扫描与冲突优先级。带脚本的 Skill 要额外授权。 |
| MCP / 原生 Tools / Approval | C：MCP client 支持 stdio 和 Streamable HTTP，按 scope 注册 `ctx.tools`；base 有 guarded tools、sandbox/approval。SDK 对其管理的根和部分子代理提供 approval/request。 [MCP](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/mcp/mcp-client/README.md) · [Base](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/bundle/base/README.md) · [SDK](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/sdk/server/README.md) | 复用可审计的 MCP client；用产品桥控制所有远程操作。原生 Shell、文件和网络能力默认从受管 profile 移除。实际权限闭包必须验证。 |
| Session / 持久化 / Memory | C：SessionEvent 追加、JSONL 持久化、投影和语义检查点；`session/resume` 以已持久化本地 Session ID 恢复。官方源码文档未提供 Mesh 所需的跨设备权限复制合同。 [Session](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/subsystems/session.md) · [持久化](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/subsystems/persistence.md) | 应用负责共享记忆和接续。验证可在新进程内用显式语义摘要及消息来源构建可靠接续，检查历史中断和 Provider 切换。 |
| Agent Teams / Subagents | B：发行源码的 TeamService 把模式与任务板附着于根 Session 日志，新 root 默认关闭。C：官方文档定义依赖、CAS 和共享 checkout。 [发行源码](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/team/agent-team/src/index.ts) [团队文档](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/team/agent-team/README.md) | 本机并行复用候选。跨设备租约、分区与副作用许可由 Mesh 负责。验证 Teams 装配、子代理取消和预算。 |
| Web UI / 桌面 / 模型设置 | C：官方 UI app 与独立 Electron 壳通过 Desktop Host 及 Web RPC 组合，界面插件依赖对应宿主。官方 Python 预构建文档列 macOS 14+ arm64、Windows x64 和 Linux x64/arm64。 [架构](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/architecture.md) · [SDK 平台](https://deepseek-harness.github.io/deepseek-harness/en/guide/python-sdk) | 官方前端作为交互参考。验证自己安装包的私有 Node、pnpm、native addon、隔离和签名。Intel Mac 及 Win10 兼容独立验证。 |
| 自动化与升级 | C：上游有 schedule 服务及提醒。版本内存在迁移说明，长期稳定 ABI、可分发闭包和跨平台代理无实测。 [调度文档](https://github.com/deepseek-ai/deepseek-harness/blob/master/docs/subsystems/schedule.md) · [发行](https://github.com/deepseek-ai/deepseek-harness/releases) | 同设备提醒为可选插件，分布式调度另建。原型做 N-1 到候选版本以及 profile、插件、Node 升级回滚。 |

## 外部候选与复用矩阵

日期同上。写明 branch/head 的条目只审文档所示状态，形成本产品依赖前需精确 pin 和核对产物。标“未锁定”的候选当前不纳入发行闭包。

| 项目及版本观测 | 许可证与证据 | 接口、产品定位与验证 |
|---|---|---|
| fwerkor/local-shell-mcp · main 文档，发行版待锁定 | 仓库 MIT（C）；源码可见显式 remote_worker 路由与控制服务（B）。README 自述桥接 DSH、文件、Shell、Playwright 和出站 remote worker（D）。 [控制路由](https://github.com/fwerkor/local-shell-mcp/blob/main/src/local_shell_mcp/remote_worker_routes.py) [仓库](https://github.com/fwerkor/local-shell-mcp) · [发行](https://github.com/fwerkor/local-shell-mcp/releases) | 控制端/worker 参考。远程可用性依赖可达控制端。未验证双向对等入口、通用 WS 代理、设备数据副本、Windows 运行与可恢复回执。架构默认自研最小 Broker，只有通过能力收缩后才考虑采用组件。 |
| Chinesezjc/dsh-interconnect · main manifest 0.17.0 | MIT（C）；作者自述双向持久 WS、心跳、重连及 send/reply/ping/list，0.9 起无 HTTP fallback（D）。 [仓库](https://github.com/Chinesezjc/dsh-interconnect) · [manifest](https://github.com/Chinesezjc/dsh-interconnect/blob/main/package.json) | DSH 跨实例消息桥，可经可达链路使用。NAT、加密组织、可靠任务及通用 HTTP 代理未验证。若后续需要事件兼容，优先映射 Mesh RPC，不并装另一套基础网络。 |
| liguobao/ds-harness-remote · main，版本未锁定 | MIT（C）；自述 DSH Host 与 PC/移动端/Web 远程访问和 P2P（D）。 [仓库](https://github.com/liguobao/ds-harness-remote) | 用作 Phase 0 背靠背基线。逐项核对 Relay、Windows host/client、端点认证、恢复和授权。共享历史、副作用账本及全局任务需独立实现。 |
| OpenViking/volcengine · 示例插件文档举 0.5.33 | examples Apache-2.0，仓库核心另有 AGPL-3.0 等不同组件许可证（C）；DSH 集成文档声明捕获/检索（D）。 [项目许可](https://github.com/volcengine/OpenViking#license) · [集成](https://docs.openviking.ai/en/agent-integrations/17-dsh) | 候选导入和检索适配。服务端分发与网络使用逐组件审查。同步范围、删除、冲突和服务器依赖需试验，退出为本地 FTS。 |
| zilliztech/memsearch · 主线，未锁定 | MIT（C）；DSH hook、Markdown 持久记忆与 Milvus 自述（D）。 [仓库](https://github.com/zilliztech/memsearch) | 检索和 Markdown 导入候选。并发删除、分区、副本及嵌入成本需测，基础版不承担其依赖。 |
| OpenClaw Gateway · 文档当前版，未锁定 | 上游 MIT（C）；官方协议明确 WebSocket Gateway、节点角色、命令权限、会话与设备身份（C）。 [仓库](https://github.com/openclaw/openclaw) · [Gateway](https://docs.openclaw.ai/gateway/protocol) | 重点参考节点能力声明、批准和错误合同。Gateway 担任控制中心，若接入作为执行适配器，通过夹具验证隔离、配置和平台支持。 |
| NousResearch/hermes-agent · main，未锁定 | MIT（C）；上游描述持久记忆、Gateway 和终端后端，列 Windows 路径（C）。 [仓库](https://github.com/NousResearch/hermes-agent) · [官方文档](https://hermes-agent.nousresearch.com/) | 候选独立 Python Runtime 的对照组，验证事件、CLI/ACP、持久化、插拔和 Windows；Mesh 状态独立。 |
| agent-bridge 歧义 · Fei2411、xiaohuzai、Zleap-AI 三个仓库 | Fei2411 与 Zleap 仓库 MIT（C），xiaohuzai 许可与版本待锁定。各作者 DSH/ACP 或远程能力自述（D）。 [Fei2411](https://github.com/Fei2411/Agent-Bridge) · [xiaohuzai](https://github.com/xiaohuzai/agent-bridge) · [Zleap-AI](https://github.com/Zleap-AI/Agent-Bridge) | 分别涉及本地 MCP 协调者、适配器集合、公开服务中转。Zleap 文档列 Windows binary；其服务式拓扑、权限与断线行为需验。作为 SDK/ACP 参考，当前均不分发。 |

| 平台候选 | 版本与许可证（C） | 拟采用与验证 |
|---|---|---|
| Iroh / n0-computer | 发布页记录 1.4.1，docs.rs 已显示 1.4.2，Phase 0 候选 1.4.2 待 pin 与审查。MIT 或 Apache-2.0。 [源码](https://github.com/n0-computer/iroh) · [API](https://docs.rs/iroh/1.4.2/iroh/endpoint/) | Endpoint/ALPN/Relay，只负责传输。上游 Relay 属于对照能力。当前只评估已知地址直连、禁用全部公共设施、动态地址与密钥轮换；G2 失败则改试纯 QUIC/TLS。 |
| Tauri + React、Electron | Tauri 2 系列 MIT/Apache-2.0，React MIT，Electron MIT。补丁版本与传递依赖待锁。 [Tauri](https://github.com/tauri-apps/tauri) · [React](https://github.com/facebook/react) · [Electron](https://github.com/electron/electron) | Tauri updater、权限能力与 Electron 独立 session 逐平台试验，确认隔离浏览、签名、杀进程树和成本。 |
| SQLite / SQLCipher | WAL / FTS5 API，SQLite 公有领域；社区 SQLCipher 仓库 BSD 许可，商业版和所带加密库单独核对。各补丁版本待锁。 [SQLite 许可](https://sqlite.org/copyright.html) · [SQLCipher 许可](https://github.com/sqlcipher/sqlcipher/blob/master/LICENSE) | SQLite 事务、索引和迁移。验证加密 FTS、WAL crash recovery、备份和打包。向量暂缓。 |
| PostgreSQL / etcd | PostgreSQL License，验证基线 PG 18；etcd v3.6 API 文档，Apache-2.0。小版本待锁。 [PostgreSQL](https://www.postgresql.org/about/licence/) · [etcd](https://github.com/etcd-io/etcd) | 独立 PG / etcd 服务仅保留为历史比较。当前选择用户设备内嵌共识日志，库与持久性待 G7 验证。 |
| Tailscale / Headscale | 仓库 BSD-3-Clause，服务条款、商用和客户端分发另核对，版本未锁。 [Tailscale](https://github.com/tailscale/tailscale) · [Headscale](https://github.com/juanfont/headscale) | 历史 Overlay 路线比较。需要外部控制面或中继的模式排除出当前部署，详见 [NETWORK.md](NETWORK.md)。 |

可直接进入原型复用的上游功能是 DSH SDK profile、Skills loader、MCP client 和固定模型 adapter；官方 Teams 与提醒是限定场景候选。可发行性取决于注册工具、依赖许可、签名构建和多平台一致验收。产品必须开发成员与授权、目标 Broker、复制协议、共享记忆与会话、调度与预算、UI 和安全更新装配。关键阻断是 SDK 的取消及副作用通路、插件进程权限、无外部设施的真实跨城直连、平台签名及第三方许可证。它们分别对应 [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md) 的 G1/G2/G3/G6。

## 本轮独立验证记录

2026-11-19 在临时目录核对了当时的 TypeScript 合同的严格类型检查（TypeScript 6.0.3），并用 SQLite 3.54.0 内存库执行 [API_SCHEMA.md](API_SCHEMA.md) 的两表 DDL。插入合法事件和意图后，验证同作者同序号、重复事件 ID、非法零序号、重复幂等键、复用批准和缺回执的提交共六个拒绝情形。此处的 A 仅适用于该合同及约束实验。文档中的 12 张 Mermaid 图做结构检查，浏览器渲染和所有上游、设备与网络运行项仍按各门槛记录。

2026-11-20 在本机临时目录用独立收发数据库和进程管道模拟附件投递。525,485 字节的文件进入持久发件箱后，删除原文件并重新打开发件库。接收进程取得 262,144 字节后被终止，重启从该偏移继续。入库后丢弃首次回执，再次查询获得同一回执，收件箱仅有一项，全文 SHA-256 一致。新增收件合同通过 TypeScript strict 检查。此实验只验证本地恢复与幂等逻辑；后台双平台运行、配对权限、UI 零弹窗和跨城直连仍按 T05/T06/T19 真机验收。

2026-11-20 收发预览版已从管道夹具推进到真实回环 TCP/TLS 1.3。两个独立的 Mac 进程使用不同身份和持久目录，无头 Chrome 操作实际页面完成邀请、核对和选取 786,439 字节文件。最终 Mac 压缩包解压后的程序通过逐字节比对。另测接收端退出时经 MCP 入队、删除源文件、两端重启后自动送达、仅接收端能拨号时反向收件。带竞态检测的用例验证了已确认首块后的中断、最后回执丢失、同名和空文件、清理后回执稳定及撤销生效。Windows x64 已交叉编译并检查包格式。G2 的跨城、G6 的签名安装及 G1 的实际 DSH Runtime 仍待验证。

0.2.0 已在 Apple 芯片 Mac 上实际运行官方 0.2.2rc2 平台二进制，使用 pi-ai 适配器和真实本地 Qwen 7B 完成工具调用。三进程验收覆盖一次加入、成员介绍、远端 CSV、技能发现和跨设备历史接续。测试环境和发行边界以[项目首页](../README.md)为准。
