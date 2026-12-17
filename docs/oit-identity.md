# OIT 身份绑定与分账套授权

[#39](https://github.com/hansonyu183/zagent/issues/39) · [身份规则](https://github.com/hansonyu183/zagent/issues/25#issuecomment-7793874621) · [实发契约](research/oit-go.md)

[internal/oit](../internal/oit) 提供可信进程内的 Go 接口。平台负责身份归属和停用指令，独立工具服务负责核验、保管凭证和调用。管理端不转发业务请求。在线会话和独立离线授权均可核对收货。模块没有对外 HTTP 入口，独立工具服务部署和全量操作映射由 [#43](https://github.com/hansonyu183/zagent/issues/43) 接续。

## 接入顺序

1. 用 New 初始化 PostgreSQL 表，传受信的本机 oit-go 地址。管理侧和未接签发方的工具侧均传 nil 密钥和 nil Grants。管理侧仅使用目录能力。Agent 编号、类型、当前渠道和已认证会话由受信调用方提供，不能从模型参数或员工消息解码。平台管理员权限由管理入口校验。
2. 平台手建或同步时按 Identity{Ledger, Operator} 调用 Lookup。pgx.ErrNoRows 表示没有预留，其他错误暂停同步。已有 User 复用 Agent，Dedicated 跳过。系统管理员指定专属账号后用 Reserve 预留，不能借用负责人身份。每个组合只有一个归属，每个 Agent 每个账套只有一个操作员，最多一个主账套。首次分配由管理端明确指定主账套。Reserve 独立提交，冲突后重新查询归属，不能覆盖。
3. 受信 OIT 适配器首次连接时调用 Connect，提供预留的 Binding 和本次短令牌。模块直连 GET /api/v1/_session 比对启用身份，账套与操作员都匹配才激活。Lookup 的 Bound 仅表示绑定状态，不能代替业务鉴权。
4. Receipts 验证按号查 AB 这一项预定义操作。Request.Ledgers 明确指定时逐个取数，否则使用已认证 OIT 渠道的 Current，其他渠道留空使用主账套。Sessions 按账套传本次已有的在线证明，禁止自行拼接身份或保留登录密码。每次取数复核身份，由 oit-go 校验当前权限和范围。任一失败整次不返回数据，结果逐笔携带 Source。Organization 只核验主账套身份，不判定上下级。
5. 解绑、明确停用或撤销由平台对该 Binding 调用 Stop，先持久停止并清除密文，再按绑定撤销上游凭证。签发前已记录申请，即使保存密文失败也须撤销。撤销失败时保留待处理标记，需用相同参数重试。停用主账套会阻断组织操作，其他账套仍可显式选择。停用后保留归属以防同步重复建人，旧会话不能自行重新绑定。会话 401 无法区分到期和停用，只拒绝当次操作，持久停用须有明确通知。

## 独立授权

按 [oit-go #234 实发契约](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/agent-grants.md) 单独启用授权库。工具进程使用 NewToolService，提供受信回环地址、本地 AES 密钥及独立的 oit-go 调用密钥。密钥均不进入数据库、沙箱或日志。Connect 后调用 Authorize，传本人同次登录的 Bearer 与 CSRF。签发前持久化申请，按绑定加锁后幂等签发，AES-GCM 随机 nonce 加密，认证数据绑定 Agent、账套、操作员。签发回执丢失或本地保存失败时，受信工具先按原绑定调用 GrantStatus。absent 或 active 时可重新认证签发或 Stop，revoked 时执行 Stop 清理本地状态。状态本身不授予业务权限。上游密钥轮换后须重新签发。撤销后的原三元组不可恢复。

无在线证明时每次换取短令牌并核验身份。传入无效在线证明时直接拒绝。仅接受 identity-ab-v1 的有效回执，按单号读收货需 canReadAB。管理员标记和原始角色数据不能扩权。上游暂未为其他业务、脚本和权限管理提供离线授权，详见 #43。

## #29 自动化验收

使用独立本机 PostgreSQL 实例、有建库权限的测试账号、Go 和可用的 127.0.0.1:39319。沿用 libpq 环境设置 PGHOST、PGPORT、PGUSER 及所需认证，OIT_SRC 指向干净的 oit-go 检出，默认相邻目录。

```sh
tests/oit/identity.sh
```

脚本复用 #37 合成账套结构，创建两个业务库、一个绑定库和一个独立上游授权库，启动真实 cmd/oit，运行带竞态检查的测试后清理进程和四个库。常规 go test 未设测试库时跳过联验。账套数据库直读与状态注入仅在验收端进行。

2026-12-17，macOS arm64，Go 1.26.6，PostgreSQL 18.4，oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20，vcs.modified=false。未使用模型、框架或生产账套。

| 用例 | 证据和范围 |
| --- | --- |
| TestBinding、TestSeparateOwners 真实接口 | east 和 west 同号 worker、同号 AB-1。主账套、当前账套和显式跨账套结果分别为 east、west、east + west。服务、独立登录后的按号 API、验收 SQL 三方均为 east 11.25、west 22.50。两人分别持有同号身份时，即使传入另一人的有效短令牌也不能读其账套。空证明、错账套、错操作员、重复占用专属账号、无权限和部分失败均被拒绝。撤去 west 的 A 权限后 east 可用。停用 east 后组织暂停，west 仍可用，解绑后旧会话不可恢复。 |
| TestSimulatedIssuer 模拟签发 | 使用真实数据库与业务接口，仅模拟 Grants。检查密文跨身份替换、重建服务、无效令牌、权限收回、变更密码字段、换取期间撤销、撤销失败重试和密文清除。模拟返回预先取得的令牌，不能证明真实换发。 |
| TestCredentialBoundary | 序列化请求与授权结果不输出短令牌。 |
| TestLiveGrant 真实授权 | 错 CSRF 和跨账套凭证被拒。两账套幂等签发，密文可解，重启 oit-go 并重建服务后重读双账套，与独立 API 及 SQL 一致。改密仍可读，收回 A 后新授权无读权且旧令牌不可读。停用 east 后恢复操作员不能续接，west 仍可读。实等 61 秒，旧令牌失效后重新取数。解绑 west 后旧令牌与换取均失败，授权库回读两条撤销记录。 |
| TestLiveIssueRollback 真实授权 | 验收端约束故意拒绝本地密文写入。上游 status 确认 active，显式撤销后回读 revoked，迟到签发失败。 |

### #53 真实 OIT 重启与排队撤权

使用独立 PostgreSQL，设置 PGHOST=127.0.0.1 和专用 PGPORT，预留回环端口 39553。入口在临时目录组合已提交的 HEAD、#122 3c0ff5d 和任务适配器，从 OIT_SRC 临时检出 oit-go 7c31386。分别执行以下命令，每次新建合成库。

```sh
tests/oit/identity.sh restart
ZA53_REVOKE=west tests/oit/identity.sh restart
```

[TestQueuedRestart](../internal/oit/restart_test.go) 通过 [Queue.PlanTask](scheduler.md) 为本人固定两个账套各自的操作员、AB 单号和只读资源。RegisterTime 在生成原批次的事务中调用 RegisterTask。先独立读取登记的任务 UUID、批次 ID 和发生时间键，再在每轮领取时比对 TimeClaim 与固定目标。查询参数取自核对后的目标，任务正文不指定单号。测试使用 #39 的真实登录、签发与密钥托管，保持同一 #43 工具进程。两账套先核实目录可用。撤权组在首次领取前，仅通过上游撤销 west，保留本地 active。两组均只停止 oit-go。首次调用断连后由调度器按 network 重新排队。故障控制端通过 SQL 观察两批均回队才启动 oit-go，不重新发计划或通知执行器。

从重启后首次观测 healthz 200 到第二个原批次状态提交，必须在 60 秒内。验收端持续轮询，按原批次和当前领取次数上报。回环观察器逐账套核对换证、本人身份和唯一一次按号读取。旧短令牌在一分钟寿命内须失效。获权结果与独立登录 API 和 SQL 对照。若上游拒绝换证，工具只返回不可用，原批次暂停待核，不能尝试读取。复查上游撤销状态、本地绑定、批次与重复唤醒。

以上两条命令仅验证合成账套、已允许的 identity-ab-v1 只读操作和隔离验收执行器。未覆盖正式框架自动唤醒、平台重启、确认消费或审核写入响应中断。

### #53 回队后人员变化

运行 `tests/oit/identity.sh personnel`。四组各用新建隔离库，复用上述双账套执行器。[组织目录](organization.md)先接收正常快照。故障控制端独立查到两批均因断连回队后才发布变化。人员档案和确认离职均为合成事实，操作员停用组还在对应合成账套停用测试操作员。没有接入真实人事源。

| 排队期间发生的变化 | east 主账套 | west 副账套 |
| --- | --- | --- |
| 主账套员工档案停用 | 记录 employee-review，原批次完成 | 原批次完成 |
| east 操作员停用 | 仅此绑定停用，原批次等待 | 原批次完成 |
| west 操作员停用 | 原批次完成 | 仅此绑定停用，原批次等待 |
| 主账套合成确认离职 | 停用绑定，记录 handover | 本地绑定和上游授权仍有效，平台拒绝使用 |

停用绑定先清除密封凭证，离线期间保留待撤销标记。服务恢复后由验收控制端调用现有 RevokeDisabled，独立 SQL 核实上游已撤销、本地待办已清。继续执行的批次重新换证并核实本人，按独立 API 和 SQL 回读。被阻止的账套没有成功换证、业务读取或明细返回。合成离职时整个人员 Agent 被禁用，退避结束后仍无法领取。两批保留 queued、attempt=1，未自动取消或转交，副账套未全局销权。此组不计作成功续办或真实离职验收。

### #53 原批次恢复后由 Freehand 回送本人

在上述隔离条件下运行 `tests/oit/identity.sh restart-freehand`。额外固定 [#132 的 1f480bf](https://github.com/hansonyu183/zagent/blob/1f480bf687483c1ea85f5da6f066f5076901f956/tests/runtime/time_receipt.md)，仅将 internal/taskclient 放进临时组合树。按该版说明用其 tests/runtime/loopback.py 和 host.Dockerfile 构建 za53:host。使用独占空引擎，设置 ZAGENT_SOCKET，准备归属 10001:10001 的空 buyer 配额卷 256 MiB。每次重跑使用全新卷。测试安装正式 Freehand 0.1.5，容器无外网，模型为本地回环。

两账套沿用原计划、批次 ID 和任务 UUID。第 1 轮只读断连，未提交，按 network 退避。第 2 轮将受信领取坐标交给 Client.Run，由客户端核权、提交和运行。模拟完成报告丢失，按 unknown 转 verify。第 3 轮 checking 只对账，不重投。独立核对两条提交引用、换证请求、来源检查、本人 Inbox 和容器调用记录。

- east 仅一次业务读取。私有来源服务另做三次复核，分别覆盖 Inbox 准入、终态回读和 checking 对账。独立本人 API 与账套 SQL 核实 AB-1 金额 11.25，并用该值和原引用核对唯一原生回执的输入指纹。调度仅记录回执键。
- west 排队后由签发方撤权，本地绑定仍 active。框架请求工具后换证失败，无单据读取或回送。客户端无法确认终态，按 unresolved 保留 held。独立验收端仍能以操作员身份核到同号金额 22.50。

计时从重启探活成功到两批状态落库。领取由隔离夹具驱动，未验常驻调度自动唤醒、外部员工收件、真实模型或跨进程交付恢复。
