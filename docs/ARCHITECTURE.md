# 系统架构

设计稿 · 推荐路线 B。DSH SDK 子进程、Tauri 2 + React、Rust Broker、直接 QUIC 传输候选、SQLite/SQLCipher 和完整版设备内协调 API。技术准入见 [ADR.md](ADR.md) 和 [FEASIBILITY.md](FEASIBILITY.md)。

## 0.5.0 公开算力市场的实现

市场从桌面工作台进入。每台设备可以同时发布和承接需求。市场与个人 Agent 共用本机登录令牌和 TLS 设备身份，分别存储节点列表、执行许可与数据。市场不会同步个人记忆或启动私人 Agent 工具。

| 对象 | 保存位置与责任 |
|---|---|
| 节点与订单 | 每台参与设备保存自己发布的订单。打开广场后通过公共 Amino DHT 的 provider 记录寻找发布人，同网通过 mDNS 发现。DHT 只保存发现信息。新的公开订单通过专用市场协议直接读取。远端目录是缓存；接单、归还、交付、验收由发布人的本地账本逐次提交。 |
| 执行权 | 每次成功接单都生成新的执行序号。发布人只接受当前接单人、序号和有效期匹配的提交。接单电脑另行记录自己同意的类型与截止时间。相同文件的交付重试复用已有回执。 |
| 项目、进度与交付 | 文件以 SHA-256 寻址，先暂存再核对长度与摘要。发布人和当次接单人可获取输入。视频交回时还核验提示词、模型版本、步数和张量规格，然后重新开放订单。后续设备持新执行权下载进度。 |
| 执行环境 | 视频运行单独的本机万相进程。生代码只调用接单电脑的回环模型服务。项目在独立进程内运行 WASI，或在没有网络、非 root、只读挂载的 Docker 容器中运行。可按任务类型和时段开启自动接单。 |

公开传输使用 libp2p 加密连接，再核对 Mesh TLS 证书的公钥与传输层认证的 Ed25519 身份一致。市场协议只接受订单操作，私人配对和 Agent 调用使用独立入口。关闭 libp2p 电路中继；公网引导节点的职责是发现。公开传输遵循本机的路由器端口映射选择。

0.4.0 的订单缺少公开标记。升级时固定旧通讯录的可见范围，新发现者不能通过公开连接或旧端口读取那些订单。发布人主动公开后，新发布的订单版本才会对外可见。应用将已退出广场的选择持久化。

本版每个发布人最多保留 64 条订单，节点通讯录上限 48 个。没有全网总账、全局订单索引或资金结算。发布节点下线时，其他节点可保留已见目录，后续接单和交付需等它恢复可达。

## 总体

```mermaid
flowchart TB
    U["用户 · 桌面窗口或本机浏览器"]
    A["本机 Broker · 设备 A"]
    B["对端 Broker · 设备 B"]
    C["对端 Broker · 设备 C"]
    M["本地或用户指定的云模型"]
    U --> A
    A <-->|直接认证通道| B
    A <-->|直接认证通道| C
    B <-->|直接认证通道| C
    A --> M
```

各台 Broker 独立监听和拨号，可使用任何可达网络接口。联系信息、授权和任务数据由个人设备持有。模型出口受项目隐私策略约束；选本地模型时两机可在隔离网络内完成协作。

## 单设备模块与调用方向

```mermaid
flowchart LR
    UI["Desktop · React UI 和可信审批"]
    WEB["本机 Web UI · Loopback HTTP"]
    BR["Broker · API／事件流"]
    ID["Device Identity／Pairing／Discovery"]
    NET["Iroh Network／Remote RPC"]
    PR["Permission Service／Audit"]
    SY["Sync Engine"]
    DB["SQLite／FTS5／Artifacts"]
    MS["Memory Engine／Session Store"]
    TS["Task Store／Router／Scheduler client"]
    RT["DSH SDK 子进程／Runtime Adapter"]
    PM["Plugin Manager／Skill Manager"]
    MO["Provider／预算与隐私"]
    TR["Tool Runtime／Remote Execution"]
    UP["签名更新／备份恢复"]
    UI --> BR
    WEB --> BR
    BR --> ID
    BR --> NET
    BR --> MS
    BR --> TS
    BR --> PR
    BR --> UP
    MS --> DB
    TS --> DB
    SY --> DB
    NET --> SY
    ID --> NET
    TS --> RT
    RT --> MO
    PM --> RT
    RT --> TR
    NET --> TR
    TR --> PR
    PR --> DB
```

桌面窗口与 Web 工作台使用同一 React 资源。桌面通过受限 IPC 接入 Broker。本机 Web 在随机 loopback 地址端口启动，只接受 UI 会话和本机认证，权限授权采用可信桌面 UI。关闭界面可选保留每用户 Broker，无需系统级常驻服务。健康诊断本机读取组件版本、连接、水位、队列和更新时间。运行时、日志、插件及数据目录按用户和 profile 分离，继承环境最小化，应用私有 Node 和 pnpm 随发行闭包签名。

### Runtime Adapter

优先使用官方 TypeScript SDK 匹配版本的依赖与 JSON-RPC stdio 入口。集成宿主使用受签名启动器以独立临时或任务目录启动 DSH，按证据锁定应用 profile 与 patch 文件。若 TypeScript SDK 绑定路径或外部接口有阻碍，在同一官方 stdio 合同上实现窄客户端。客户端以 JSON-RPC request ID 关联请求结果，按 SDK Session ID 和事件序号关联流。rc.5 的协议没有单会话关闭或 prompt cancel。每个进程最多载一个执行中的任务，排队逐轮提交，避免 SDK 缺少 prompt 到 assistant 完成的直接绑定。停止时先请求受监督的进程退出，超时后终止整棵进程树。Broker 完成意图核对后才更新最终状态。优先验证生命周期、事件质量、配置更新与取消是否可落地。DSH 负责生成和本机 agent loop，产品 Adapter 将对话、审计、任务和安全检查点映射到可移植格式。启动、流、退出、重启、上下文重建及模型预留是 Adapter 合同。UI 侧只显示规范化状态。启动断路器隔离连续崩溃。插件兼容表按 DSH 版本和 OS 发布。

模型配置覆盖 OpenAI、Anthropic、Gemini、DeepSeek、Qwen、OpenAI-compatible 和 Ollama。优先使用 DSH 可验证的对应 adapter，兼容端点按实际调用协商能力，明确缺工具调用、视觉、上下文长度、流式用量的状态。Model Provider 管理 Id、Base URL、凭据引用、时限、模型能力和费率来源。Key 由 OS 保护的本机凭据库引用，按设备和任务策略选模型，Provider 端点仅允许登记且验证的地址。跨供应商降级需遵循隐私、工具能力和预算。预算与实际调用之间必须有可介入的拦截点，Phase 0 先做试验。若 DSH 无可靠 hook，则通过本地受控模型出口或产品 adapter 限制所有模型请求，防止只计 SDK 上层调用而漏掉摘要或子代理。

用户输入经 Session Store 持久化。Router 根据用户指定、可见能力、本地资源和预算选执行设备。Runtime 构建计划与子代理，完整版把可独立且有清晰输入输出的工作拆成 DAG 节点。跨任务副作用由 Broker 签发工具请求。工具返回结构化结果和来源，最终提交消息、检查点与审计。Checkpoint 只含已完成步骤、消息截止、确定的产物摘要和待人工核对事项，保留从旧 runtime 迁移的能力。

### 插件和 Skills

产品以只读 Skills、已审核且无危险入口的官方扩展、受控桥接 MCP 为首发层。DSH 原生 bundle、安装身份和 profile 机制复用。Web 注入型插件依赖上游 Web 宿主，仅在单独可信界面适配研判。MCP 的 stdio 与网络连接各有审查，默认关闭自启安装和任意脚本，工具按签名的能力合同注册。原生 DSH Tools 若能绕开 Broker 就无法进入跨设备受管 profile。官方 Tools、Teams 和第三方扩展按阶段验收。Skills 保存 SKILL.md、来源、哈希及依赖声明，向模型提供指导，权限独立判定。

```mermaid
flowchart LR
    C["可验证来源／Manifest"] --> V["锁定版本、许可证、摘要"]
    V --> P["暂存与权限审查"]
    P --> T["隔离 Profile 启动校验"]
    T -->|通过| E["批准并激活版本"]
    T -->|失败| R["回滚到上次可用锁"]
    E --> D["停用并关闭注册工具"]
    D --> U["卸载包或保留本地配置"]
    E -->|升级| P
```

### 文件和 Web

聊天附件走双方 Broker 的专用收件箱。发送方生成投递 ID，将已授权内容复制到本机受管存储，完整副本落盘后提交发件记录并显示“待发送”。接收方按已校验并落盘的连续偏移续收，将完整内容校验并持久化，再在同一数据库事务内建立可见收件条目和送达回执。重启按同一 ID 恢复，只补缺失内容。发送端取得持久回执后才显示“已送达”并允许回收待发副本。收件无需指定对端系统路径。下面的审批时序用于编辑已有文件。

```mermaid
sequenceDiagram
    participant U as 发起端界面
    participant A as 发起 Broker
    participant B as 目标 Broker
    participant F as 目标文件与版本库
    U->>A: 选择已授权路径并编辑
    A->>B: FileStat 和 FileRead
    B->>F: 句柄解析与范围校验
    B-->>U: 内容、版本和摘要
    U->>A: 确认可预览 Patch
    A->>B: RequestApproval 与 FileCommit
    B->>B: 校验成员、签名、版本和持久意图
    B->>F: 托管文件 CAS 或创建版本副本
    B-->>A: 回执或 VERSION_CONFLICT
    A-->>U: 展示结果及恢复副本
```

```mermaid
sequenceDiagram
    participant W as 隔离浏览窗口
    participant A as 发起 Broker
    participant B as 目标 Broker
    participant H as 目标 loopback 8501
    W->>A: 已绑定 ServiceId 的本地 URL
    A->>B: ServiceOpen 和认证 RPC
    B->>B: 校验服务路径和方法权限
    B->>H: HTTP 或 WebSocket Upgrade
    H-->>B: 响应或 WS 流
    B-->>A: 受限代理帧
    A-->>W: 独立 Origin 响应与流
```

## 平台与发行

| 项 | macOS Apple Silicon / Intel | Windows 11 x64 / Windows 10 实验 | Linux 评估 |
|---|---|---|---|
| 核心工具 | Darwin 句柄及权限。原生依赖按 arm64/x64 分别构建 | Windows 句柄及 reparse 检查，签名的 argv 模板与 Job Object 生命周期 | 文件句柄能力，用户级 service 和发行版差异 |
| 桌面与后台 | WKWebView；用户会话登录项。受保护路径、屏幕和辅助功能按系统授权 | WebView2；用户级启动，受限令牌或 AppContainer 按测试定；断开用户会话时 GUI 能力随 OS 限制 | WebKitGTK 和 systemd 用户单元候选；Wayland/X11 能力差异 |
| 打包与更新 | 签名、Hardened Runtime、notarization、签名更新 manifest。Intel 单独装机验收 | 签名 MSI/NSIS、验证 WebView2 bootstrap 或离线依赖、更新权限与 SmartScreen 体验 | AppImage、deb、rpm 候选，先核对系统集成 |
| 浏览器与 GUI | 受控浏览器 profile。GUI 权限在本机批准，锁屏/注销禁用 | 同样使用独立 profile，交互式桌面权限与会话独立于 Broker | 浏览器可移植验证，桌面自动化按环境逐项支持 |
| 生命周期 | 防止重复 Broker，休眠前持久化和唤醒后重连 | 同样从持久状态恢复，验证锁屏、注销、计划任务与更新进程树 | 挂起/恢复可用性实测 |

桌面框架负责窗口、更新和深链接。可信批准与不可信远程页面用不同进程或经过验证的系统隔离配置。若两端 WebView 隔离不可用，按 [ADR.md](ADR.md) 转 Electron 评估。两平台安装均无需系统 Node、Python 或 Git，除非用户自行登记相应脚本工具。

## 目录、依赖和所有权

```text
apps/desktop/                 Tauri shell、可信窗口、安装
apps/web/                     React 工作台
packages/contracts/           共享 TypeScript、Protobuf、SQLite DDL
packages/dsh-adapter/         SDK 映射、fixture、版本矩阵
plugins/dsh-broker/            受审核 Cordis 工具桥与 profile 补丁
crates/broker/                本机 API、bootstrap、监控
crates/identity/              密钥、成员和配对
crates/network/               Iroh transport、发现和 RPC
crates/permissions/           目标端判定、授权和审计
crates/execution/             文件、命令模板和代理
crates/store/                 SQLite 会话、任务、记忆、产物
crates/sync/                  事件、快照和范围封装
crates/scheduler/             Router、协调客户端与本机运行监督
crates/coordination/          成员设备内嵌投票与任务协调日志（完整版）
tests/                        合同、系统、隔离和真实网络夹具
release/                      各系统构建、签名、SBOM
```

共享类型独立于 UI 与数据库实现。UI 只依赖 API，Broker 组合内部 crate，Agent Adapter 依赖 SDK 合同与工具桥，执行层持有 OS 句柄，Store 暴露事务与事件状态。同步层消费 Store outbox 并经网络进行复制，协调层消费最小能力摘要。成员证书及地址簿由本地身份模块管理；完整版的投票协议复用已认证的设备直连。自研领域模块与可复用包的边界见 [FEASIBILITY.md](FEASIBILITY.md)。
