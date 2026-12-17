# 单次协作审批记录（#51 独立准备）

依据 [#8 决策](https://github.com/hansonyu183/zagent/issues/8#issuecomment-7791983037) 和 [#29](https://github.com/hansonyu183/zagent/issues/29)。仅在隔离平台库的治理、OIT 身份表就绪后执行 [collaboration.Schema](../internal/collaboration/schema.sql)。未注册服务、路由、调度或自动迁移。

## 受信宿主调用

[internal/collaboration](../internal/collaboration/request.go) 各入口的前两个参数为 ctx 和调用者持有的 pgx.Tx。下列身份由宿主逐次核实。不得从模型、沙箱或请求正文读取调用者身份。员工决定还须有绑定本次请求 ID 和动作的明确意图证明，本包只校验当前绑定和处理资格，不签发或验证渠道证明。

1. 用 `Ask(ctx, tx, requester, responder, scope)` 取得新 ID，与原任务关联后一起提交。原任务标识、来源取自受信任务记录。范围描述目的、工作、数据类别、操作和预计结果，直接接收方固定为请求 Agent。只保存脱敏描述，禁止写入凭证、原单、记忆或实际结果。再求助另建请求。提交未知时先对账，不盲目重建。
2. `Review(ctx, tx, id, user)` 仅让当前审批人查看待批摘要。user 是已核验的 oit.Identity。用户 Agent 由本人处理，独立 Agent 由当前负责人处理。当前负责人取自治理记录，不推断上下级。待批无超时，负责人变更不改 ID。审批摘要必须显示请求方身份、请求时部门及完整范围。Department 为空时明确显示“部门未登记”，不得推断为直属公司或补造人员关系。展示后结束事务，不跨人员等待持锁。
3. `Decide(ctx, tx, id, user, decision)` 复核处理资格。仅 pending 可转 approved 或 rejected。仅首次批准成功时可在同一事务登记执行任务，按审批 ID 去重，提交前不得启动。原请求 Agent 可用 `Cancel(ctx, tx, id, requester)` 结束待批。原批准人可用 `Revoke(ctx, tx, id, user)` 撤销批准，停止后续工作，已完成业务不回滚。
4. C 每步及回送前用 `Approved(ctx, tx, id, task, responder)` 核对原任务、被请求方和现行状态。仅返回固定范围，重复读取不代表领取任务。失败或结果未知时停止。实际执行仍须独立核对来源现权、工具策略、#46 操作确认和返回内容。协作批准不授予读取记忆或 OIT 的权限。
5. A 可在隔离库保存待批时点，随后改变负责人、决定或撤销，按原 ID 对照当前权威库的 Review、Decide 和 Approved。独立 SQL 核对 collaboration_requests 的 state、decided_by、decided_at、stopped_at。恢复旧副本本身不能证明当前授权。审批表引用治理身份，正式接入前须与 A 协调历史留存与删除检查。

## 定向验收

设置专用 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，OIT_SRC 指向干净的 oit-go 7c31386，确保回环 39551 空闲。运行 [tests/management/collaboration.sh](../tests/management/collaboration.sh)。隔离登录确认两名合成员工身份，经治理入口建立用户和独立 Agent。独立 Agent 无业务操作员。仅在夹具中更新负责人，直接调用内部决定方法。

四种组合分别只接受一次并发批准。另核对取消、拒绝、负责人变化、错任务、撤销与解绑，最后由 psql 独立回读。未验证正式渠道、真实人员意图、#57 转交、快照恢复、任务树、跨框架执行或业务披露。
