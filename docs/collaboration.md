# 单次协作审批记录（#51 独立准备）

依据 [#8 决策](https://github.com/hansonyu183/zagent/issues/8#issuecomment-7791983037) 和 [#29](https://github.com/hansonyu183/zagent/issues/29)。仅在隔离平台库的治理、OIT 身份表及 scheduler.Schema就绪后执行 [collaboration.Schema](../internal/collaboration/schema.sql)。未注册服务、路由、调度或自动迁移。

## A 线任务登记和归属核对

本版只用于新建隔离库。已有 #120 恢复联验和 C 的旧夹具继续固定 [f47fd6e](https://github.com/hansonyu183/zagent/tree/f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7)，旧 Scope.Task 是文本，不能推断 UUID 或就地补齐。未变更调度、恢复和正式数据库。

- [BatchRef](../internal/collaboration/task.go) 的 Agent、Plan、Occurrence 取自权威库中被请求方承接任务的原调度批次。按 (agent, plan) 关联 scheduler_plans，再按 occurrence 精确区分同计划各次任务。事件用原 event，时间计划直接取库中 occurrence，不能由时间字符串重算。task 仅为正文。batch_id 仅在原库内核对，attempt 另由 A 校验。
- 首次登记由受信宿主在权威库事务中调用 `RegisterTask(ctx, tx, ref)`，从真实批次取得初始归属并生成 UUID。同一批次重复登记返回原记录，不重置暂停。宿主须在提交后保留原始三元组和 UUID。任务重试不另建审批，提交不明先按原记录对账。
- A 在已隔离旧执行端、权威库静止的恢复核对中用 `CurrentTask(ctx, tx, ref)`，支持现有只读可重复读事务。在线唤醒、领取改用同库读写事务中的 `LockTask(ctx, tx, ref)`，共享锁持有至事务结束。三个入口都返回 (Task, error)。只在无错误、ID 等于预先关联的 UUID、Owner 等于已鉴权领取方且 Paused 为 false 时继续其他核验。缺映射时不得在恢复库补登记。有 recovery_source 的库不能作为权威库。跨库读取本身不保证与另一个库的放行原子提交。
- `PauseTask(ctx, tx, id, owner)` 按当前归属设置任务暂停。Paused 独立于调度 waiting 和协作审批。暂停期间仍可处理待批，批准不会解除暂停，Approved 也不返回执行范围。A 仍负责租约、轮次、待批门禁、调度权限及已有结果核对。当前未接 A 的放行路径，单独调用调度器不会自动检查此表。

## #57 转交与 #52 联验

按 [#20](https://github.com/hansonyu183/zagent/issues/20#issuecomment-7793575300)，仅在新建隔离库验证管理员交接清单中的任务部分。使用本提交的 Schema，不对旧库就地升级。未注册网络路由。管理员鉴权、备份、封锁旧执行端和清单复核由上层负责，不能直接向 Agent 暴露转交入口。

管理员可在受保护的管理事务内用 `collaboration.PreviewTransfer(ctx, tx, spec)` 预览。与 Transfer 使用同一 TransferSpec 和行锁。管理事务按交接 UUID 串行，在默认读已提交隔离级别下等前一事务结束再读回执。返回的 TransferPreview 只含任务 UUID、待批请求 UUID 和 Committed。相同交接 ID 与相同选择已生效时，Committed 为真，展示原回执。换清单、重复选择或任务已不归原用户时整单冲突（409），接收人未启用或任一方为独立 Agent 时禁止转交（403）。不产生部分清单。

预览只读交接数据，管理操作照常审计。事务结束即释放锁，不预留交接 ID，不改变归属、暂停或审批状态。正式提交重新选择并核权。若须保证与先前展示完全一致，上层须在提交事务内对照实际 Manifest，变化时回滚并重新预览。范围仅限已登记的当前任务与相关待批，未检查重复定时计划、配置、附件、文件或记忆，预览不授予续办权。

**管理端核单与备份边界。** 仅在内部管理事务使用 `checkTransfer`。以原 TransferSpec 和预览响应的 X-Operation-ID 复核成功预览审计。审计状态只记阶段和 SHA-256，绑定交接 ID、双方、规范化选择和实际任务及待批 ID。变更拒绝。已提交时按原回执核对，跳过备份和再次交接。新清单核对通过只说明与预览一致，不能据此提交。复核锁只在当前事务有效。

按下方隔离环境分别运行 `ZA57_MODE=preflight tests/management/collaboration.sh` 和 `ZA57_MODE=selected tests/management/collaboration.sh`。前者在独立测试接线中验证管理员限制、换 ID 与待批变化冲突，再令真实 handover 因源环境不可用失败，核对失败审计、无成功备份、无交接且原两条仍待批。后者复用已有底层 Transfer 用例产生的回执，断开数据库连接后核对原预览和唯一交接记录。两次使用不同的新库，未验证备份成功后提交。

[handover](../internal/recovery/environment.go) 的 history.json 仅包含原 Agent、原计划和批次。[平台备份](../internal/recovery/database.go) 也未保存协作任务、审批和交接表数据。正式提交尚需受信备份方将原交接 ID、核对范围与可验证的转交前权威记录关联，支持按原 ID 查成功回执。旧备份不得覆盖当前审批权。未开放生产入口。

1. A 可复用 [collabfixture.New](../tests/management/collabfixture/fixture.go)，用 Batch 生成 bob 的 review/first 与 review/second 两次真实等待，Ask 将 buyer 的两个请求分别关联任务 UUID。保留原 BatchRef、任务及请求 ID，在此时取得转交前快照。在包含 A [#120](https://github.com/hansonyu183/zagent/pull/120) 的主线临时组合树，按 docs/recovery.md 将 tests/recovery/testdata/task.go 复制到 internal/scheduler，使用 `-tags collaboration`，在 New 返回后、首次任务登记前安装 scheduler.TaskSchema，确保登记时将任务 UUID 写入原批次。
2. 由受信管理员调用 [Transfer(ctx, tx, spec)](../internal/collaboration/transfer.go)，失败回滚。TransferSpec.ID 是首次提交前固定的交接 UUID，From=bob，To=alice。Tasks 为空且 All=false 表示没有任务，单选传第一个任务 UUID，All=true 且 Tasks 为空表示原用户全部已登记的当前任务。相同交接 ID 和清单重试回读原 Manifest，不能换清单。任务归属、交接暂停、仍待批请求的处理权及清单在同一事务提交。历史决定不迁移。独立 Agent 不随负责人名下任务转交。
3. 用原 BatchRef 向权威库调用 CurrentTask 或 LockTask。未选任务仍归 bob。选中任务提交后 Owner 为 alice，原任务 ID 不变，Paused 为 true。旧端即使持有快照也必须核对 Owner，不能凭批次 ID 恢复。用原请求 ID 核对 Review 和 Decide 仅新处理人有效。审批与任务按交接 ID 匹配，不能重用此前批准。
4. [内部接收确认](../internal/management/transfer.go) 使用接收人的在线 OIT 会话及明确的交接和任务 ID。仅覆盖同主账套、仅调度权限、处于 waiting 且无提交引用、进度和结果证据的合成批次。复核活动绑定和当前权限后只解除交接暂停。其他情况保留暂停，业务结果须另接权威核对。原有手动暂停、调度等待、协作批准和操作确认互不替代。

按下方环境设置执行 `tests/management/collaboration.sh transfer`，回环端口 39557。四个独立库用实际管理登录、管理员保护及审计事务，进程内发起请求。仅文件的空任务清单、单任务、全部任务分别迁移 0、1、2 条待批。丢回执后重连按原 ID 复查。另用 `ZA57_MODE=withdraw tests/management/collaboration.sh` 单测两项子任务转交。一项批准并接收，一项仍待批。原派发方撤回父任务，登记提交即排除两项任务，即使队列尚未取消也拒绝接收确认、旧新审批人决定及先前批准的回送。原清单重放只读历史，不能恢复当前任务。独立 psql 回读有效暂停以 collaboration_current_tasks 为准。未复制文件、记忆，未执行原用户归档、正式人员渠道、业务核验、调度放行或历史快照恢复。

### A 侧续办事务核验

A 在权威库事务内先按原 Agent、计划、occurrence 和批次锁定调度记录（FOR UPDATE），核对批次绑定的任务 UUID。用受信接收方身份和本次交接 ID 调用 `collaboration.LockAcceptedTransfer(ctx, tx, transferID, taskID, owner, batchID, attempt)`。传原批次 ID（int64）及原等待轮次（int）。该调用已锁定当前任务、计划与批次，无需再调用 LockTask。仅当前交接已接收、归属匹配、未暂停或撤回且仍为确认时的干净等待轮次才通过。交接被替代即失效，即使再转回同一人也不可复用。任何错误都回滚。

通过只证明交接与等待点。A 仍需在同一事务复核接收人现权、结果和去重，负责租约及新轮次绑定。不要把本调用用作领取、业务授权或一次性消费。独立库运行 `ZA57_MODE=selected tests/management/collaboration.sh` 验同人再次接收和并发锁，`ZA57_MODE=withdraw tests/management/collaboration.sh` 验撤回提交后、队列取消前拒绝。

### 转交与逐级汇报

在已提交的分支运行 `tests/management/report.sh transfer`，沿用下文汇报验收的隔离数据库及 OIT_SRC，使用回环端口 39562 和 main 998f1e9。合成人员关系下，先用下级本人可读的 AB 验证逐级汇报，再一次转交经理的在途和等待任务。该基准不含续办调度，汇报两端只接受从未转交的任务。即使转回原经理并确认接收，旧等待轮次也不能再接收下级汇报。旧经理不能收发，接收方不能借原轮次回送，未转交的直派仍能回送。接收方只能确认无进度、无结果的等待点，确认后仍无该 AB 的平台和来源读权。

上述固定 #120 基准的 resume 以原 Agent、批次和 attempt 定位。原 Agent 已失去任务归属（403），接收方名下没有该批次（409），原记录仍等待。该对照只验证原路径隔离。

用 `tests/management/report.sh resume` 单独临时组合 A #133 662bcdf，回环端口 39569，使用 collaboration,transfer 构建标签。仅合成调度任务，按上述交接核验接入 ResumeTransfer。SQL 核对原批次和交接 ID，新轮次使用接收执行方。按 #7、#20，接收人确认并由 A 续办、领取新轮次后，仅向原登记且未转交的直接父任务回送宿主已限定的结果。源批次 executor 必须等于当前归属，execution_transfer 必须等于本次交接 ID。双方主绑定与治理身份一致且当前仍获权。旧执行人、旧轮次、旁支、任一方停用绑定或失去调度权限均拒绝，撤回后原先可交付的同一轮也拒绝。未转交任务仍可汇报。撤回按原批次取消，通知只匹配实际执行方和领取轮次。未验证框架中断或业务执行。

### 只验带签名的转交

按下方隔离环境设置，指定包含 oit-go #263 固定提交 225a0a4 的 OIT_SRC，单独执行 `tests/management/collaboration.sh signed-transfer`，使用回环端口 39557。批次在原 Agent 第二轮领取后登记协作，只保留合成租约，不启动框架。签发夹具先后用 manager、worker 两个独立会话和同一临时签发密钥。原证明在转交前核验成功后回滚，保持待批。管理员转交后，原请求与任务 ID 保留，展示只变更被请求方。原证明对旧、新展示均须拒绝。接收人重读并签发新证明后才批准，交接仍暂停。原派发方撤回，通知须匹配原任务 UUID、批次、原执行方和第二轮 attempt。实际中断、真实员工渠道和生产信任配置不在本次验证内。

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

- 以宿主已认证的两个轮次调用 [dispatch.DeliverReport(ctx, tx, from, to, deliver)](../internal/dispatch/report.go)。使用主线 #120 的批次 UUID 绑定及 collaboration 构建标签。来源为有效执行轮次，目标为在执行或等待的直接父任务。核对任务、实际执行方、批次、轮次、主绑定、暂停、撤回和现行平台权限。不得用组织头衔指定接收者。任务转交后旧执行方和新归属不能借原轮次继续汇报。
- 执行宿主负责取得合法来源结果、核对协作范围和业务操作确认，并绑定回调与接收上下文。只在锁内做短时本地交付，不跨网络或模型调用持锁。经理收到后自行汇总，以自身轮次重新判断下一跳。平台不收业务正文或员工凭证，不发放直查权限。回调未提供持久投递、跨进程收件箱或故障去重。
- 在已提交的本分支运行 `tests/management/report.sh`，设置专用本地 PostgreSQL 和 OIT_SRC（含 7c31386），回环端口 39561。脚本临时组合 main b8b83c2，复用 #72 合成组织和真实 OIT 绑定、#128 事务登记、#120 任务夹具。总经理 manager、经理 lead、下级 worker、旁支 peer。worker 本人按号读取 AB，逐级路径只把金额汇总给总经理，直派路径越过经理。对照无关系派发、跳过父任务、错误轮次、旁人接收、上级本人直查及经理撤回后迟到汇报。未验真实人员关系、沙箱间传输、实际框架或员工渠道。

## 父任务撤回

在权威库的默认读已提交事务中，新子批次用 `collaboration.RegisterChild(ctx, tx, parentID, actor, ref, checkDispatch)` 登记。宿主从认证上下文取父任务当前归属方 actor，本地拆分无需人员关系。跨 Agent 新派发必须提供受信目录的 CheckDispatch，缺失即拒绝。先在同一事务固定父 UUID、派发方和子批次，再向执行端放行。原登记不能改挂。审批按实际执行任务 UUID 建立。

受信宿主以原派发方（根任务为原 Agent）调用 `dispatch.Withdraw(ctx, db, actor, id)`。按父到子顺序锁定任务树，穿过已完成的中间节点，只对仍在途的任务登记撤回，同事务取消待批、撤销有效批准。此后 LockTask、Approved 和新子任务登记均不能放行。提交后逐批调用 Queue.Handle 的 cancel，失败或中断由宿主用同一身份和 UUID 重试，直至确认队列已停止。两步之间的执行准入依赖 A 侧 LockTask，回送依赖 C 侧 Approved。不会强杀进程或撤销已提交的业务操作。

### 通知持有执行句柄的宿主

保留原 Withdraw。需要本地通知的受信宿主改调 `dispatch.WithdrawAndNotify(ctx, db, actor, id, notify)`。撤回事务在原批次锁内记录 running 或 checking 的原轮次。只有明确提交成功才继续，先照常尝试队列取消，再同步调用 `notify(dispatch.Execution)`。取消出错仍通知已核准的在途轮次，调用方仍须处理原错误。回调应快速返回。排队、等待、已完成和其他任务不发执行中断通知。

C 按 Task（任务 UUID）、Batch（本库批次 ID）、Agent（该轮实际执行方）和 Attempt（该次领取轮次）完整匹配本地句柄，复核撤回后只中断该轮。转交续办环境须使用上述双标签组合。锁内按批次 executor 定位，未换执行方时用原 agent。不得仅凭 Agent、批次号或当前归属终止进程。提交结果未知不发通知。取消阻塞会延迟通知，重试可能重复，进程退出或句柄缺失可能漏达。未提供跨进程投递、持久补发或中断回执，实际终态由执行宿主对账。

## 定向验收

设置专用 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，OIT_SRC 指向干净的 oit-go 7c31386，确保回环 39551 空闲。运行 [tests/management/collaboration.sh](../tests/management/collaboration.sh)。隔离登录确认两名合成员工身份，经治理入口建立用户和独立 Agent。独立 Agent 无业务操作员。仅在夹具中更新负责人，直接调用内部决定方法。

经 Queue.Handle 执行 plan、signal、claim、wait，未执行实际业务。四种组合分别只接受一次并发批准。相同正文、同一计划的两个批次分别登记，跨批次使用批准失败。重连后重复登记保留原 ID 和暂停，另一批次不受影响。另核对取消、拒绝、负责人变化、错任务、撤销与解绑，最后由 psql 独立回读。该审批测试未验证正式渠道、真实人员意图、快照恢复、跨框架执行或业务披露。

同一夹具通过本地拆分建立三层任务树。核对非派发方拒绝、等待及执行中的子任务和排队孙任务取消、批准失效、断开重连后重复撤回及迟到响应拒绝。已完成批次保留合成提交号和回执。用延迟触发器在提交时强制回滚，验证未发通知。成功时仅收到恢复后第二轮的四项标识，同 Agent 另一任务仍正常完成。未接跨 Agent 人员目录或真实执行器。
