# 单次协作审批记录（#51 独立准备）

依据 [#8 决策](https://github.com/hansonyu183/zagent/issues/8#issuecomment-7791983037) 和 [#29](https://github.com/hansonyu183/zagent/issues/29)。仅在隔离平台库的治理、OIT 身份表及 scheduler.Schema就绪后执行 [collaboration.Schema](../internal/collaboration/schema.sql)。未注册服务、路由、调度或自动迁移。

## A 线任务登记和归属核对

本版只用于新建隔离库。已有 #120 恢复联验和 C 的旧夹具继续固定 [f47fd6e](https://github.com/hansonyu183/zagent/tree/f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7)，旧 Scope.Task 是文本，不能推断 UUID 或就地补齐。未变更调度、恢复和正式数据库。

- [BatchRef](../internal/collaboration/task.go) 的 Agent、Plan、Occurrence 取自权威库中被请求方承接任务的原调度批次。按 (agent, plan) 关联 scheduler_plans，再按 occurrence 精确区分同计划各次任务。事件用原 event，时间计划直接取库中 occurrence，不能由时间字符串重算。task 仅为正文。batch_id 仅在原库内核对，attempt 另由 A 校验。
- 首次登记由受信宿主在权威库事务中调用 `RegisterTask(ctx, tx, ref)`，从真实批次取得初始归属并生成 UUID。同一批次重复登记返回原记录，不重置暂停。宿主须在提交后保留原始三元组和 UUID。任务重试不另建审批，提交不明先按原记录对账。
- A 在已隔离旧执行端、权威库静止的恢复核对中用 `CurrentTask(ctx, tx, ref)`，支持现有只读可重复读事务。在线唤醒、领取改用同库读写事务中的 `LockTask(ctx, tx, ref)`，共享锁持有至事务结束。三个入口都返回 (Task, error)。只在无错误、ID 等于预先关联的 UUID、Owner 等于已鉴权领取方且 Paused 为 false 时继续其他核验。缺映射时不得在恢复库补登记。有 recovery_source 的库不能作为权威库。跨库读取本身不保证与另一个库的放行原子提交。
- `PauseTask(ctx, tx, id, owner)` 按当前归属设置任务暂停。Paused 独立于调度 waiting 和协作审批。暂停期间仍可处理待批，批准不会解除暂停，Approved 也不返回执行范围。A 仍负责租约、轮次、待批门禁、调度权限及已有结果核对。当前未接 A 的放行路径，单独调用调度器不会自动检查此表。

## #57 转交与 #52 联验

按 [#20](https://github.com/hansonyu183/zagent/issues/20#issuecomment-7793575300)，仅在新建隔离库验证管理员交接清单中的任务部分。使用本提交的 Schema，不对旧库就地升级。未注册网络路由。管理员鉴权、预览、备份、封锁旧执行端和清单复核由上层负责，不能直接向 Agent 暴露转交入口。

1. A 可复用 [collabfixture.New](../tests/management/collabfixture/fixture.go)，用 Batch 生成 bob 的 review/first 与 review/second 两次真实等待，Ask 将 buyer 的两个请求分别关联任务 UUID。保留原 BatchRef、任务及请求 ID，在此时取得转交前快照。在包含 A [#120](https://github.com/hansonyu183/zagent/pull/120) 的主线临时组合树，按 docs/recovery.md 将 tests/recovery/testdata/task.go 复制到 internal/scheduler，使用 `-tags collaboration`，在 New 返回后、首次任务登记前安装 scheduler.TaskSchema，确保登记时将任务 UUID 写入原批次。
2. 由受信管理员调用 [Transfer(ctx, tx, spec)](../internal/collaboration/transfer.go)，失败回滚。TransferSpec.ID 是首次提交前固定的交接 UUID，From=bob，To=alice。Tasks 为空且 All=false 表示没有任务，单选传第一个任务 UUID，All=true 且 Tasks 为空表示原用户全部已登记的当前任务。相同交接 ID 和清单重试回读原 Manifest，不能换清单。任务归属、交接暂停、仍待批请求的处理权及清单在同一事务提交。历史决定不迁移。独立 Agent 不随负责人名下任务转交。
3. 用原 BatchRef 向权威库调用 CurrentTask 或 LockTask。未选任务仍归 bob。选中任务提交后 Owner 为 alice，原任务 ID 不变，Paused 为 true。旧端即使持有快照也必须核对 Owner，不能凭批次 ID 恢复。用原请求 ID 核对 Review 和 Decide 仅新处理人有效。审批与任务按交接 ID 匹配，不能重用此前批准。
4. [内部接收确认](../internal/management/transfer.go) 使用接收人的在线 OIT 会话及明确的交接和任务 ID。仅覆盖同主账套、仅调度权限、处于 waiting 且无提交引用、进度和结果证据的合成批次。复核活动绑定和当前权限后只解除交接暂停。其他情况保留暂停，业务结果须另接权威核对。原有手动暂停、调度等待、协作批准和操作确认互不替代。

按下方环境设置执行 `tests/management/collaboration.sh transfer`，回环端口 39557。四个独立库用实际管理登录、管理员保护及审计事务，进程内发起请求。仅文件的空任务清单、单任务、全部任务分别迁移 0、1、2 条待批。丢回执后重连按原 ID 复查。另用 `ZA57_MODE=withdraw tests/management/collaboration.sh` 单测两项子任务转交。一项批准并接收，一项仍待批。原派发方撤回父任务，登记提交即排除两项任务，即使队列尚未取消也拒绝接收确认、旧新审批人决定及先前批准的回送。原清单重放只读历史，不能恢复当前任务。独立 psql 回读有效暂停以 collaboration_current_tasks 为准。未复制文件、记忆，未执行原用户归档、正式人员渠道、业务核验、调度放行或历史快照恢复。

## 受信宿主调用

[internal/collaboration](../internal/collaboration/request.go) 各入口的前两个参数为 ctx 和调用者持有的 pgx.Tx。下列身份由宿主逐次核实。不得从模型、沙箱或请求正文读取调用者身份。员工决定还须有绑定本次请求 ID 和动作的明确意图证明，本包只校验当前绑定和处理资格，不签发或验证渠道证明。

1. 用 `Ask(ctx, tx, requester, responder, task.ID, scope)` 取得新 ID，与登记一起提交。collaboration_requests.task_id 外键指向 collaboration_tasks.id，responder 必须和当前任务归属一致。Request.TaskID 随审批摘要返回。范围描述目的、工作、数据类别、操作和预计结果，直接接收方固定为请求 Agent。只保存脱敏描述，禁止写入凭证、原单、记忆或实际结果。再求助另建请求。提交未知时先对账，不盲目重建。
2. `Review(ctx, tx, id, user)` 仅让当前审批人查看待批摘要。user 是已核验的 oit.Identity。用户 Agent 由本人处理，独立 Agent 由当前负责人处理。当前负责人取自治理记录，不推断上下级。待批无超时，负责人变更不改 ID。审批摘要必须显示请求方身份、请求时部门及完整范围。Department 为空时明确显示“部门未登记”，不得推断为直属公司或补造人员关系。展示后结束事务，不跨人员等待持锁。
3. `Decide(ctx, tx, id, user, decision)` 复核处理资格。仅 pending 可转 approved 或 rejected。批准只改变审批状态，不启动或恢复执行。原请求 Agent 可用 `Cancel(ctx, tx, id, requester)` 结束待批。原批准人可用 `Revoke(ctx, tx, id, user)` 撤销批准，停止后续工作，已完成业务不回滚。
4. C 每步及回送前用 `Approved(ctx, tx, id, task.ID, responder)` 核对原任务、被请求方和现行状态。仅返回固定范围，重复读取不代表领取任务。失败或结果未知时停止。实际执行仍须独立核对来源现权、工具策略、#46 操作确认和返回内容。协作批准不授予读取记忆或 OIT 的权限。
5. A 可在隔离库保存待批时点，随后改变负责人、决定或撤销，按原 ID 对照当前权威库的 Review、Decide 和 Approved。独立 SQL 核对 collaboration_requests 的 state、decided_by、decided_at、stopped_at。恢复旧副本本身不能证明当前授权。审批表引用治理身份，正式接入前须与 A 协调历史留存与删除检查。

## 父任务撤回

在权威库的默认读已提交事务中，新子批次用 `collaboration.RegisterChild(ctx, tx, parentID, actor, ref, checkDispatch)` 登记。宿主从认证上下文取父任务当前归属方 actor，本地拆分无需人员关系。跨 Agent 新派发必须提供受信目录的 CheckDispatch，缺失即拒绝。先在同一事务固定父 UUID、派发方和子批次，再向执行端放行。原登记不能改挂。审批按实际执行任务 UUID 建立。

受信宿主以原派发方（根任务为原 Agent）调用 `dispatch.Withdraw(ctx, db, actor, id)`。按父到子顺序锁定任务树，穿过已完成的中间节点，只对仍在途的任务登记撤回，同事务取消待批、撤销有效批准。此后 LockTask、Approved 和新子任务登记均不能放行。提交后逐批调用 Queue.Handle 的 cancel，失败或中断由宿主用同一身份和 UUID 重试，直至确认队列已停止。两步之间的执行准入依赖 A 侧 LockTask，回送依赖 C 侧 Approved。不会强杀进程或撤销已提交的业务操作。

## 定向验收

设置专用 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，OIT_SRC 指向干净的 oit-go 7c31386，确保回环 39551 空闲。运行 [tests/management/collaboration.sh](../tests/management/collaboration.sh)。隔离登录确认两名合成员工身份，经治理入口建立用户和独立 Agent。独立 Agent 无业务操作员。仅在夹具中更新负责人，直接调用内部决定方法。

经 Queue.Handle 执行 plan、signal、claim、wait，未执行实际业务。四种组合分别只接受一次并发批准。相同正文、同一计划的两个批次分别登记，跨批次使用批准失败。重连后重复登记保留原 ID 和暂停，另一批次不受影响。另核对取消、拒绝、负责人变化、错任务、撤销与解绑，最后由 psql 独立回读。该审批测试未验证正式渠道、真实人员意图、快照恢复、跨框架执行或业务披露。

同一夹具通过本地拆分建立三层任务树。核对非派发方拒绝、等待及执行中的子任务和排队孙任务取消、批准失效、断开重连后重复撤回及迟到响应拒绝。已完成批次保留合成提交号和回执。未接跨 Agent 人员目录或真实执行器。
