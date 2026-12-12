# 数据 Schema 与接口合同

设计稿 v0.1 · 本文定义产品接口，DSH 上游接口核查见 [FEASIBILITY.md](FEASIBILITY.md)。传输与信任见 [NETWORK.md](NETWORK.md)，任务状态规范见 [SCHEDULER.md](SCHEDULER.md)。

## 规范实体

SQLite 用 STRICT 表。UUID 用固定规范文本，digest 用定长 BLOB，时间戳为 Unix ms int64，递增序号和版本用非负 int64。在 TS/JSON 边界序号用十进制字符串，二进制用 base64url 或独立流。网络用 Protobuf uint64 并限制数据库可表示范围。ID 由 CSPRNG UUIDv4 产生，排序使用父依赖、序号和确定性 ID。用户时间仅展示和执行保留策略。

| 实体 / 主键 | 重要字段与类型 | 权威、复制、索引和生命周期 |
|---|---|---|
| Device / deviceId | networkId、label、os enum、arch enum、role enum、status enum、membershipRevision u64、lastSeenAt ts | 本机投影成员签名记录，规则见 SECURITY.md。索引 networkId/status；成员离网以撤销标记保留。 |
| DeviceIdentity / deviceId + keyVersion | signingPub、encryptionPub、transportEndpointId bytes、ownerDelegation、issuedAt、revokedAt | 私钥本机系统保护，公钥由获委派管理员签发成员证书，轮换保留版本。 |
| PeerConnection / localId + peerId | interfaceKind enum（wifi / ethernet / cellular / other）、path enum（direct / none）、status、alpn、connId、rttMs、lastAuthAt、lastError | 设备局部观测，按线路变化刷新。索引 localId/peerId，诊断按设备聚合。 |
| Agent / agentId | networkId、displayName、personaRevision、settingsRevision、defaultScopeId | 管理配置用修订，项目提示词加密同步，配置历史可恢复。 |
| ModelProvider / providerId | deviceId、kind enum、baseUrl、credentialRef、modelCaps map、rateVersion、enabled | 本机持有 Key 和真实 URL，共享可见能力摘要。禁用即停新调用，删除清凭据。 |
| Session / sessionId | agentId、scopeId、title、createdBy、status、parentSessionId?、createdAt | 共享加密投影，索引 scope/status/time。Archive 与 Delete 通过事件。 |
| Message / messageId | sessionId、branchId、parentMessageId?、authorDeviceId、role enum、bodyRef、sourceRefs、finalizedAt | 父依赖，追加式，共享范围加密。索引 session/parent 和 branch。删除正文及派生索引，保留墓碑。 |
| MemoryScope / scopeId | ownerId、parentScopeId?、kind enum、aclRevision、retentionDays、archivedAt | 授权变更为权威 revision，业务内容最终一致。设备私有不发事件。索引 owner/kind。 |
| MemoryEntry / entryId + revisionId | scopeId、parents[]、factKey?、bodyRef、sourceRefs、confidence enum、confirmedBy?、locked bool、digest、tombstone | 修订 DAG；scope/digest 去重候选、FTS 建本机加密索引。删除按吸收规则。 |
| Task / taskId | scopeId、mode、parentTaskId?、ownerDeviceId、state enum、revision、budget、policy、dependencies[]、createdAt | 基础版由 owner 写；完整版多数派提交的任务日志为权威，内容事件加密同步。索引 scope/state/updatedAt，过期归档。 |
| TaskExecution / taskId + nodeId + attempt | executorDeviceId、fence u64、leaseUntil、state、lastHeartbeat、checkpointId?、failureReason? | 本机持久账本，完整版协调副本持不透明状态。每节点唯一当前尝试，索引 leaseUntil/state。 |
| ToolCall / requestId | executionRef?、capabilityId、actor、target、permissionId、idemKey、canonicalDigest、state、receiptRef?、deadline | 目标 Broker 权威，唯一作用域内 idemKey，参数及回执加密，限制共享。未决保留至核对。 |
| Checkpoint / checkpointId | taskId?、sessionId、nodeId?、branchId、sourceHead、runtimeVersion、formatVersion、artifactRefs[]、completedStepIds[]、unresolvedEffectIds[]、digest | 创建者签名。按 scope 加密分发，校验可读完整性，索引 task/attempt 或 session/head。未决不可回收。 |
| Artifact / artifactId | scopeId、cipherDigest、plainDigest、bytes、mediaType、chunkManifest、producerDeviceId、retention | 引用先复制，文件按需传。内容地址限定同一范围。引用计数加保留水位。 |
| Permission / permissionId | issuerDeviceId、actorDeviceId、targetDeviceId、capabilityId、scopeId?、constraints、policyRevision、validFrom/Until、approvedDigest?、usesRemaining? | 目标批准权威，消费原子，索引 target/actor/capability/status。只复制必要授权凭证，密钥永远本机。 |
| SyncEvent / eventId | scopeId、authorDeviceId、seq、parents[]、aggregateId、op、schemaVersion、membershipRevision、cipherDigest、ciphertext、signature | 唯一 scope/author/seq；ACK 前持久化，按接收者封装内容密钥。历史压缩按水位和删除规则。 |
| Conflict / conflictId | scopeId、aggregateId、baseRevision?、headRevisions[]、reason enum、resolutionRevision?、state、detectedAt | 去重键为实体及有序头，按范围加密投影，人工解决时绑定头集。 |
| AuditEvent / deviceId + seq | prevHash、hash、requestId、category enum、actor、decision、reason、resourceAlias、policyRevision、recordedAt、receiptDigest? | 本机审计链，默认只提供按权限脱敏的引用，无正文和秘密；过期审计摘要。 |

补充实体 `MembershipChange(networkId, revision)` 持成员签名变更记录及按签发者的水位。 `Invite(inviteId)` 持摘要、过期、待确认公钥和 consumed 状态。 `CommitIntent(intentId)` 持 idemKey、fence、固定目标/资源、摘要和状态。 `Resource(resourceId)` 持活动预约及协调恢复世代。文件逻辑版本用 `FileVersion(rootId, objectId, revision)` 保存内容摘要、基线和回执，外部不可控写者使用版本副本。作用域头和设备本机接纳/权威预算各自有行级序号。

## 关键合同原型

下列 TypeScript 声明为 Phase 0 后冻结的候选类型。含 Generic RPC 请求和逐动作输入输出。接口经验证再生成共享类型和 Protobuf。浏览器用经本机认证的 Broker loopback HTTP 同源接口与 SSE，设备之间用认证 QUIC。配对由邀请方 Broker 本机受理，完整版协调消息通过投票成员之间的同一认证通道传递。文件与代理用单独的传输流，JSON 仅承载控制信息。

```typescript
type Id = string
type U64 = string
type Digest = string
type EpochMs = number
type PathRef = { rootId: Id; path: string[] }
type Capability = { id: Id; version: U64; kind: string; expiresAt: EpochMs }
type Header = {
  major: number
  minor: number
  requestId: Id
  targetDeviceId: Id
  timeoutMs: number
  idempotencyKey?: Id
  policyRevision?: U64
  execution?: { taskId: Id; nodeId: Id; fence: U64; generation: U64 }
}
type ErrorCode =
  | "UNAUTHENTICATED" | "FORBIDDEN" | "REVOKED" | "APPROVAL_REQUIRED"
  | "EXPIRED" | "STALE_MEMBERSHIP" | "UNAVAILABLE" | "OFFLINE" | "NO_DIRECT_PATH"
  | "TIMEOUT" | "OUTCOME_UNKNOWN" | "VERSION_CONFLICT"
  | "STALE_FENCE" | "UNSUPPORTED_VERSION" | "UNSUPPORTED_CAPABILITY"
  | "INVALID" | "NOT_FOUND" | "OVER_QUOTA" | "BUDGET_EXCEEDED" | "NEED_SNAPSHOT"
type Result<T> =
  | { ok: true; data: T; requestId: Id }
  | { ok: false; code: ErrorCode; requestId: Id; retryAfterMs?: number; receiptId?: Id }
type PeerAddress = { ip: string; port: number; transport: "quic" | "tls-tcp" }
type Invite = { protocolMajor: number; networkId: Id; inviteId: Id; inviteSecret: string; expiresAt: EpochMs; inviterKey: string; addresses: PeerAddress[]; signature: string }
type SignedMember = { deviceId: Id; manifest: string; signature: string; revision: U64 }
type JoinProposal = { deviceId: Id; signingKey: string; encryptionKey: string; endpointId: string; signature: string }
type Receipt = { id: Id; status: "accepted" | "committed" | "failed" | "unknown" }
type InboxManifest = { transferId: Id; displayName: string; bytes: U64; digest: Digest }
type InboxReceipt = { transferId: Id; senderId: Id; recipientId: Id; digest: Digest; bytes: U64; receiptId: Id }
type InboxProgress = { state: "receiving"; durableOffset: U64; streamId: Id } | { state: "delivered"; receipt: InboxReceipt }
type Page<T> = { items: T[]; nextCursor?: string }
type Vector = Record<Id, U64>
type Lease = { attempt: number; fence: U64; generation: U64; until: EpochMs }
type TaskState =
  | "queued" | "claimed" | "running" | "waiting_approval" | "checkpointed"
  | "committing" | "recovering" | "awaiting_reconcile" | "cancel_requested"
  | "canceled" | "succeeded" | "failed"
type Ops = {
  PairStart: [{ networkId: Id; addresses: PeerAddress[] }, Invite]
  PairRedeem: [{ invite: Invite; joiner: JoinProposal }, { transcriptDigest: Digest }]
  PairAcknowledge: [{ inviteId: Id; transcriptDigest: Digest; joinerSignature: string }, Receipt]
  PairConfirm: [{ inviteId: Id; transcriptDigest: Digest; confirmation: string }, SignedMember]
  Discover: [{ networkId: Id; knownRevision: U64 }, Page<SignedMember>]
  RegisterCapability: [{ declaration: Capability; signature: string }, Receipt]
  RevokeDevice: [{ deviceId: Id; expectedRevision: U64; adminSignature: string }, { revision: U64 }]
  RequestApproval: [{ capabilityId: Id; operationDigest: Digest; requestedUntil: EpochMs }, { approvalId: Id; state: string }]
  DecideApproval: [{ approvalId: Id; operationDigest: Digest; decision: "allow" | "deny"; consentProof: string }, Receipt]
  ToolInvoke: [{ capabilityId: Id; schemaVersion: number; args: unknown; approvalId: Id }, Receipt]
  FileList: [{ path: PathRef; cursor?: string; query?: string }, Page<{ path: PathRef; version: U64 }>]
  FileStat: [{ path: PathRef }, { version: U64; digest: Digest; bytes: U64 }]
  FileRead: [{ path: PathRef; expectedVersion?: U64; offset: U64 }, { streamId: Id; version: U64; digest: Digest }]
  InboxOffer: [InboxManifest, InboxProgress]
  InboxFinish: [{ transferId: Id; digest: Digest }, InboxReceipt]
  FileStage: [{ path: PathRef; digest: Digest; bytes: U64 }, { artifactId: Id; streamId: Id }]
  FileCommit: [{ path: PathRef; artifactId: Id; baseVersion: U64; baseDigest: Digest; approvalId: Id }, Receipt]
  ServiceOpen: [{ serviceId: Id; path: string; method: string; upgrade: boolean; approvalId?: Id }, { streamId: Id; until: EpochMs }]
  UpsertMemory: [{ scopeId: Id; entryId: Id; parentRevisions: Id[]; bodyRef: Id; sourceRefs: Id[] }, { revisionId: Id }]
  DeleteMemory: [{ scopeId: Id; entryId: Id; expectedHeads: Id[] }, Receipt]
  CreateSession: [{ scopeId: Id; agentId: Id }, { sessionId: Id; branchId: Id }]
  AppendMessage: [{ sessionId: Id; branchId: Id; parentId?: Id; bodyRef: Id }, { messageId: Id }]
  SessionHistory: [{ sessionId: Id; branchId?: Id; cursor?: string }, Page<{ messageId: Id; bodyRef: Id }>]
  ResumeSession: [{ sessionId: Id; checkpointId: Id; headId: Id; providerId: Id }, { branchId: Id }]
  ArchiveSession: [{ sessionId: Id; archived: boolean }, Receipt]
  DeleteSession: [{ sessionId: Id }, Receipt]
  SyncHello: [{ scopeId: Id; have: Vector }, { peerHave: Vector; snapshotId?: Id }]
  SyncPull: [{ scopeId: Id; have: Vector; byteLimit: number }, { streamId: Id }]
  SyncAck: [{ scopeId: Id; durableHave: Vector }, Receipt]
  SyncSnapshot: [{ scopeId: Id; snapshotId: Id }, { streamId: Id; base: Vector; digest: Digest }]
  CreateTask: [{ scopeId: Id; mode: "basic" | "full"; parentTaskId?: Id; planRef: Id; deps: Id[]; budgetUnits: U64 }, { taskId: Id; revision: U64 }]
  Claim: [{ taskId: Id; nodeId: Id; expectedRevision: U64 }, Lease]
  Renew: [{ taskId: Id; nodeId: Id; lease: Lease }, Lease]
  UpdateTask: [{ taskId: Id; expectedRevision: U64; state: TaskState }, { revision: U64 }]
  CancelTask: [{ taskId: Id; expectedRevision: U64 }, Receipt]
  SaveCheckpoint: [{ taskId: Id; checkpointId: Id; digest: Digest; expectedRevision: U64 }, Receipt]
  RecoverTask: [{ taskId: Id; checkpointId: Id; expectedRevision: U64 }, Lease]
  BeginCommit: [{ taskId: Id; resourceId: Id; operationDigest: Digest; approvalId: Id }, { intentId: Id }]
  FinishCommit: [{ intentId: Id; targetReceipt: string }, Receipt]
  GetReceipt: [{ receiptOrRequestId: Id }, Receipt]
}
type Call<K extends keyof Ops> =
  (header: Header, operation: K, input: Ops[K][0]) => Promise<Result<Ops[K][1]>>
```

### 请求约束

- 所有接口都缺少路由时返回 OFFLINE。已联网但无可达对端候选时报告 NO_DIRECT_PATH 并等待路由或地址更新。已发出且结果不明的写入保留 OUTCOME_UNKNOWN 和原请求标识。

- Actor 从直连握手或本机可信会话派生。PairStart 在邀请方本机建立暂存记录；签名邀请含网络 ID、端点身份、候选 IP、端口、传输和有效期。PairRedeem、PairAcknowledge 和 PairConfirm 由这两台设备直接交换。邀请方事务消费后可幂等返回签名结果。Discover 表示本机局域网发现及读取已缓存的签名联系卡。
- `RequestApproval` 的服务端返回待审批或已批准引用。批准回执绑定摘要和一次性消费序号，审批和命令数据从可信通道独立获得。FileCommit、ToolInvoke、可变更状态的 ServiceOpen 和协调提交必须带幂等键并检查版本。写流先全量摘要校验后提交流程，流重连使用 chunk 偏移和摘要。
- 收件能力仅追加到本应用收件箱。InboxOffer 和 InboxFinish 按已认证的发送设备、接收设备和 transferId 去重，绑定不可变清单，复用 ID 改清单返回 INVALID。接收流帧携带偏移、块长度、块摘要和字节。已持久接收的偏移可用于进程重启后续传。收齐后校验总长度和整件摘要，完整内容落盘后将收件条目与唯一回执一同提交。丢失回执时凭原清单再次 InboxOffer 取同一回执。两个同名文件用独立 ID。目标设备自动校验可撤销的收件权限；已授权的投递无需调用 RequestApproval。
- MVP 只读文件使用 10 秒控制时限，代理建流 10 秒，读文件和事件流空闲上限 30 秒。模板默认 30 秒且上限 5 分钟。每请求时限由接收方单调钟计算，审批与邀请的期限由签发设备检查，重启或时钟可信度异常时须重新签发。重试读取和控制查询，指数退避。写入超时先查回执，同键同参数续传或返回已知状态；副作用未知不自动重发。拒绝、撤销、不可兼容、版本冲突都需要重新授权、安装或选择版本。
- 事件类型覆盖 `MemoryRevision`、`MemoryDeleted`、`SessionOpened`、`MessageFinalized`、`SessionArchived`、`SessionDeleted`、`CheckpointPublished`、`TaskStateChanged`、`ArtifactPublished` 和 `ConflictResolved`。成员链、权限及完整版权威任务 revision 采用独立信任与顺序规则。签名使用带类型与域分离的确定性编码，明确签名字节、字节序及 Unicode 策略，逐语言使用同一测试向量。
- major 不兼容即阻断该业务，minor 支持可选字段扩展，旧客户端保留不可识别的事件以备升级。未知类型若影响权限、删除或因果投影，停止对应范围 ACK 并提示升级。持续支持现版和上一可迁移应用协议，DB 迁移先备份、验证再切换。
- 保证实体修改、事件发布与审计意图原子。唯一索引覆盖 `(scopeId, authorDeviceId, seq)`、`eventId`、目标操作 idemKey、当前节点尝试、当前资源提交意图。CAS 所有影响许可、资源或任务的更新。审批 token 的消费与目标端执行意图写入同一事务。

## 关键本机约束提案

下列 DDL 用于明确持久化去重与连续序列的最小不变量。生产迁移补外键、密文和索引。请求账本仅写在执行目标，压力或重启后须从同一账本查询回执。

```sql
CREATE TABLE sync_event_key (
  scope_id TEXT NOT NULL,
  author_device_id TEXT NOT NULL,
  seq INTEGER NOT NULL CHECK (seq > 0),
  event_id TEXT NOT NULL UNIQUE,
  digest BLOB NOT NULL CHECK (length(digest) = 32),
  PRIMARY KEY (scope_id, author_device_id, seq)
) STRICT;

CREATE TABLE execution_intent (
  actor_device_id TEXT NOT NULL,
  target_device_id TEXT NOT NULL,
  idem_key TEXT NOT NULL,
  request_id TEXT NOT NULL UNIQUE,
  args_digest BLOB NOT NULL CHECK (length(args_digest) = 32),
  approval_id TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL CHECK (state IN ('prepared', 'committed', 'failed', 'unknown')),
  receipt_digest BLOB,
  PRIMARY KEY (actor_device_id, target_device_id, idem_key),
  CHECK (state != 'committed' OR receipt_digest IS NOT NULL),
  CHECK (receipt_digest IS NULL OR length(receipt_digest) = 32)
) STRICT;
```

`sync_event_key` 的唯一性只阻止重复插入。应用层先比较同序号的摘要，区分已处理与签名作者矛盾。授权校验、批准消费及 `execution_intent` 插入在目标设备同一事务内发生。对于不同请求 ID 的合法重试，以幂等键查原账本并验证摘要。远程请求的成功回执应含版本或可查询的外部回执。SQLite 与外部文件或服务之间的崩溃窗口由未决标记和核对流程处理。

### 持久类型约定

表中所有 `Id`、`Ref` 和 `Alias` 字段为不透明文本标识，`parent*`、`*Until`、`revokedAt` 及表内问号字段事先声明是否可空。所有 `*Revision`、`seq`、`fence`、计数和字节数为 U64，`*At` 为带范围检查的 EpochMs；版本设计中的整数 major/minor 为 U32。公钥、签名、密文、内容摘要为字节值，数组用关系子表或已版本化结构编码。模型能力含 contextTokens、outputTokens、toolCalling、vision、usageReported 和支持协议。权限 constraints 为按 capability kind 区分的结构体，文件含 rootId、路径前缀与读写枚举，服务含 ServiceId、方法、路径和 WS 标记，模板含 version、参数 schema 及资源上限。数据库只存 `credentialRef`。同步事件中操作正文、摘要引用及可解析路径按范围加密，审计中保最少可见字段。
