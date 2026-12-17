# OIT 双入口与恢复 · #46 核对稿

供 oit-go、运行环境、框架和工具服务核对。依据 [#16](https://github.com/hansonyu183/zagent/issues/16)、[#29](https://github.com/hansonyu183/zagent/issues/29) 与 [#46](https://github.com/hansonyu183/zagent/issues/46)。本稿不发布渠道 API。

## 已发布边界

- [oit-go d323679](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/agent-grants.md) 和 [B2](oit-identity.md) 支持绑定授权。独立工具服务可换取 `identity-ab-v1` 短令牌，核验本人会话、按号读取获授权的 AB。授权 status 只说明绑定授权状态。会话查询成功本身不能证明员工在线。
- [A3 已合入的运行契约](https://github.com/hansonyu183/zagent/blob/2e35093/docs/runtime.md)提供管理员 wake。204 或 running 均不证明渠道入口就绪。[治理](governance.md)的 confirm 只表达策略。[Freehand](freehand.md) 已有单轮执行接口。
- [#69](https://github.com/hansonyu183/zagent/pull/69) 已合入 6eb223d。下文的 AB 与筛选历史验收保留各自的固定版本。[#109](https://github.com/hansonyu183/zagent/pull/109) 已合入 03ab300。纯文本、AB 单张与有序多选、ds_012 筛选均有内部联验记录，完整双入口仍待接入。

## 建议一 · 在线身份与路由

员工从聊天或业务页发起交办、查询结果或处理确认时，oit-go 须识别在线员工会话并复核当前启用状态，按认证结果取得账套与操作员。拒绝离线授权凭证及其换取的短令牌冒充员工，拒绝客户端指定他人身份、独立 Agent 或额外权限。

oit-go 为不同受众和用途分别签发独立短期证明。D、C 各自验证签名、受众、用途、时效、重放条件和身份与目标的对应关系。证明不得跨用途复用，不转发原登录令牌。

| 路径 | 最小内容与责任 |
|---|---|
| 渠道侧管理适配器 → D → A | 只传本人状态查询或唤醒动作及对应证明。D 验签后复用 A 的事务逐次核验启用的本人绑定，按动作查询或幂等唤醒，仅返回本地状态。 |
| oit-go → C 的 Agent 入口 | 已就绪直接交付，冷启动等待就绪。交付及按 ID 回读各用相应证明，进度与结果原路返回。重复唤醒不创建消息。 |

不新增 oit-go 与 ZAgent 直连。渠道侧管理适配器和平台不接收交办字段、载荷指纹、消息回复或原生会话。未绑定、停用、证明无效或跨身份均拒绝。未就绪或必要核验暂不可用时等待。

### 本人状态与唤醒 · 内部接法

正式管理宿主和渠道侧命令见 [#142 接线](management.md#oit-员工本人状态和唤醒)。本人证明与确认回执使用不同的私有套接字，可以同时启用。按 [oit-go #249](https://github.com/hansonyu183/oit-go/blob/b1acdd7166183e9e6fa46f3748e57b0d0bcef6ac/docs/presence-proof.md)，受信管理进程调用 [management.Presence(ctx, platform, action, proof)](../internal/management/presence.go)。platform 是宿主已有的平台连接池。渠道只提供由操作选定的 `status` 或 `wake` 及对应证明。部署单独预置 `ZAGENT_PRESENCE_PUBLIC_KEY`（32 字节 Ed25519 公钥，无填充 base64url），与确认、消息和会话密钥分开，私钥留在 OIT。缺失、无效或与本进程确认公钥相同均拒绝。

验签后仅将账套和操作员交给 [freehandhost.Status / Wake](../internal/freehandhost/status.go)。Running 和 AdapterReady 只描述本地沙箱及适配器。核验不可用时等待，过期须重新在线核验。没有新增网络路由、管理员代办、渠道可达性判定或消息投递。

将上述版本的 `internal/presence/testdata/presence-v1.json` 路径设为 OIT_PRESENCE_VECTOR，执行 `go test -race -count=1 -run '^TestPresenceVector$' ./internal/management`。向量使用样本时钟和公钥。另在一次性隔离环境复用 [A 的安装夹具](../tests/runtime/wake.py)，通过临时 Go overlay 用合成员工登录、CSRF 和 signPresence 签发两种证明。冷查询不启动、不续期，重复唤醒不重启，热查询返回本地状态。停用后同一对证明均被拒绝，未创建消息表。临时接线未部署。

### 纯文本冷启动、热态直达及回读 · 隔离联验

按 [Freehand 隔离准备](freehand-install.md) 使用独占空引擎、空白 256 MiB 的 za-data-alice 卷与 tests/runtime/host.Dockerfile 断网回环镜像。设置 ZAGENT_SOCKET、ZAGENT_IMAGE（完整镜像 ID），留空回环端口 18737。在仓库根目录执行 `python3 -B -m tests.management.channel`。需要 Go 1.26.6、PostgreSQL 工具及含 [oit-go #251](https://github.com/hansonyu183/oit-go/blob/a3693f011fc3feaf6fbbdce72f756dbafdf294d8/docs/channel-dispatch.md) 的本地仓库（OIT_SRC 默认 ../oit-go）。

[测试](../tests/management/channel.py)用正式首次安装命令安装已绑定的 alice，核对加载回执和治理摘要后停容器。[临时 overlay](../tests/management/testdata/channel.go) 在渠道进程监听前用合成员工登录、会话和 CSRF 调用 Channel.Dispatch。管理适配器只取动作和本人证明。唤醒后的 EntryReady 仅触发再次探测，实际交付须由 [A 的本地 Probe](../internal/freehandhost/local/probe.go) 取得 [C 的签名 Receiver](../adapters/freehand/firstsend/receiver.go)。纯文本按合成本人的固定范围和当前员工启用状态核验。

| 请求 | 实测顺序 |
|---|---|
| 聊天首轮，执行成功后模拟丢回执 | probe → status → wake → probe → deliver → read |
| 业务页同会话续聊，交付接口无返回正文 | probe → deliver → read |
| 两轮各从另一入口用原键重试 | probe → read，核对原 ID 及原回复 |

独立核对渠道库与 Inbox 的身份、两个 ID 和指纹，两个已尝试的请求对应两条完成记录、一个原生会话、两次断网回环模型调用。只验证受信进程内接线。外部渠道传输、真实客户端、管理停机下的直接交付、崩溃恢复、AB 引用及业务确认不在本次覆盖范围。

### 管理停机时热态直达与渠道进程重启

沿用纯文本的专用引擎、回环镜像、空白卷和端口。运行 `python3 -B -m tests.management.channel_hot`。固定 oit-go #254 ce56d94，使用主线 #109 的签名 Receiver。仅在隔离测试中通过继承的匿名管道通信，不开放监听。临时签名密钥由受信验收进程生成，Receiver 固定公钥，两次渠道进程均通过私有输入取得测试签名材料。未定义生产传输、密钥或存储方案。

1. [验收脚本](../tests/management/channel_hot.py)核对 alice 正式安装的加载回执与治理摘要，保留断网运行的沙箱。终止本轮 zagent 子进程，等待退出并确认端口不通。隔离数据库、oit-go 仍可用。
2. [渠道](../tests/management/testdata/channel_hot.go)使用合成 trial/worker 在线登录和 CSRF 调用 Channel.Dispatch。仅连接渠道库和 OIT 账套，无管理适配器。[独立 Agent 宿主](../tests/management/testdata/hot_test.go)通过本地 Probe 核对当前绑定、配置与容器，Receiver 验签并经管道向渠道复核员工启用状态。宿主仍依赖平台库与私有 Inbox。
3. 聊天入口交付纯文本，DeliverPrepared 持久化后关闭返回管道。渠道收到 EOF，只保留两个 ID，无结果。待该进程退出后，新渠道进程重新登录，从业务页用相同请求键和内容重试。只允许签名 Read 取回原回复。两次渠道进程退出时累计模型调用均为一次。
4. 独立 SQL 回读渠道库和 Inbox，核对身份、消息 ID、会话 ID、指纹和原生会话已保存。容器 ID 和启动时间不变。需确认步骤仍暂停，沿用下文同一 AB 确认跨两次管理停机的隔离证据，未将两项测试计作同一业务轮次。

### 业务页 AB 单张及有序多选 · 临时集成验收

沿用上节的隔离引擎，使用空白专用卷和 D 的历史提交 `0d3a52b` 全新临时检出。AB 夹具使用独立动态回环端口，无需占用 18737。仅在临时检出叠加下列候选文件并执行 [AB 验收](../tests/management/channel_ab.py)。不将依赖草稿合入 D。单张沿用 oit-go #251 的验收，见 [f659671](https://github.com/hansonyu183/zagent/blob/f6596719acc9c1fa1b64de7be93864dbe56ef0e8/docs/oit-entry.md)。本轮只运行有序多选，固定 [oit-go #252](https://github.com/hansonyu183/oit-go/blob/8d8cb06a8a677a3dfe3c07b5178816d651c9881c/docs/message-proof.md)。

```sh
git archive a3b6430540df57a093bdfda164db5a4152700aad cmd/oit-tools internal/oit/read.go internal/oit/reference.go | tar -xf -
git archive 1d1ac5a863ee14755a12c3286330ea3338160da9 adapters/freehand/firstsend/receiver.go adapters/freehand/inbox.go internal/freehandhost/local/probe.go | tar -xf -
python3 -B -m tests.management.channel_ab --selection
```

- 业务页在合成账套 trial 按 AB-2（ID 4）、AB-1（ID 1）交办，避免按 ID 排序碰巧通过。冷态应执行 probe → status → wake → probe → deliver → read。管理适配器只收动作和本人证明。
- 聊天入口以原键、原文及原选择重试，要求仅 probe → read，完整回执不变。核对渠道库和 Inbox 的两个 ID、指纹及完整有序定位数组，并核对仅一次回环模型调用。
- 首次交付、首次回读和跨入口回读都须通过 [#69 私有服务](https://github.com/hansonyu183/zagent/blob/a3b6430540df57a093bdfda164db5a4152700aad/cmd/oit-tools/reference.go) 按原序核权。收窄可见制单人后，独立员工 API 对 AB-2 仍返回与 SQL 一致的金额，AB-1 转为 404，原单仍在。Channel.Dispatch 应拒绝重试，另用上次回读成功的同一证明调用 Receiver.Read，要求首张允许、第二张拒绝、整组无回复。
- 去掉 `--selection` 可在另一空白环境复验单张 AB-1。该场景沿用原回执和失权断言。
- 此项只验证合成引用、执行去重和历史结果访问控制。推理为断网回环，未验证真实客户端、外部传输、业务结果正确性或单据办理。未部署或迁移历史库。

### 业务页 ds_012 筛选 · 临时集成验收

在另一空白专用卷、隔离引擎和 D 的历史提交 `c423e8b` 全新临时检出运行，绑定夹具需独占回环端口 18737。[渠道验收](../tests/management/channel_payables.py) 固定 oit-go #254 ce56d94，另在临时检出叠加 B 和 C 的文件。

```sh
git archive b7db8269d303c6f2eff2c89b243bfa552eecf9cd cmd/oit-tools internal/oit/read.go internal/oit/reference.go internal/oit/payables.go tests/oit/payables.sql | tar -xf -
git archive f3935a23923320ebc49a4821d49d46f0df356e52 adapters/freehand/firstsend/receiver.go adapters/freehand/inbox.go internal/freehandhost/local/probe.go | tar -xf -
python3 -B -m tests.management.channel_payables
```

[测试接线](../tests/management/testdata/channel_payables.go) 使用同次合成员工浏览器登录，登录响应和模型头经私有 stdin 交给 `oit-tools -payables alice trial worker`。管理适配器仍只接收动作和证明。业务页以供应商 S1、计划付款日截至 2026-01-31 冷交付，聊天入口原键重试只回读。渠道和收件箱须匹配两个 ID、指纹及筛选标记，回环模型只调用一次。

首次交付和两次回读均经私有套接字调用 CheckPayables。删除合成角色的 ebm_rep.pay 后，渠道须在探测前拒绝。另用成功回读的原证明直接请求 Receiver.Read，须再次核权并拒绝返回历史回复。此处只验证筛选上下文和报表非导出访问权，未执行报表查询、校验行级可见性或接入真实客户端。

## 建议二 · 首发、重试与两次持久去重

1. OIT 在首次发送前持久保存本次交办的 `clientRequestId`。丢回执、断线、重启或跨入口重试沿用该键，新交办使用新键。该键只用于 OIT 与 oit-go 之间的请求。
2. oit-go 在直发前按认证身份（账套、操作员）与 `clientRequestId` 原子持久映射 `messageId`、`conversationId`、首次 `entry` 和载荷指纹。重试先找原映射，复用原 ID 和首次入口。仅重试入口变化不构成冲突。用首次入口和已分配会话比较正文、引用、回复目标等内容，显式改会话或同键异内容返回 HTTP 409，不另发消息。映射已建立不代表 C 已接收。
3. C 在执行前按认证身份与 `messageId` 二次持久去重，原子登记目标 Agent、会话与完整交付指纹。并发或重启后重复交付只回读原记录，不再启动一轮。目标、会话或载荷冲突拒绝执行。回执丢失按下文恢复。

| oit-go 直发 C 的字段 | 语义 |
|---|---|
| messageId | 一次交办的非空消息 ID。 |
| conversationId | 渠道会话 ID，由 oit-go 管理。两入口可续聊。 |
| entry | 首次入口，建议 chat 或 business。 |
| text | 员工指令字符串。 |
| context | 无引用用空对象。单据、选中记录、报表筛选建议分别用 document、selection、filters。每项引用携带可信 ledger 及对象定位信息。 |
| replyTo | 可省略。建议引用同一身份、同一渠道会话内的原消息 ID。 |

以下为两次不同交办的合成示例。

```json
[
  {"messageId":"m1","conversationId":"c1","entry":"chat","text":"核对收货","context":{}},
  {"messageId":"m2","conversationId":"c1","entry":"business","text":"核对这张单据","context":{"document":{"ledger":"trial","type":"AB","number":"AB-1"}},"replyTo":"m1"}
]
```

按 C 线 #40、#49 单轮约定，首轮仅传 `message`，续轮由 C 根据认证身份、目标 Agent 和 `conversationId` 的持久映射加入原生 `session`。C 消费原生会话 ID、进度与终态，并发首轮只建立一个映射。渠道不能指定原生会话，映射缺失时不得猜测或直接用渠道 ID 替代。

## 建议三 · 引用与来源授权

oit-go 从已认证的来源账套确定 `ledger`，校验引用与该账套一致。缺失、伪造或跨账套不匹配时拒绝，禁止回退到默认账套。引用只定位对象。对 AB 引用，B 按 #69 仅凭账套和单号定位单据，调用 `sup.v_ab.by-number`。每次读取均核对绑定、平台策略、本人身份及 `canReadAB`，由 oit-go 核当前权限和单据范围。引用、选中行和筛选条件均不开放其他对象、任意查询、脚本或写入。

## 建议四 · 回执与恢复

| 回执 | 含义 |
|---|---|
| 投递 | C 完成持久登记才返回 `accepted`。它只证明登记成功。 |
| 执行 | `running` 执行中，`waiting_confirmation` 等待确认，`completed` 本轮结束，`failed` 明确失败，`unknown` 结果未明。 |
| 业务 | B 以来源系统的操作记录及实际副作用为准。执行终态不能证明业务提交或回滚。业务结果不明时保持 `unknown` 并核实来源记录。 |

超时、失联或丢回执时，oit-go 先从原映射取 ID，按原认证身份与 `messageId` 向 C 回读状态、进度或终态，核对原 `conversationId`。未找到、过期或未知均不得盲重投或换号重办。OIT 的请求键、oit-go 映射及 C 去重记录均须覆盖重试与故障恢复窗口，未决操作保留至对账。原生会话不能代替业务回读。

## 建议五 · 现权与一次性确认

- 角色撤权只收窄相应业务权限，授权换取成功也须拒绝失权读取。操作员停用期间拒绝使用该身份。仅业务库临时停用且未收到明确停用通知时，恢复启用后原绑定仍可用。解绑、收到明确停用通知或显式撤销时，按 [B2 停止流程](oit-identity.md)对相应绑定执行 Stop 并撤销上游授权。当前版本已撤销的账套、Agent、操作员三元组不可重新激活。平台暂停 Agent 后拒绝向该目标交付或执行。
- 每次取回历史结果，包括重复请求命中时，重新核验在线身份、有效绑定、启用状态、平台策略及来源当前权限和数据范围。失权不得从缓存、会话或旧回执披露结果，跨身份不得透露记录是否存在。
- D 用独立 `confirmationId` 绑定有资格的处理人、账套、目标、动作、参数及业务基线。含糊意图先澄清，首次有效决定生效。B 在工具、脚本和扩展的共同执行边界逐步复核现权及基线，批准只允许原操作原子消费一次。目标、参数或基线变化须重新确认。重复或相反回复不得再次执行。`replyTo`、普通聊天、协作批准或超时均不算操作确认。管理中断时依赖确认的操作保持等待，恢复先对账。

## 待总控协调

1. oit-go、D、A、C 核定证明格式、验签材料、有效期与重放防护，明确入口安全寻址、就绪回执及失效语义。
2. OIT、oit-go 与 C 核定请求键格式、指纹规范化、上下文大小与引用结构、纯引用交办、回复方向、回执传输和具体保留期。
3. B、D 与 oit-go 核定确认处理人证明、参数与基线编码、消费与来源回读的关联方式。#11 要求 OIT 已授权操作默认允许，当前通用工具默认拒绝，须明确 OIT 映射与平台显式禁用的组合规则，不得放宽通用入口。

## 已独立核验的部分

按[管理验收](management.md#29-自动化验收)运行 tests/management/run.sh。隔离合成账套使用真实 oit-go 签发授权。停止管理进程并验证连接被拒，独立工具模块不带在线会话换取短令牌读取 AB-1，对照独立登录的 API 与验收端 SQL。撤销来源角色读取权再查，验证拒绝且无数据。重启管理后检查策略仍要求确认及金额不变。

此项只覆盖授权读取和策略持久性。真实客户端双入口、确认暂停与恢复、旁路防护、业务 1–3 和记忆恢复仍须联合实测。不能据此判定 MVP 通过。

2026-12-17 实测基线 ZAgent 612d6c6、oit-go d323679，macOS arm64、Go 1.26.6、Node 26.5.0、PostgreSQL 18.4、Docker 29.5.2、Alpine 3.22.2。签发一次、停机期间两次换取均返回 200。首次查询金额 11.25，撤权后模块返回 ErrDenied 且无记录，独立 API 返回 403。同期管理操作计数不变。Web 和 CLI 的确认策略样本操作编号前缀为 8a1b949e、8d27d581。

### #46 管理停机与调度等待对照

[#11](https://github.com/hansonyu183/zagent/issues/11)、[#13](https://github.com/hansonyu183/zagent/issues/13) 和 [#15](https://github.com/hansonyu183/zagent/issues/15) 分别要求逐步核权、同一请求首次有效处理、恢复时核对原记录。[定向测试](../tests/management/wait_test.go)仅覆盖 [#41 策略](../internal/governance/policy.go)与 [#47 等待记录](../internal/scheduler/report.go)。使用真实 zagent、zagentctl、PostgreSQL 及进程内 [Queue.Handle](../internal/scheduler/service.go)，区分 Agent 和受信宿主调用。验收端代替任务客户端显式报告 wait，平台没有将 confirm 自动转为等待的接口。

在仓库根目录使用专用本机 PostgreSQL，设置 PGUSER、PGPASSWORD，确认以下端口专用、数据库名未占用。无需 Docker、OIT 或模型服务。

```sh
export PGHOST=127.0.0.1 PGPORT=5496 PGDATABASE=za46wait ZAGENT_PORT=19467
createdb "$PGDATABASE" &&
  ZA46_WAIT=1 go test -race -count=1 -timeout 60s -v -run '^TestConfirmationWait$' ./tests/management
```

核对后用 `dropdb za46wait` 清理本次创建的库。2026-12-17，主线 03b0fd7，macOS arm64、Go 1.26.6、PostgreSQL 18.4，使用无账套的合成独立 Agent。独立连接核对调度表和管理审计。

| 窗口 | 实测结果 |
|---|---|
| 等待前 | operation:files:send 要求 confirm，直接作为计划资源返回 403。允许的 tool:files 任务在受限步骤前主动 wait，未调用工具 |
| 停止管理进程 | 端口拒绝连接。tick 后批次 1、attempt 1 仍 waiting，无租约、提交引用或结果。Agent 自行 resume 返回 403，submit 返回 409，无法再次领取 |
| 重启管理进程 | 原记录仍在等待。两个宿主 resume 并发返回 200 和 409，相反的 reject 返回 409。再次领取沿用原批次和进度，attempt 变为 2，策略仍为 confirm。再次 wait 后旧轮次恢复返回 409 |
| 撤权对照 | 保存工具禁用后，策略检查返回 403。原记录仍 waiting。受信宿主显式 resume 仍可将它改为 queued，但领取无任务，status 标记 permission_denied，attempt 仍为 2 |

停机前、重启后、再次领取时的策略检查审计前缀为 1a4aace7、f5cb21c8、5712da99，撤权后为 417027ec。调度状态转换只按 Agent、批次、attempt 和等待状态防重，宿主 resume 不验证业务确认。再次领取时[队列](../internal/scheduler/queue.go)复核计划资源，具体操作的现权由验收端另行查询。

**调度未接入业务确认。** 下节的 D 内部记录独立于批次和 attempt，已为 B 受信宿主提供等待和对账入口，尚未接通渠道决定和 B 执行侧消费。调度等待只能处理一次的证据不能证明批准只执行一次。未实测员工确认、停机期间业务执行拦截、来源权限或业务写入。

### #46 D 内部操作确认记录

[内部实现](../internal/management/confirmation.go)仅在管理库建表，未开放路由、接入渠道或改动调度和工具执行。当前范围是本人用户 Agent、同账套已启用的绑定操作员。处理人由受信证据和绑定核对确定，接口不接受调用者声明的操作员、确认结果或权限开关。

- 受信来源按全局唯一、稳定且不含业务内容的操作请求键，复核原操作的当前授权、范围及基线。只有平台现行策略为 confirm 才登记 waiting。数据库分配独立确认 ID，保留请求键、摘要、状态与时间。摘要绑定 Agent、操作员、账套、具体操作、目标摘要、参数摘要和来源版本摘要。相同请求回读原记录，内容变更拒绝复用，变更后的操作须另行确认。
- 决定时由受信核验方从该确认 ID 专用的证明中取得在线处理人及明确意图，并核验资格。只有 waiting 可变为 approved 或 rejected。原请求消费时再次核验当前绑定、启用状态、平台策略及来源证据，仅 approved 可变为 consumed。变更在 PostgreSQL 事务中锁定原记录。缺少相应核验能力、证据不符或来源拒绝时均不推进。
- consumed 仅证明 D 的确认已消耗。提交结果未知时按原键对账，不能据此推断业务完成或重投。没有把审批证明、业务参数原文或消息正文写入记录。来源核权与业务提交之间的竞态、业务幂等及副作用回读仍须由 B 和来源系统联验。

[定向验收](../internal/management/confirmation_test.go)使用专用本机 PostgreSQL，设置 PGUSER、PGPASSWORD，确认专用端口与库名未占用。以下两段在不同进程运行，中间仅重启本次专用数据库实例，禁止重启共享服务。

```sh
export PGHOST=127.0.0.1 PGPORT=5498 PGDATABASE=za46decision
createdb "$PGDATABASE" &&
  ZA46_CONFIRM=prepare go test -race -count=1 -run '^TestOperationConfirmation$' ./internal/management
# 核对专用实例重启前后的启动时间、确认 ID 和 waiting 状态
psql -XAtc 'SELECT pg_postmaster_start_time(),id,state FROM management_confirmations'
```

重启后再次执行上面的查询，核对同一 ID 仍在等待，再执行以下命令。回读后清理本次创建的专用库。

```sh
ZA46_CONFIRM=verify go test -race -count=1 -run '^TestOperationConfirmation$' ./internal/management
psql -XAtc 'SELECT request_key,state,decided_at IS NOT NULL,consumed_at IS NOT NULL FROM management_confirmations ORDER BY request_key'
```

2026-12-17，基线 8f5446c、Go 1.26.6、PostgreSQL 18.4。数据库及测试进程重启后，确认 ID 前缀 8022be30 仍为 waiting。并发重复决定和并发重复消费各一次成功、一次冲突。错误处理人、同名跨账套、含糊意图、错误请求键、操作或目标或参数或基线变更均未获准。独立 SQL 回读三条记录分别为 consumed、rejected、approved，拒绝后反向决定无效，停用或撤权后未消费。

本节并发测试使用合成的身份与来源证据。下节另验 AB 按号读取的来源现权。该并发用例未覆盖员工签发、写入基线或 B 侧执行。

### #46 AB 只读确认的来源复核

[确认测试](../internal/management/confirmation_oit_test.go)复用 [#39 受信工具](../internal/oit/read.go) 和 [oit-go #235](https://github.com/hansonyu183/oit-go/pull/235) 发布的 `identity-ab-v1` 本人核验、`sup.v_ab.by-number` 按号读取。使用本机专用 PostgreSQL，设置 PGUSER、PGPASSWORD，确保 39467 端口空闲，默认只读构建相邻的 oit-go 检出。

```sh
PGHOST=127.0.0.1 PGPORT=5499 tests/oit/identity.sh confirmation
```

两个合成账套使用同名操作员和同号单据。登记、决定、消费时的 current 回调均调用 [工具测试侧](../tests/oit/abprobe/fixture.go) 的 Receipts，指定单一账套，每次从封存授权重新换取凭证。成功时核对返回身份，并将读取结果与另行登录的本人 API 及账套 SQL 比较。工具和 D 在同一测试进程内按包分工，独立启动真实 oit-go。工具侧保管凭证、原始结果和本轮随机摘要密钥。回调仅返回核对过的绑定与操作、单号和金额的带密钥摘要或错误。单号是唯一查询参数。金额摘要仅在本轮核对此只读结果，不能作为单据版本或写入基线。

2026-12-17，ZAgent d5f9f85 上新增测试，oit-go 723d79c 干净检出，Go 1.26.6、PostgreSQL 18.4、macOS arm64。三条请求先通过合成批准。独立连接回读确认记录、决定时间和仍有效的绑定。两次收窄来源权限后，验收端分别核对角色、创建人范围及原单仍存在。

| 批准后对照 | 独立本人 API 与工具读取 | 确认记录前缀及结果 |
|---|---|---|
| east 撤销角色的 AB 读取权 | 403，Receipts 返回 ErrDenied，无数据 | 4a30afd7 保持 approved，无消费时间 |
| east 已撤权，west 权限不变 | 200，工具结果与 API、SQL 一致 | aee585cc 为 consumed，有消费时间 |
| west 保留角色读取权，创建人范围排除原单 | 404，Receipts 返回 ErrUnavailable，无数据 | c4b56aa8 保持 approved，无消费时间 |

404 本身不能证明撤权或记录不存在，来源无法核实时不得消费。员工明确意图仍由测试提供，登录只用于身份及读取验证。未新增路由，未接 B 的执行链或验证业务提交，未写业务单据。

### #46 受信宿主 Go 入口

仅限平台内的受信宿主引用 `internal/management`。D 已初始化确认表，宿主只使用已有合规连接。Go 方法可见性不隔离数据库权限，不能把连接、回调或密钥交给沙箱。若需新增授权或改变进程信任关系，先停止接入并协调。

- B 按次构造 `management.Confirmations{DB: pool, Current: current, Ready: ready}`。`Current(ctx, request)` 按原执行键重核来源身份与可见范围，返回 `management.OperationEvidence` 或错误。各阶段使用一致的摘要口径，同一请求跨重启可核对。AB 测试的临时摘要密钥仅用于该轮验收。
- `Wait(ctx, request)` 返回 `(management.Confirmation, error)`。管理不可用时，若数据库及现权复核仍可用，可登记或回读。任何状态都不能直接披露。决定方法和处理人证明核验留在 D 包内。
- `Consume(ctx, id, request)` 在事务前、来源复核后写入前和提交成功后检查 `Ready() error`。仅当返回 nil 且披露时管理仍可用，B 才能返回本次 Consume 内 Current 核验的同一份数据。不得使用 Wait 留存的结果或再查另一份数据。缺少可信可用性信号、拒绝、提交未知等任何错误均丢弃结果。提交后管理不可用时记录可能已消费，只能按原键对账，不能补发。
- Ready 必须来自受信管理生命周期。数据库连通或请求未取消不能证明管理可用。独立进程使用下文的 WatchManager，下文停机联验覆盖 B 的结果披露，员工选择来自合成夹具。

[独立包测试](../internal/management/confirmation_host_test.go)使用专用空库、合成摘要及进程内生命周期，未创建批准。2026-12-17 在 PostgreSQL 18.4 上验证缺少 Ready、仍在等待、生命周期结束时消费均失败，同键可回读，摘要变化冲突。独立 SQL 只见一条 waiting，决定和消费时间均为空。未注入提交丢回执或验证真实跨进程停机。

```sh
export PGHOST=127.0.0.1 PGPORT=5493 PGDATABASE=za46host
ZA46_HOST=1 go test -race -count=1 -run '^TestConfirmationHost$' ./internal/management
psql -XAtc 'SELECT request_key,state,decided_at IS NULL,consumed_at IS NULL FROM management_confirmations'
```

### #46 独立宿主等待和管理恢复对账

#69 的受信宿主与 zagent 使用同一平台库及受信系统账号，在受信父目录下为该实例准备独占 0700 目录。两端设置同一个绝对路径 `ZAGENT_CONFIRM_SOCKET`，独立于恢复 AB 套接字。管理进程启动后持有私有监听，正常退出关闭。强杀残留路径须先由宿主确认无人使用再清理。未配置时不启用。不得将路径、连接或凭证交给沙箱。

B 在首次调用前持久化原执行键及恢复材料。用原 `Confirmations{DB: pool, Current: current}`，首次调用 `Wait(ctx, key)`，管理停机期间仍可登记。恢复或登记结果未知时调用 `Reconcile(ctx, key)`，重新核验现权与摘要，只读原记录，不补建。每次对账连接只发送不含业务内容的短执行键（JSON 编码含换行不超过 4096 字节），管理进程按键独立查询，宿主比较两端读数，确认 ID 和状态一致才返回回执。失败保留原键待核，不能换键重投。两者均不授权披露。不要把对账接为 Ready。

在专用本机 PostgreSQL 上执行 `tests/oit/identity.sh reconcile`（oit-go 回环 39468，管理 HTTP 动态端口）。[独立宿主测试](../internal/management/reconcile_test.go)使用真实 Receipts、本人 API 和账套 SQL，保持工具进程运行，停管理、登记、重启管理并按原键对账。工具跨重启的原请求恢复由 B 另验。

### #46 员工明确选择的内部验签

按 [oit-go #245 固定契约](https://github.com/hansonyu183/oit-go/blob/29df54019e8692fb668f0454d8875a0deccf6f7d/docs/employee-confirmation.md)，D 包内调用 `store.decide(ctx, id, proof)`。独立传入原确认 ID，受信配置 `ZAGENT_CONFIRM_PUBLIC_KEY` 只接受该环境专用的 Ed25519 公钥（32 字节，无填充 base64url）。缺失或无效时拒绝。私钥、员工口令和会话留在 OIT，禁止用样本公钥部署。实际分发、轮换及停用待双方协调。

[验签](../internal/management/confirmation_proof.go)先核对原编码签名，再核对受众、用途、原 ID、本人选择和最长 60 秒时效。锁定 waiting 后按原执行键用受信 Current 复核来源现权，重查启用的本人绑定、确认策略、处理人与原摘要，并在决定前复核过期时间。签名不替代绑定或授权。首次有效决定生效。未新增路由，等待和对账接口不接收证明。

将上述固定版本的 `internal/confirmation/testdata/confirmation-v1.json` 路径设为 OIT_CONFIRM_VECTOR，运行 `go test -race -count=1 -run '^TestConfirmationVector$' ./internal/management`。向量只在测试中按样本时钟验签。前述数据库和 AB 验收改用临时测试密钥签发合成选择，额外核对签发后解绑或来源撤权不产生决定。向量验收不含跨进程递交。下文单独验证隔离进程间的证明传递，正式渠道、受信员工交互和真实业务消费仍待联验。

### #46 消费期间的管理实例核验

受信宿主在每次消费尝试开始时，使用上述专用套接字新建 [ManagerWatch](../internal/management/watch.go)。同一尝试串行使用，禁止复用到另一请求。以下调用只展示检查顺序，失败时调用方必须丢弃当次结果并按原键对账。

```go
watch, err := management.WatchManager(ctx)
if err != nil { return err }
defer watch.Close()
host.Ready = watch.Ready
if err := host.Consume(ctx, id, key); err != nil { return err }
// 在 B 披露同一次 Current 暂存的只读投影前紧邻执行
if err := watch.Ready(); err != nil { return err }
```

每次检查在同一已连接的 Unix 流上发送新的 32 字节随机挑战。信任来自专用宿主目录、账号和进程持有的连接。管理生命周期结束时关闭连接，旧连接无法转到重启后的监听者。检查失败即废弃，不重连。挑战不传业务信息，不证明批准。每次成功只能证明对端在该检查时响应，无法把进程存活、数据库提交和最终披露做成一次原子操作。

`tests/oit/identity.sh reconcile` 还使用临时 Ed25519 测试密钥在 D 验收代码内完成签名决定。管理停机、来源复核期间重启均未消费，新连接核对原记录后只成功一次。另一次在独立 SQL 可见消费提交后停止管理，Consume 返回错误，重启回读仍为 consumed。未执行真实员工操作或 B 的数据返回。

### #46 上游签发到原等待记录的隔离联验

在专用回环 PostgreSQL 上设置 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，确保 39466 空闲。运行 `tests/management/employee.sh`。OIT_SRC 默认指向相邻的 oit-go Git 库。脚本只读归档 #245 合并提交 29df540，临时 overlay 在启动监听前调用原生登录处理器和 `signConfirmation`，不增加签发路由。专用临时公钥经子进程管道先行固定，私钥、会话、CSRF 和口令留在签发进程。

[验收](../internal/management/employee_test.go)限定合成 west/worker、buyer 按号读取 AB-1。控件动作由测试用例明确给出，不代表真实员工操作。缺 CSRF 或当次口令错误均不签发。D 对同一实际 waiting ID 先提交同意，再提交相反的拒绝，复核当前来源、原记录及 SQL 决定时间，未消费。

B 的临时集成检出可用 `tests/management/employee.sh <验收命令及参数>` 提供签发测试二进制，沿用 identity.sh 的 ZA39_BIN/config。在 `internal/management` 同包测试中以 `decideEmployeeAB(t, store, key)` 接入已登记的原执行键及其受信 Current。该函数只读定位原记录，不能补建。不得向工具暴露决定入口。实际员工界面、正式公钥部署、跨项目递交和 B 的消费另验。

### #46 同一 AB 确认跨两次管理停机

在已提交的 D 分支根目录，给专用本机 PostgreSQL 设置 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，确保 39494 空闲。执行 [tests/management/employee_recovery.sh](../tests/management/employee_recovery.sh)。脚本在临时目录组合当前 HEAD 和 [B #69 b7db826](https://github.com/hansonyu183/zagent/blob/b7db8269d303c6f2eff2c89b243bfa552eecf9cd/internal/oit/execution_test.go)，用 Go overlay 在 TestABEmployeeDelivery 中加入两个停机点。沿用上节 oit-go #245 签发夹具。工具按 `oit_wait` 构建，管理、工具和上游分别运行，停管理期间保留 PostgreSQL 和 oit-go。

2026-12-17，macOS arm64、Go 1.26.6、PostgreSQL 18.4。使用已有 AB 读权的合成 west/worker，平台策略始终要求确认。按原执行键和确认 ID 核对工具输出及平台 SQL。

| 阶段 | 隔离验收结果 |
|---|---|
| buyer 按号读取 AB-1 | `-begin` 登记 waiting。停止管理，`-resume` 返回 unavailable，原记录未决定、未消费 |
| 第一次重启 | `-resume` 只返回 confirm，`-deliver` 无数据，仍为同一 waiting。上游签发同意，D 验签后记录 approved，相反决定冲突 |
| 再次停管理 | `-deliver` 仅返回 unavailable，原记录仍 approved，无消费时间 |
| 第二次重启 | `-resume` 返回 confirm，SQL 仍为 approved。`-deliver` 返回一条 west/worker 的 AB-1，金额 22.50 与独立本人 API 和账套 SQL 一致。原记录转为 consumed，有消费时间，重复交付无数据 |

此处 confirm 是工具对账响应，决定状态以原记录为准。该路径仅验证受信宿主对合成 AB 的一次只读披露，未接真实员工界面或正式决定传输，也未执行单据写入。

### #46 Freehand 及扩展的 AB 按号读取

按 [Freehand 按号调用](oit-tools.md#freehand-按号调用) 准备独占空引擎、za43:freehand 镜像、ZA43_SOCKET 和专用回环 PostgreSQL，设置 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，确保 39434 空闲。在仓库根目录运行 `python3 -B -m tests.management.freehand_ab`。

[D 夹具](../tests/management/freehand_ab.py)固定 oit-go ea08acb，通过临时 Go overlay 复用 TestFreehandAB 的真实绑定、授权、独立 API 和 SQL 基线、角色撤权及清理。使用 `oit_wait` 构建的 `oit-tools -freehand buyer`，同一断网容器中每轮开启新会话。Freehand 0.1.5 的原生 bash、普通脚本、pre_bash Hook 和 stdio MCP 各自调用镜像内的工具客户端，回环模型只给出命令并回显结果。脚本、Hook 和 MCP 另试自报 confirmationId，均为 400/invalid。

[验收进程](../tests/management/testdata/ab_steps_test.go)调用 SaveTemplate 保存操作策略，独立连接只读核对执行记录与确认记录。四条路径分别核对完整回包和退出码。

| 阶段 | 四条路径的实测结果 |
|---|---|
| 已获权的 west/worker，平台允许 | 200/ok，仅 AB-1，金额 22.50 与员工 API 及账套 SQL 一致，无等待 |
| 同一操作改为确认 | 503/confirm，无业务数据或执行键。四次独立请求各有一条关联的 waiting，未决定、未消费 |
| 平台禁止 | 403/denied，无业务数据，仍只有四条等待 |
| 撤销 OIT 角色 v_ab 读权 | 独立员工 API 返回 403，SQL 核对角色动作已清空。恢复合成模板原有允许策略后仍为 403/denied，等待无消费 |

### #46 Freehand 原调用的确认与回送

上述 `-freehand` 模式只登记等待。另用 [B #119 的固定候选 88b13d7](https://github.com/hansonyu183/zagent/blob/88b13d792ce5ccae95c64c36bc860ea6e68f25b0/docs/oit-tools.md) 验证 `-freehand-handoff buyer`。沿用独占空引擎和合成数据库环境，确保回环 39494 空闲。本地需有 B 候选和 oit-go 7c31386、29df540。运行 [tests/management/employee_handoff.sh](../tests/management/employee_handoff.sh)，仅在临时目录组合已提交代码。

宿主在私有 FD 3 接收工具生成的原键，按键核对等待 ID。沙箱只发送按号请求，不能指定键或确认 ID。断网 Freehand 0.1.5 连续两轮分别调用一次 west/worker 的 AB-1，两个键不同。

- 第一轮无员工决定，宿主发送 deliver，只回 503/unavailable，原记录保持 waiting。
- 第二轮按该轮 ID 经 #245 合成员工会话、CSRF、口令复核和签名决定，SQL 核对 approved 后才发送 deliver。原调用完整回包为 200/ok 和一条 AB-1，金额 22.50 与 API 和 SQL 一致。两轮回包都没有控制字段。
- 第二条记录变为 consumed，按原键再次消费只得 unavailable。第一条记录仍在等待。此处验证的是隔离只读交付，未接正式员工界面或生产决定传输。

### #46 两类 Agent 的身份隔离和管理权限

沿用 [#41](governance.md) 的创建、绑定和配置规则。按[管理验收](management.md)构建 Web，设置专用本机 PostgreSQL 的 PGPORT、PGPASSWORD 和 OIT_SRC，确保回环端口 18737、18738 空闲。运行 `tests/management/run.sh scope`。本项只用合成账套、真实 oit-go 和管理服务，不启动沙箱、不签发离线授权。

- 在 oit-go ea08acb 上，四个合成账号的身份、启用状态和非 OIT 管理员标记由独立会话 API 和账套 SQL 核对。worker 和 peer 分别绑定 alice 和 bob，manager 是独立 Agent bot 的专属账号，alice 是其负责人。仅 auditor 获得本次隔离服务的 OIT_ADMIN。
- [身份验收](../tests/management/binding_test.go)用三份在线会话分别检查三个绑定，六种交叉组合均拒绝。仅向 ResolveSelf 传递验证后的身份，两个用户分别得到本人范围，独立身份被拒。这里验证本人解析，不授予管理权限或会话内容访问。
- [管理验收](../web/scope-test.mjs)中，两名员工在 Chromium 与 CLI 查询管理状态均为 403。Web 在入口退出，无法进入策略页面。另以各自身份通过 REST 和 CLI 对本人、另一员工和独立 Agent 逐项查询策略，均为 403 且无数据，负责人也无例外。
- OIT 管理员在 Web 与 CLI 查询同一 `tool:files`，alice 为 200/confirm，bob 为 403 拒绝，bot 为 200/allow。管理员用 CLI 回读三个 Web 操作均与审计 API 一致，普通员工读取这些操作均被拒。

27 个不同操作编号的操作者摘要、动作、状态码和状态字段经 API 与 SQL 核对。策略审计未记录目标和具体决策，allow 与 confirm 均为 200，须结合原请求与两端结果判定。本项未执行工具、访问记忆或验证两类 Agent 的业务协作。

### #46 整单剩余验收

- 按 #16 验证正式客户端与渠道传输。管理停机热态直达、跨进程重试和回读仅覆盖隔离纯文本，未覆盖 Agent 崩溃或业务结果恢复。
- 待正式决定渠道接通后复核原调用交付。确认回执不可替代业务提交回执。
- #40 仍开放。与 A2、A3、B4、C3 联验两类 Agent、多用户隔离、业务 1–3、Web 与 CLI 的权限及审计一致性、会话与记忆恢复，纳入 #29 自动化验收后再判定隔离试用。
