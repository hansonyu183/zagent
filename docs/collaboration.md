# 单次协作审批记录（#51 独立准备）

依据 [#8 决策](https://github.com/hansonyu183/zagent/issues/8#issuecomment-7791983037) 和 [#29](https://github.com/hansonyu183/zagent/issues/29)。仅在隔离平台库的治理、OIT 身份表及 scheduler.Schema就绪后执行 [collaboration.Schema](../internal/collaboration/schema.sql)。未注册服务、路由、调度或自动迁移。

## A 线任务登记和归属核对

本版只用于新建隔离库。已有 #120 恢复联验和 C 的旧夹具继续固定 [f47fd6e](https://github.com/hansonyu183/zagent/tree/f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7)，旧 Scope.Task 是文本，不能推断 UUID 或就地补齐。未变更调度、恢复和正式数据库。

- [BatchRef](../internal/collaboration/task.go) 的 Agent、Plan、Occurrence 取自权威库中被请求方承接任务的原调度批次。按 (agent, plan) 关联 scheduler_plans，再按 occurrence 精确区分同计划各次任务。事件用原 event，时间计划直接取库中 occurrence，不能由时间字符串重算。task 仅为正文。batch_id 仅在原库内核对，attempt 另由 A 校验。
- 首次登记由受信宿主在权威库事务中调用 `RegisterTask(ctx, tx, ref)`，从真实批次取得初始归属并生成 UUID。同一批次重复登记返回原记录，不重置暂停。宿主须在提交后保留原始三元组和 UUID。任务重试不另建审批，提交不明先按原记录对账。
- A 在已隔离旧执行端、权威库静止的恢复核对中用 `CurrentTask(ctx, tx, ref)`，支持现有只读可重复读事务。在线唤醒、领取改用同库读写事务中的 `LockTask(ctx, tx, ref)`，共享锁持有至事务结束。三个入口都返回 (Task, error)。只在无错误、ID 等于预先关联的 UUID、Owner 等于已鉴权领取方且 Paused 为 false 时继续其他核验。缺映射时不得在恢复库补登记。有 recovery_source 的库不能作为权威库。跨库读取本身不保证与另一个库的放行原子提交。
- `PauseTask(ctx, tx, id, owner)` 按当前归属设置任务暂停。Paused 独立于调度 waiting 和协作审批。暂停期间仍可处理待批，批准不会解除暂停，Approved 也不返回执行范围。A 仍负责租约、轮次、待批门禁、调度权限及已有结果核对。当前未接 A 的放行路径，单独调用调度器不会自动检查此表。
- 按 [#20](https://github.com/hansonyu183/zagent/issues/20#issuecomment-7793575300)，未来转交生效时应在同一事务变更任务归属和所选待批的处理权，保留请求 ID、任务 ID 及待批状态。接收人确认和业务复核只用于后续恢复。本版未提供转交、接收确认或解除暂停入口。

## #50 跨渠道协作回复（隔离准备）

按 [#13](https://github.com/hansonyu183/zagent/issues/13) 和 #8，受信适配器先用 Review 固定本人、请求 ID 和完整展示，结束事务。每次回复在新事务调用 [ReplyHost.Respond](../internal/collaboration/reply.go)。Current 必须从受信来源逐次验证发送人、当前渠道绑定和协作审批渠道策略。只识别 OIT、已核实的个人微信私聊和企业微信私聊。缺少核验、解绑、默认群聊和非当前处理人均拒绝。禁止由正文、模型、按钮或客户端声明身份、渠道或公钥。

按钮要求原请求 ID 及 approved 或 rejected。文字仅接受含完整原 ID 的明确句式，例如“同意请求 <ID>”“我拒绝协作请求 <ID>”。不根据最近一条待批推测。缺目标、目标不符、动作混杂或表达不明时返回 Clarify，提示明确请求和批准或拒绝，保持待批。决定仍须通过下文的协作专用签名。各端读同一请求，只在事务成功提交后使用 State，Applied 仅首次有效处理为真。重复或反向回复不能撤销、启动任务或代替操作确认。响应未知时按原 ID 对账。

用下方隔离环境运行 `tests/management/collaboration.sh replies`。复用 #263 测试签发，两个独立 OIT 登录会话分别提交和回读，群聊仅测试拒绝规则。未接真实微信或企业微信的身份绑定、消息鉴真、按钮、渠道配置、签发或通知推送。未开放新路由。

## 受信宿主调用

[internal/collaboration](../internal/collaboration/request.go) 各入口的前两个参数为 ctx 和调用者持有的 pgx.Tx。下列身份由宿主逐次核实。不得从模型、沙箱或请求正文读取调用者身份。员工决定还须有绑定本次请求 ID 和动作的明确意图证明，本包核验协作证明、当前绑定和处理资格，不签发证明。

1. 用 `Ask(ctx, tx, requester, responder, task.ID, scope)` 取得新 ID，与登记一起提交。collaboration_requests.task_id 外键指向 collaboration_tasks.id，responder 必须和当前任务归属一致。Request.TaskID 随审批摘要返回。范围描述目的、工作、数据类别、操作和预计结果，直接接收方固定为请求 Agent。只保存脱敏描述，禁止写入凭证、原单、记忆或实际结果。再求助另建请求。提交未知时先对账，不盲目重建。
2. `Review(ctx, tx, id, user)` 仅让当前审批人查看待批摘要。user 是已核验的 oit.Identity。用户 Agent 由本人处理，独立 Agent 由当前负责人处理。当前负责人取自治理记录，不推断上下级。待批无超时，负责人变更不改 ID。审批摘要必须显示请求方身份、请求时部门及完整范围。Department 为空时明确显示“部门未登记”，不得推断为直属公司或补造人员关系。展示后结束事务，不跨人员等待持锁。
3. `Decide(ctx, tx, id, user, decision)` 复核处理资格。仅 pending 可转 approved 或 rejected。批准只改变审批状态，不启动或恢复执行。原请求 Agent 可用 `Cancel(ctx, tx, id, requester)` 结束待批。原批准人可用 `Revoke(ctx, tx, id, user)` 撤销批准，停止后续工作，已完成业务不回滚。
4. C 每步及回送前用 `Approved(ctx, tx, id, task.ID, responder)` 核对原任务、被请求方和现行状态。仅返回固定范围，重复读取不代表领取任务。失败或结果未知时停止。实际执行仍须独立核对来源现权、工具策略、#46 操作确认和返回内容。协作批准不授予读取记忆或 OIT 的权限。
5. A 可在隔离库保存待批时点，随后改变负责人、决定或撤销，按原 ID 对照当前权威库的 Review、Decide 和 Approved。独立 SQL 核对 collaboration_requests 的 state、decided_by、decided_at、stopped_at。恢复旧副本本身不能证明当前授权。审批表引用治理身份，正式接入前须与 A 协调历史留存与删除检查。

## 员工明确意图（仅受信宿主准备）

1. 宿主核实渠道资格与在线身份，批准或拒绝前用 Review 读取待批展示。撤销前用 `ReviewRevocation(ctx, tx, id, user)` 重新读取权威完整 Request。仅限仍关联当前任务的已批准请求，复用 Revoke 的原批准人、启用状态和有效本人绑定检查。接任负责人不能据此查看前任批准的展示。仅返回原展示，不能读取执行结果。展示后结束事务，不跨员工等待持锁。
2. 宿主独立固定本人、原请求 ID、展示原值和明确动作组成 expected。按 [oit-go #263 固定候选](https://github.com/hansonyu183/oit-go/blob/225a0a465a8a6fc81c84e1dda63d3ac1e238560a/tests/collabintent/README.md) 另取当次证明。使用受信配置中的专用 Ed25519 公钥在新事务调用 [ApplySignedIntent(ctx, tx, expected, key, proof)](../internal/collaboration/proof.go)。禁止使用请求携带的公钥、身份、摘要或核验结果，禁止复用 #67 操作确认用途和密钥。协作批准不替代业务确认。
3. 验签后以签出的身份、原请求 ID、动作和摘要匹配的展示交给 [ApplyIntent](../internal/collaboration/intent.go)。在任务共享锁下与数据库重新比较，转交沿用原 ID 时旧展示不能授权新范围。Decide 和 Revoke 仅为内部事务原语。撤销须新证明。响应未知先按原 ID 对账，过期重新操作。

按下方隔离库设置执行 `tests/management/collaboration.sh intent`。OIT_SRC 须包含上述固定提交。脚本从 git archive 读取源码和固定向量，另用测试 overlay 在监听前通过私有管道调用原 signCollaboration。合成员工在线登录、CSRF、当次口令复核和临时密钥仅在签发进程内。核对批准、拒绝、换负责人后原批准人重新展示和撤销、重放和范围变化。默认协作回归保留独立的核验结果替身。正式员工渠道、生产信任配置与可信展示界面未验，未开放路由。

## 按派发路径汇报（#7、#29 业务 5）

受信宿主按主线 docs/organization.md 使用 Queue.SignalTask，在同一事务内用 RegisterTask 建根，或用 RegisterChild 和 CheckDispatchIn 登记子任务。向双方交付前须核对事务成功。新派发用当前组织关系，已有任务按记录的父任务和原派发方逐跳汇报，跨级直派只交给直接派发方。

- 以宿主已认证的两个轮次调用 [dispatch.DeliverReport(ctx, tx, from, to, deliver)](../internal/dispatch/report.go)。使用主线 #120 的批次 UUID 绑定及 collaboration 构建标签。来源为有效执行轮次，目标为在执行或等待的直接父任务。核对任务、原执行方、批次、轮次、主绑定、暂停、撤回和现行平台权限。不得用组织头衔指定接收者。任务转交后旧执行方和新归属不能借原轮次继续汇报。
- 执行宿主负责取得合法来源结果、核对协作范围和业务操作确认，并绑定回调与接收上下文。只在锁内做短时本地交付，不跨网络或模型调用持锁。经理收到后自行汇总，以自身轮次重新判断下一跳。平台不收业务正文或员工凭证，不发放直查权限。回调未提供持久投递、跨进程收件箱或故障去重。
- 在已提交的本分支运行 `tests/management/report.sh`，设置专用本地 PostgreSQL 和 OIT_SRC（含 7c31386），回环端口 39561。脚本临时组合 main b8b83c2，复用 #72 合成组织和真实 OIT 绑定、#128 事务登记、#120 任务夹具。总经理 manager、经理 lead、下级 worker、旁支 peer。worker 本人按号读取 AB，逐级路径只把金额汇总给总经理，直派路径越过经理。对照无关系派发、跳过父任务、错误轮次、旁人接收、上级本人直查及经理撤回后迟到汇报。未验真实人员关系、沙箱间传输、实际框架或员工渠道。

## 采购请财务核款（#8、#29 业务 6，部分验收）

在已提交分支按下文准备专用本地 PostgreSQL、OIT_SRC，运行 `tests/management/balance.sh`（回环 39568）。临时组合 main 998f1e9，oit-go ea08acb 负责真实在线只读，#263 225a0a4 测试签发使用同一合成账套。合成采购 procurement（manager）、财务 finance（worker）。仅测试宿主做进程内回送，无真实员工渠道、模型或跨沙箱传输。

财务签名批准的范围仅为 trial 的 ds_012、S1、单据日期从 2025-10-01 起且到期日不晚于 2026-01-31 的报表余额合计。财务本人通过独立 oit-tools 进程查询，取数前和本地交付时按原 ID 核对 Approved、任务、双方和展示。仅向指定采购方交付合计。独立浏览器 API 和 SQL 对照合成余额 10.0000。采购仍无直查权。未批、拒绝、取消、换接收人、改问是否已付、换供应商、取数后撤批或来源撤权都不交付。财务再次求助的请求仍待独立审批。

**指定账单核销分配（仅隔离测试）。** 在本仓库备有 #136 b6e73f7、相邻 oit-go 备有 #264 04b3cc7 和 #263 225a0a4 时运行 `tests/management/allocation.sh`。脚本在临时归档中组合候选，用独立 PostgreSQL、回环 API 和合成员工测试签发。财务本人的 C/flows 读取只采信约定供应商、分类、发生日期区间和原账单内 DB 动作 B 的可见行。合成账单 101（DC-10）由 API 与独立 SQL 逐字段核对，采购在本地仅收到 DB-11、第 2 行、20260102、分配金额 30.00。

取数和回送前均复核原请求、任务、签批展示及采购本人当前绑定与会话。待批、替换账单或接收方、同范围新请求未批均不取数。取数后撤批或采购解绑不回送。仅验证本次请求范围，未验证跨进程投递去重。正式映射仍为 unmapped，未注册工具，未接真实员工签发渠道。核销分配不证明实付、到账或结清。

**实际付款事实待接。** [ds_012 报表](https://github.com/hansonyu183/oit-go/blob/ea08acba9e6d05593c5d36a7763633fa7bd57b17/contracts/README.md)有起始月份和供应商分类限制，多引用可重复，不能代表未结应付。报表和 DX 未结数据都不能证明付款。需上游提供按财务本人现权、账套和原单标识查询关联付款及核销的只读能力，区分生效、作废、冲销和非付款抵扣，给出关联依据、日期、金额、币种与覆盖范围。无权或覆盖不全不得判作未付。需 B 发布对应只读工具后按该事实范围重新请批验收。

## 历史内容协作披露（#8、#14，隔离验收）

在专用 Docker 引擎按 [#89](https://github.com/hansonyu183/zagent/pull/89) 的 d28af43 构建 `za40:local`，设置 DOCKER_HOST 和只读 OIT_SRC，留出回环端口 39495。在已提交的 D 分支运行 `tests/management/history.sh`。脚本临时组合 d28af43，复用新轮次采集、原消息映射和受信检索，使用私有 PostgreSQL、断网 Freehand、回环合成推理、oit-go afb98ec 及 #263 225a0a4 测试签发。仅通过测试覆盖文件接入审批，不发布人员入口或修改 C 分支。

合成请求方 requester 和被请求方 buyer 分别登录 west。审批限定 AB-1 的指定会话、原消息和跟进轮次，约定只回送颜色。宿主按原请求复核 Approved，全文命中还须匹配指定定位才调用 CopyAB。仅本人可用 SummarizeAB 消费该副本。交付前重新按 Inbox.Read 核对该轮及继承来源，从原回复中仅提取约定字段。审批记录不含回复。模型归纳结果没有公开的字段提取接口，本例不从中取值。

验收对照待批、命中另一轮、换接收人、请求方按原 ID 直读和跨身份消费。提取后撤销审批或收窄 AB-1 可见范围均停止后续消费和交付。SQL 核对三条决定和保留的历史映射，来源 API 对照撤权，回环推理只额外消费一次获批跟进内容。仅一次本地交付，未验证原生长期记忆、正式员工审批渠道或跨沙箱交付。

## 父任务撤回

在权威库的默认读已提交事务中，新子批次用 `collaboration.RegisterChild(ctx, tx, parentID, actor, ref, checkDispatch)` 登记。宿主从认证上下文取父任务当前归属方 actor，本地拆分无需人员关系。跨 Agent 新派发必须提供受信目录的 CheckDispatch，缺失即拒绝。先在同一事务固定父 UUID、派发方和子批次，再向执行端放行。原登记不能改挂。审批按实际执行任务 UUID 建立。

受信宿主以原派发方（根任务为原 Agent）调用 `dispatch.Withdraw(ctx, db, actor, id)`。按父到子顺序锁定任务树，穿过已完成的中间节点，只对仍在途的任务登记撤回，同事务取消待批、撤销有效批准。此后 LockTask、Approved 和新子任务登记均不能放行。提交后逐批调用 Queue.Handle 的 cancel，失败或中断由宿主用同一身份和 UUID 重试，直至确认队列已停止。两步之间的执行准入依赖 A 侧 LockTask，回送依赖 C 侧 Approved。不会强杀进程或撤销已提交的业务操作。

### 通知持有执行句柄的宿主

保留原 Withdraw。需要本地通知的受信宿主改调 `dispatch.WithdrawAndNotify(ctx, db, actor, id, notify)`。撤回事务在原批次锁内记录 running 或 checking 的原轮次。只有明确提交成功才继续，先照常尝试队列取消，再同步调用 `notify(dispatch.Execution)`。取消出错仍通知已核准的在途轮次，调用方仍须处理原错误。回调应快速返回。排队、等待、已完成和其他任务不发执行中断通知。

C 按 Task（任务 UUID）、Batch（本库批次 ID）、Agent（原调度执行方）和 Attempt（该次领取轮次）完整匹配本地句柄，复核撤回后只中断该轮。不得仅凭 Agent、批次号或当前归属终止进程。提交结果未知不发通知。取消阻塞会延迟通知，重试可能重复，进程退出或句柄缺失可能漏达。未提供跨进程投递、持久补发或中断回执，实际终态由执行宿主对账。

## 定向验收

设置专用 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，OIT_SRC 指向干净的 oit-go 7c31386，确保回环 39551 空闲。运行 [tests/management/collaboration.sh](../tests/management/collaboration.sh)。隔离登录确认两名合成员工身份，经治理入口建立用户和独立 Agent。独立 Agent 无业务操作员。仅在夹具中更新负责人，直接调用内部决定方法。

经 Queue.Handle 执行 plan、signal、claim、wait，未执行实际业务。四种组合分别只接受一次并发批准。相同正文、同一计划的两个批次分别登记，跨批次使用批准失败。重连后重复登记保留原 ID 和暂停，另一批次不受影响。另核对取消、拒绝、负责人变化、错任务、撤销与解绑，最后由 psql 独立回读。未验证正式渠道、真实人员意图、#57 转交、快照恢复、跨框架执行或业务披露。

同一夹具通过本地拆分建立三层任务树。核对非派发方拒绝、等待及执行中的子任务和排队孙任务取消、批准失效、断开重连后重复撤回及迟到响应拒绝。已完成批次保留合成提交号和回执。用延迟触发器在提交时强制回滚，验证未发通知。成功时仅收到恢复后第二轮的四项标识，同 Agent 另一任务仍正常完成。未接跨 Agent 人员目录或真实执行器。
