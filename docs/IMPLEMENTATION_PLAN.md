# 实施路线与工程任务

设计稿 · 跨平台、跨城与安全门槛见 [TEST_PLAN.md](TEST_PLAN.md)。所有任务以 [ADR.md](ADR.md) 和 [API_SCHEMA.md](API_SCHEMA.md) 的候选合同为输入。Phase 0 证据交付后再冻结实现合同。

## Phase 0 · 决策实验

建议 2–3 周，使用独立测试账户、空目录和合成内容。目标环境为 macOS arm64、Win11 x64 实机，至少两座城市与两种运营商。Intel Mac、Win10 通过独立测试决定支持。保留版本、OS、网络、时间、原始脱敏日志、统计样本、步骤和失败详情。所有试验从干净 profile 起步，安装到一次性环境，不接入真实用户资料。测试阈值为通过标准。

| 门槛 | 目标、环境和步骤 | 通过 / 失败与证据 | 备用路线 |
|---|---|---|---|
| G1 SDK 与生态 | 两端装公开 rc.5 固定构建。用最小 profile 和受控的假模型接口，经 stdio 测 initialize、单轮流、wait、approval、并发两子进程、取消、同机 resume。装一款官方/审核插件、一份 Skill、一个无害 MCP 夹具。再做候选 N-1 到 rc.5。 | 每端 30 次独立轮次，启动/结束回执与事件对应；10 次取消无孤儿进程；审批缺失时零副作用；插件停用重启有效；导出的语义检查点可被另一设备消费。记录 wire 脱敏 trace、profile 锁和 diff。出现一次权限绕过、无法隔离停止或不可打包则失败。 | 窄 stdio 客户端、最小 profile；两路均失败用 ACP 或路线 C 对照。 |
| G2 联网与恢复 | 两地真实 macOS/Windows，另设受控网络复验 LAN、公网 IPv6、IPv4 映射、单端可达、双端仅出站、网线/热点切换和双方换址。禁止所有外部发现、信令及中继 | 按 T06/T18，可达组 40/40，已知候选可达后的恢复 50/50。冷启动及后台外联记录证明零第三方依赖；同时公开全样本成功率，双端封闭场景进入明确的不可达状态 | 改试直接 QUIC/TLS 或可达端直接 TCP/TLS，更换可达网络或重新交换地址；无可达路径则保留离线工作 |
| G3 目标端权限 | 两端用临时挂载目录及安全脚本。目标登记原生模板与 localhost 8501 HTTP/WS 夹具，实测读、上传、版本提交/副本、操作审计。改变基线、撤销、重放、超时及进程中断。验证 WebView 隔离、路径处理和模板出口限制。 | 只读取授权根，写有版本条件与审计，100 个受边界拒绝请求无副作用。20 次重复键最多一次可确认提交。Streamlit 型界面 30 分钟含 WS，越权来源及服务访问被拒。若平台隔离或 nonce 绑定失败，阻断对应能力。留文件摘要、回执、拒绝矩阵。 | 版本副本、内置签名模板或沙箱执行；代理切专用安全浏览环境。 |
| G4 同步和存储 | SQLite/SQLCipher 在两端用 10,000 个合成事件及三副本场景。加入新成员、乱序重复、删后旧设备回归、掉电模拟、快照加历史增量、配额和加密导入。 | 同范围投影摘要一致，0 事件丢失、0 墓碑复活；损坏快照拒绝；离线新增恢复后同步，未达保护水位的唯一数据不回收。保留可重放种子、各水位、报告和备份校验。 | MVP 保留明确可复制的实体，简化快照和范围；维持同样数据完整性要求。 |
| G5 会话接续 | 在 macOS 产生原文和有来源的摘要及检查点，Windows 换模型接续；同时在两机写入同一父消息。再模拟依赖产物未同步。 | 每端 20 次正常接续，来源 ID、父消息、模型差异和缺失资源可验证；并发双分支保留，待审批与未知工具状态没有被重放。记录消息/产物哈希和模型输入摘要。 | 重建新的语义会话，保留原始历史链接，用显式项目摘要。 |
| G6 打包与演进 | macOS arm64／Win11 x64 空干净账户安装。闭包含 Node、pnpm/native 依赖、DSH；验证签名、启动项、卸载按选项保数据、升级、故障恢复。另做 Intel/Win10 探索。 | 各端三次完整签名安装并跑 G1 烟测，无系统开发环境依赖。错误签名包一律拒绝，旧数据迁移和恢复通过。保存构建产物摘要、SBOM、许可证、系统日志和签名状态。 | Tauri 若有兼容障碍切 Electron，同一 Broker；按实测确定发布支持矩阵。 |
| G7 完整版协调 | 用隔离的二节点和三节点投票组同时 claim，再停止 leader、分区、租约过期、CommitIntent 状态未知和 crash/restore。 | 1000 条独立故障序列 0 双认领有效提交、0 重派未决外部意图、0 成功回执丢失。协调恢复后支持安全任务新 fence；待核对状态保留。保留事务时间线、数据库测试与失败种子。 | 只读并行，延后自动接管副作用，以已知正确的共识模型核对日志。 |

G1–G6 为 Phase 1 开始前决策门槛。可先开发独立领域规范、UI 夹具、测试工具和静态合同，不待上游即冻结实现只会放大返工。G7 在 Phase 2 投入前通过。估算 3–5 人团队，Phase 1 约 30–45 人周，预计 8–12 周，Phase 2 约 18–30 人周，Phase 3 约 12–20 人周。交接期与签名、真实网络可达性可能拉长日历。成本以实验数据滚动调整。

## 工程工作包

路径为将来文件，任务都有输入、可检查输出和 DoD。带 Gate 的任务只能在该门槛通过或 ADR 批准替代路线后冻结实现。依赖列相同且无交集的模块可并行；独立 UI 以合同夹具工作。

共同 DoD 包含冻结合同版本、可重复构建、无密钥及真实数据夹具、错误和超时路径覆盖、权限默认最窄、带安全相关测试和回滚方式。下表“验收”补充每任务的具体完成条件。

| ID / 阶段 / 并行 | 目标与前置 | 模块 / 预期文件 | 输入 → 输出 / API | 安全与测试 / 验收 |
|---|---|---|---|---|
| E01 · 0 · 可 | 运行 G1，锁 DSH 版本 | dsh-adapter，tests/phase0/dsh-report.md | tag/profile → 生命周期与插件矩阵／官方 SDK | 合成模型、取消 10/10，各平台流程可复验 |
| E02 · 0 · 可 | 运行 G2，测真实直连覆盖率 | network，tests/phase0/network-report.md | 端点和带外邀请 → 双向通道或失败诊断／Hello、Discover | 全接口切换与无外部依赖满足 G2 |
| E03 · 0 · 可 | 运行 G3，确定能力边界 | execution/permissions，tests/phase0/execution-report.md | 临时目录、HTTP/WS 夹具 → 版本和授权回执／FileCommit、ServiceOpen、ToolInvoke | 把平台限制写入能力矩阵，目标端隔离达到 G3 |
| E04 · 0 · 可 | 验证 G4，冻结同步 | store/sync，tests/phase0/sync-report.md | 事件/快照 → 规范投影／SyncHello、SyncAck | 删除、配额、导入和密钥范围符合 G4 |
| E05 · 0 · 依 E01、E04 | 验证 G5，冻结可携带上下文 | dsh-adapter/session，tests/phase0/resume-report.md | 历史及摘要 → 新分支／ResumeSession | 处理缺失依赖、停产附件或未决步骤 |
| E06 · 0 · 可，交叉 E01/E03 | 验证 G6，两端签名装配 | apps/desktop、release，tests/phase0/package-report.md | 构建锁、签名、虚机 → 签名安装闭包 | 干净 OS 跑通安装、升级和移除 |
| M01 · 1 · 可 | 合同和数据库骨架，依 E03–E05 | packages/contracts/protocol.proto、crates/store/migrations/0001.sql | 规范 → API 与 DB 迁移／Result、Health | 跨语言 codec、整数边界、事务和旧数据迁移 |
| M02 · 1 · 可 | 设备成员与密钥，依 M01、G2 | crates/identity/src/lib.rs、crates/identity/src/membership.rs | 设备密钥 → 已授角色和签名证书／PairStart、PairConfirm、RevokeDevice | 并发一次消费、新鲜度和失联撤销测试通过 |
| M03 · 1 · 依 M02 | 纯直连传输，依 G2 | crates/network/src/transport.rs | 签名地址 → 认证流和诊断／Discover、RegisterCapability | 测权限、地址更新、切换网络、对端不可达和外联目的地 |
| M04 · 1 · 可 | 完成受控运行和插件管理，依 M01、G1/G6 | packages/dsh-adapter/src/runtime.ts、plugins/dsh-broker/profile.yml | 锁包/任务 → SDK 事件／RuntimeAdapter | 安装审批、停用、进程终止和受控工具注册 |
| M05 · 1 · 可 | 模型配置、出口与预算，依 M04 合同 | packages/dsh-adapter/src/providers.ts、crates/broker/src/budget.rs | 设备 Key、请求 → 规整流、usage 与账目 | 多 Provider 与预算夹具，计费不明保持预留 |
| M06 · 1 · 可 | 目标端审批与审计，依 M01、M02 合同 | crates/permissions/src/decide.rs、crates/store/src/audit.rs | 设备和动作摘要 → 待审与签名回执／RequestApproval | 默认拒绝、过期和重放、链可导出 |
| M07 · 1 · 依 M06 | 聊天收发与远程文件版本保护，依 G3 | crates/execution/src/files.rs、apps/web 对话附件 | 收发件箱、分块续传、InboxOffer/InboxFinish；远程编辑用 FileCommit | T19 无人值守收发；链接和变更拒绝，副本/托管 CAS 恢复 |
| M08 · 1 · 依 M06，可与 M07 | 模板运行和服务代理，依 G3 | crates/execution/src/templates.rs、crates/execution/src/proxy.rs | 模板/ServiceId → 进程回执或 HTTP/WS 流 | 限制参数、取消、Cookie/Origin 隔离、拒绝越权；两系统支持可见 |
| M09 · 1 · 可 | 领域事件、快照与历史，依 M01、G4；联调 M03 | crates/sync/src/apply.rs、crates/store/src/memory.rs | 事件 → Memory/Session 投影／SyncPull、SessionHistory | 重放、范围、删除、冲突与配额验收 |
| M10 · 1 · 依 M04/M06/M09 | 基础任务与接续，依 G5 | crates/scheduler/src/basic.rs、crates/store/src/checkpoint.rs | Agent 请求与基线 → Task、分支和检查点／CreateTask、ResumeSession | 同一目标重复提交不产生额外副作用；跨设备继续可验 |
| M11 · 1 · 可 | 桌面/Web 工作台与签名种子，依 M01/G6；最后联调 M02–M10 | apps/web/src/App.tsx、apps/desktop/src-tauri/src/lib.rs、release/signing.md | API → 配对、工作台、审批、模型、配额、安装 | 用户导引正常，权限窗口隔离，实测屏幕可读 |
| M12 · 1 · 依 M01/M09 | 备份与配额回收 | crates/store/src/backup.rs、crates/store/src/quota.rs | 库与产物 → 加密备份、复制水位与恢复报告／Backup | 断电、空间不足与非同步唯一数据测试 |
| M13 · 1 · 依 M02–M12 | 跨城 MVP 和发行门槛 | tests/e2e/basic.spec.ts、release/mvp-acceptance.md | 签名包 → 跨城与三机报告 | 全部 MVP 必要用例和零高危回归 |
| F01 · 2 · 依 M10 | 调度门槛 G7 | tests/phase0/scheduler-report.md | 顺序和故障注入 → G7 记录 | 未决动作冻结、HA 数据一致与失败用例保留 |
| F02 · 2 · 依 G7 | 设备投票组复制任务与资源日志 | crates/coordination/src/state.rs、crates/coordination/src/storage.rs | DAG 与能力 → Claim、Renew、BeginCommit | 断电、少数派、成员安全变更、旧 leader 和重放提交测试 |
| F03 · 2 · 依 F02 | 安全接管、资源协调、模式开关 | crates/scheduler/src/recover.rs、apps/web/src/TaskDetail.tsx | Checkpoint 与回执 → RecoverTask、FinishCommit | 撤销、失联、取消、冻结、人工核对和降级 |
| F04 · 2 · 依 M05/M08，可与 F02 | 自动化与受控浏览器/GUI | crates/execution/src/automation.rs、apps/web/src/Automation.tsx | 可信能力与触发策略 → ToolInvoke 回执 | 登出/锁屏、来源和权限、资源消耗测量 |
| R01 · 3 · 可 | 图形迁移、插件模型引导、诊断 | apps/web/src/Settings.tsx、crates/broker/src/diagnostics.rs | 版本和数据 → 图形维护／Health、Backup、Update | 脱敏、权限预览、导入并迁移、可回滚 |
| R02 · 3 · 依 R01、M13 | 发布、安全审计和系统支持 | release/build-workflows.yml、release/support-matrix.md | 签名闭包 → 正式版和更新渠道 | 两 OS 真机安装、供应链复审和回退演练，Linux/移动端按立项另验 |

Phase 0 最先并行 E01、E02、E03 验证 DSH 整合、真实连接和权限边界。Phase 1 首三个产品模块是 Runtime Adapter、设备成员与连接、目标端权限执行 Broker。三条线以共享合同和测试夹具联调。数据复制与 UI 随稳定合同推进。
