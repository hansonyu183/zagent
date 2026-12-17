# #47 任务调度、周期批次与恢复

单机宿主先启动[管理服务](management.md)初始化治理和[沙箱](runtime.md)，创建沙箱并启用 Agent。为其分配 `tool:scheduler=allow`，可用 `operation:scheduler:call=deny` 禁用。使用相同 PostgreSQL、ZAGENT_SOCKET 和 Docker CLI。在宿主运行一个调度进程，参数是预装在沙箱镜像中的客户端命令。客户端由部署方指定，须在业务就绪后主动领取。以下路径为示例。

```sh
go run ./cmd/zagent-scheduler /usr/local/bin/task-client
```

在受信宿主另开终端，使用同一数据库。控制命令仅供运维和已鉴权的平台适配器使用，不能暴露给渠道或沙箱。

```sh
go run ./cmd/zagent-scheduler -control clock <<'JSON'
{"action":"configure","slots":2}
{"action":"plan","plan":"daily","text":"每天08:30 整理昨日记录"}
{"action":"plan","plan":"watch","text":"每10分钟 核对待处理清单","resource":"operation:files:call"}
{"action":"plan","plan":"arrival","kind":"event","task":"整理到货记录"}
{"action":"signal","plan":"arrival","kind":"event","event":"arrival-1"}
JSON
```

[历史恢复的离线 AB 计划](recovery.md#恢复后的离线-ab-门禁)还需要指定受信工具套接字。已恢复的这类计划只保留核对过的历史范围，不自动补新周期或接收新事件。领取前按当前批次和下一轮次重新核验。没有新核验结果时，即使底层状态为 queued 或 verify，也不交付、不增加轮次、不占名额。

## 接口与职责

每行一个 JSON 对象。沙箱客户端把请求写到标准输出，从标准输入读取响应，诊断走标准错误。宿主控制命令从标准输入读取请求。响应 code 为 200、400 参数错误、403 拒绝、404 未找到、409 重复或状态冲突、503 服务异常。无可领任务时 200 不带 data。不要写入密码、令牌、原始业务数据或会话。用最小任务说明、进度和受控记录引用。

- 平台负责本人绑定、派发关系、审批、撤回范围与权威信号。D 在确认范围后使用宿主入口，级联撤回需逐项调用 cancel。C 负责业务就绪和实际执行。调度器按容器归属绑定标准流，客户端不能指定其他 Agent。唤醒只启动或续期，未领取不消耗批次。等待和回复持久化，不依赖容器存活。
- plan 按 Agent 和 plan 唯一。text 仅支持「每N秒」「每N分钟」「每N小时」和「每天HH:mm」后跟任务，按北京时间，间隔从创建后首个周期开始。其他表达需要调用方澄清。结构化 task 可指定 RFC3339 的 at 和间隔秒 period，省略 at 从当前开始，省略 period 只执行一次。也可指定 kind 为 event 或 condition。受信宿主用 signal 提交同 kind 和唯一 event，条件成立时加 met=true，每个满足条件的事件仅生成一批。事实采集在调用方。
- priority 可逐计划设置 urgent、interactive、normal、background，依次代表明确紧急、实时交互、普通业务、后台。指定时间和周期默认后台，其他默认普通。同级按可执行时间、入队次序排列。同一时点按建计划顺序生成。每个时点一批，每轮每计划最多入队 1000 批，剩余继续追补。每秒检查，按各 Agent 名额及当前权限唤醒。单机总名额与每个 Agent 的名额同时约束领取，CPU、内存和磁盘由沙箱限制。
- configure 仅限宿主。capacity 配置整台宿主的并发名额，默认 10。单 Agent 的 slots 默认 1，可调并发。lease 默认 60 秒。networkLimit、modelLimit 分别默认最多重试 3 次，设为 0 关闭。networkDelay、modelDelay 分别默认 5、30 秒。时长和名额须为正，省略或 0 保持原值。
- claim 主动领取，data 含 ID、Plan、Task、Scheduled、State、Attempt、Progress、Reference、Evidence。一次领取占一个名额，每个 Agent 同时连接一个客户端，客户端可多次领取并自行并发执行。每次领取、核实和运行反馈重读启用状态、调度权限和计划所列 resource，拒绝时不交付。只有 allow 可执行。平台准入不代替工具、来源系统授权与操作确认。
- status 按 id 查状态。任务权限不足时返回 Blocked=permission_denied，调度权限不足时返回 403。运行中的反馈须带 id、attempt。progress 写进度并续租。wait 等待批准或协作并释放名额，宿主凭相同 id 和 attempt 发送 resume 或 reject。首次有效，后续冲突返回 409。带协作任务标记的批次在回复或重新核实时复核当前归属和暂停，旧端即使轮次相符也不能改动等待点。未装入[隔离组合适配器](recovery.md)时拒绝已标记批次。cancel 指定 id 取消单批，指定 plan 停止计划与未完批次。执行端须检查状态并停止后续动作。已完成的业务效果不会自动回滚。
- 非幂等操作前先 submit 保存 reference，收到确认再执行。done 完成，提交后需附 evidence。denied 用 progress 说明业务拒绝原因并终止。无提交记录时 network 和 model 延迟重试，耗尽转 failed。unknown、提交后失联或执行租约到期，原批优先核实。
- 沙箱客户端领取时，宿主随批次轮次记录 Docker 容器 ID 与启动时间。同一 Agent 的同一容器以更晚的启动时间再来领取，原 running 或 checking 轮次提前转 verify，仍按当前权限和名额领取核实。仅断连、容器 ID 改变或缺少启动证据时，保留原租约到期规则。
- 领到 checking 只能核对原业务结果。带 evidence 报 verified 已完成、absent 已确认未发生且原执行已停止、unresolved 无法确认。只有 absent 会重新排队，按原进度重新规划。无法确认时保持 held，待受信方 recheck 后再查。任务客户端负责独立查证，平台保存证据引用，无法替外部系统证明业务结果。禁止把超时当作未发生。

## 受信宿主登记事件任务（#48、#51）

批次必须关联任务时，使用 [Queue.SignalTask](../internal/scheduler/plan.go)。普通 `Queue.Handle` 的 signal 会独立提交，只适用于无需同事务登记的信号。新入口只供已认证宿主直接调用，未增加 JSON 动作或网络路由。

```go
err := (scheduler.Queue{DB: db}).SignalTask(ctx, ref.Agent, ref.Plan, ref.Occurrence,
    func(tx pgx.Tx) (string, error) {
        task, err := collaboration.RegisterTask(ctx, tx, ref)
        return task.ID, err
    })
```

调度器持有目标 Agent 行锁，复用事件计划的去重与取消规则，核对调度和计划资源权限。回调使用传入事务，不能自行提交或回滚。跨人员子任务按[组织关系核验示例](organization.md#51-受信宿主的人员关系核验)向 RegisterChild 传入 `organization.CheckDispatchIn(tx)`，在同一事务锁定组织快照。回调返回错误或原批次没有绑定返回的 UUID 时整笔回滚。仅在方法成功返回后使用登记结果。提交结果不明时按原三元组核对，不能换事件重发。领取仍须核实当前权限。

2026-12-17，Go 1.26.6、专用 PostgreSQL 18.4。按 [#52 隔离组合](recovery.md) 在含 #122 e293ccd 的临时树装入 task.go，复制 `tests/scheduler/testdata/signal_test.go` 到 internal/scheduler。在独立空库执行 `ZAGENT_QUEUE_TEST=1 go test -tags collaboration -race -count=1 -run '^TestSignalTask$' ./internal/scheduler`。登记拒绝后两表无残留。提交前独立连接核对领取阻塞及数据不可见，提交后两个领取请求仅一个获得原批次，重复事件不调用登记。另与 #72 bb37dda 的 TestPersonnelDispatch 组合，移除临时 export_test.go 和手写调度锁，回调保留组织快照锁。合成组织、隔离 oit-go 7c31386，直属和跨级登记通过，无关系和调岗后的原上级登记回滚。未接真实人员来源或生产派发。

## 受信宿主登记及交接定时任务（#53）

在上面的协作组合树中，受信宿主用同一 Queue 配置 tick 或 Serve。原定时计划从创建起固定资源、账套、预期操作员和单号。目标来自可信业务输入，不解析任务正文。旧普通计划和已领取批次不推断、不补登记。

```go
q := scheduler.Queue{DB: db, RegisterTime: func(ctx context.Context, tx pgx.Tx, agent, plan, occurrence string) (string, error) {
    task, err := collaboration.RegisterTask(ctx, tx, collaboration.BatchRef{
        Agent: agent, Plan: plan, Occurrence: occurrence,
    })
    return task.ID, err
}}
err := q.PlanTask(ctx, agent, req, scheduler.TimeTarget{Ledger: ledger, Operator: operator, Number: number})
```

req 沿用 plan 参数，Kind 留空，Resource 指定实际操作。缺登记器的 tick 跳过这些计划。每个到期 occurrence 沿用原时间键，批次、登记、UUID 核对与游标推进同事务，失败全部回滚。登记只建立关联，唤醒与领取仍核现权。禁止换成 signal。

正式客户端 claim 成功后，受信宿主按认证 Agent 和本轮领取调用 `c, err := q.TimeClaim(ctx, agent, b.ID, b.Attempt)`。拒绝过期、错轮、停权或失去归属的交接。核对 c.Plan、Occurrence、TaskID、Resource、Target、State 和 Reference，沿用原批次及轮次。交接仅为快照，不能授权执行、充当提交或保证仅回送一次。执行和回送仍须核原轮次、本人现权、收件人及业务回执。

只读探活或读取在提交前明确断连，原轮报 network 退避。Directory.RunTask 要求已有提交检查点，不能用空操作或伪引用满足它。确实要发起有可对账键的调用时，先按原轮 submit 真实引用，提交成功后才能发出。已有引用时 network 转 verify，重领 checking 只按上文核实，禁止直接重投。

临时组合 #122 3c0ff5d，按上节在另一空库运行 TestTimeTask。核对无登记器、错 UUID 回滚、提交前不可见、默认退避后同 UUID 重领、拒绝旧轮及合成回执对账。仅验证调度交接，未接框架、oit-go 或转交接收方。

## 已确认的干净等待点转交（#57 草稿）

临时组合 [#125 c9fd64b](https://github.com/hansonyu183/zagent/tree/c9fd64b6f59970d4d19e091287b78af6d5fc224b)，沿用上面的 task.go 和 TaskSchema。服务与客户端宿主统一构建 `-tags collaboration,transfer`，使用同一权威库。仅限 D 已接收的调度权限等待点，排除固定业务目标。受信宿主核实接收人身份、独立审批及续办条件后调用，不提供沙箱动作。

```go
err := queue.ResumeTransfer(ctx, recipient, scheduler.Transfer{
    Agent: ref.Agent, Plan: ref.Plan, Occurrence: ref.Occurrence,
    TaskID: taskID, TransferID: transferID, BatchID: prior.ID, Attempt: prior.Attempt,
}, collaboration.LockAcceptedTransfer)
```

锁定原批次并核对 UUID 后，由 D 的锁核对最新交接、接收、归属、原轮次及无进度、提交引用和结果证据的等待点。A 复核接收人活动主绑定和调度权限。任何错误回滚。未核清业务结果禁止调用。接收确认不替代批准。

原 agent、plan、occurrence、批次 ID 及任务 UUID 不变。executor 记录执行人，execution_transfer 固定交接 ID。原等待点变为 queued，原轮不能再回复。按执行人的名额和现权领取，claim 成功才增加 attempt。唤醒、领取、等待回复和运行回报核对当前归属与交接。沙箱取消前逐项核对活动任务，任何一项已失去归属则拒绝整批取消。存在已绑定接收人的活动批次时保留原计划，管理撤回仍可由受信宿主按原批次取消。提交结果未知时按上述绑定和状态回读，禁止补发信号。新执行的汇报路由、历史快照恢复、计划迁移及业务结果核实未接通。

专用空 PostgreSQL 设置 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD、空闲回环端口 ZA52_PORT 和只读 OIT_SRC，执行 `tests/scheduler/transfer.sh`。临时组合上述版本和 oit-go 7c31386。实际管理登录、选择性转交与确认后，旧交接、撤权、旧端领取及取消、重复信号及放行均未生效。独立 SQL 核对 bob 的 review/first 原批次由 alice 第 2 轮完成，交接 ID 与最新记录相同。第二批已有回执，保持 waiting。合成任务仅验证调度。

## #29 自动验收

仅在隔离 PostgreSQL 与空闲的专用 Docker 引擎运行。配置 PG 环境与 ZAGENT_SOCKET，确保 18838 空闲。ROOTFS 使用 [A1](sandbox.md) 的 Alpine minirootfs。数据库测试使用全新库。集成脚本自行建库、销毁测试库和容器。

```sh
db=queue_test_$$
createdb "$db" && (trap 'dropdb "$db"' EXIT
 PGDATABASE="$db" ZAGENT_QUEUE_TEST=1 go test -race -count=1 -v ./internal/scheduler)
docker -H "unix://$ZAGENT_SOCKET" import --change 'CMD ["sleep","infinity"]' "$ROOTFS" za47:alpine
ZAGENT_IMAGE=za47:alpine python3 -B tests/scheduler/acceptance.py
```

2026-12-17，macOS arm64、Go 1.26.6、PostgreSQL 18.4、Colima Linux arm64、Docker Engine 29.5.2、Alpine 3.22.2。数据库测试验证自然语言、指定时间、事件、条件、四档顺序、同级 FIFO、待批释放、旧回复拒绝、单名额排队、双名额下八个请求争抢一个余位、两个 Agent 争抢单机最后一个名额、取消、撤权、网络重试上限、模型延迟与未知结果。重试测试前移可执行时间，不用长时间等待。

真实调度进程启动隔离容器，合成客户端就绪前 SQL 为 queued。首批登记提交并写入合成账本后丢失回执，强停进程和容器。漏三批后重启，独立 SQL 回读原批 ID 1、尝试 2、证据 ledger-1，补批 ID 2–4 各尝试一次。Docker 独立读取持久账本，四笔各一次。未接真实模型、渠道、跨人审批、OIT 或外部业务系统，不计入跨线业务验收。
