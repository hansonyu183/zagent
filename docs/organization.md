# 主账套组织与应付监控（#48）

[组织契约 #19](https://github.com/hansonyu183/zagent/issues/19) · [人员变化 #5](https://github.com/hansonyu183/zagent/issues/5) · [验收 #48](https://github.com/hansonyu183/zagent/issues/48) · [绑定与授权](oit-identity.md)

## 真实来源边界

管理服务 cmd/zagent 启动时初始化组织目录。管理端不保存 OIT 密码或离线组织凭证，冷启动等待已配置 OIT_ADMIN 的 POST /sessions 登录。该会话连接后立即刷新，此后每五分钟及同账套用户连接时刷新。重登替换定时任务，退出该会话或过期后停止。普通用户只触发信号，不接收目录。管理员仍通过 POST /governance/sync 提交空对象手动刷新，响应 created 为本次新增的候选数。首次连接前先登记专属账号和已有用户的关联，见[治理说明](governance.md)。

按 oit-go 43631b0 的[管理员目录](https://github.com/hansonyu183/oit-go/blob/43631b0/internal/store/browser_system.go)和[员工资料](https://github.com/hansonyu183/oit-go/blob/43631b0/internal/store/master.go)读取。

- 浏览器模型 28 的 GET /api/v1/mup/mup_user/users 需要该账套目录读取权。仅此未分页操作员目录决定同步成员。A 启用，B、D 停用，未识别状态拒绝发布。重新启用不自动恢复旧授权。
- 同一会话从启用 masterData 的 GET /api/v1/pdu/app_dept_emp/employees 按 next 分页，要求 app_dept_emp 的 A 权限。只按同账套 emp_id 补充可见员工的部门、岗位及离职事实。未获权、分页失败或未匹配均保持资料未知。按用户决定，员工 state 对应 app_emp.stop_flag，Y 即离职。组织资料不覆盖治理模板。
- 主账套直属关系待 oit-go 正式发布。需要授权账套、操作员、上级操作员或明确无上级或未知、完整性及一致分页标记。不能从部门、岗位、组织单元或缺行推断。无人登录时持续拉取还需要受信只读授权及其撤销约定。

- [应付未结查询](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/store/party.go) 在 partyLedgers 开启时核 ebm_rep.pay 的 A 权限与对象范围。[授权 v1](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/agent-grants.md) 只允许身份和受限 AB 读取，未提供离线应付查询或按收件人复核范围的授权。不会以管理员、负责人或其他账套代办。

## 独立规则

[organization](../internal/organization) 由[管理端](../internal/management/organization.go)调用。拉取和快照发布按账套串行，本地停用与快照在同一事务提交。提交后用 #39 已有的待撤销标记按绑定重试上游撤销。管理端不持有工具签发密钥，存在待撤销授权时本地已阻断，上游撤销仍须由持有该能力的工具服务完成。使用现有治理目录同步候选，不自动启用。CheckDispatch 只核新派发及新子任务的人员关系，双方须已启用且主账套绑定有效、同账套，允许跨级。在来源未确认期间，保守要求链路终止于明确顶级，已知直属但其上层未知时也暂不开放，待业务确认。缺行保留上次资料供比对，暂停相关新派发。拒绝错账套、重复、冲突或环路快照。源不可用保留旧快照并暂停派发，超过五分钟亦暂停。

| 事实 | 独立处理 |
| --- | --- |
| 上级未知或找不到 | 记录异常，依赖该链路的新派发暂停 |
| 调岗 | 保留 Agent 身份，按新关系判断，记录 transfer 供后续复核。未用部门编码直接授予平台权限 |
| 员工资料不可见、操作员缺行 | 前者待核，后者记录 missing，均不触发离职 |
| 操作员明确停用 | 仅停对应绑定，撤销失败保留待办，下次成功同步重试 |
| 正式离职 | 主账套用户的员工停用标志 Y 触发停用，保留任务和交接记录，暂停其负责的独立 Agent。非主账套员工状态不触发全局离职 |

异常和人员变化保存在平台库 org_events。既有任务不能按旧业务权续办，也不能仅因关系变化而撤回。实际管理员通知、调岗后的权限和记忆复核、归档交接、负责人重指及恢复尚未接线。

## 在途任务与交接

受信宿主完成协作登记、领取和 submit 提交后，用原 TaskAttempt 调用 Directory.RunTask，传入该宿主共用的 freehandhost.TaskRuns。运行前、运行中每秒及成功返回前核验人员、原任务归属、批次租约和调度权限。失效或核验失败时取消本次运行并等待原生回执，未知结果仍须核实。下一动作或延迟回送前重新调用 Directory.CheckAttempt，另外核验具体操作、批准和收件人。轮询不保证瞬间中断，不能撤销已发生的外部动作。

停用保留原任务和提交引用。独立 Agent 在负责人交接期间由人员门禁暂停，不修改协作任务的撤回或暂停标志。仅有临时组合树接入了 #122 的任务登记与核验，缺失该适配时调度器拒绝协作任务。

隔离复跑使用 [协作环境](../tests/rpc/collaboration.md) 的 Codex 回环镜像 za49:host-codex，独占引擎和 alice、bot 两个空的 256 MiB 配额卷，保留本机回环端口 18737 给合成账套。设置 ZAGENT_SOCKET 和指向干净 7c31386 检出的 OIT_SRC，在干净的仓库根目录执行 python3 -B -m tests.oit.inflight。合成离职事件只验证宿主联动，正式连接与手动刷新由管理服务负责。

## 业务 4 的在线准备边界

受信宿主启动 `oit-tools -monitor-online agent ledger operator plan recipient recipient-operator`，以私有标准输入逐次提交 #47 领取的 Batch、账套当前业务日 Day（YYYYMMDD）及 Monitor、Recipient 两份浏览器登录信封（同 [OIT 登录目录](oit-identity.md)）。计划与双方主账套身份由宿主固定，不解析任务文本。每批按执行时现权查询，不重建历史余额。

查询前后查验计划、定时批次、预定时间、领取次数、租约、平台工具权限和交接记录。负责人正式离职后仅重新启用独立 Agent 仍不可用。监控专属操作员与指定用户须分别通过登录目录、当前绑定、会话与 CSRF 检查。复用主线 ebm.pay.DX.bills 分页读取当前未结，仅双方可见且内容一致、有效到期日早于业务日的正余额触发候选。到期当天、日期缺失、已结、贷余和单方可见均不触发。普通在线工具仍限本人，不开放专属身份明细。

仅在 #47 接受原批次 wait 后，私有输出返回 pending 或 no-match。两者均以相同的中性进度暂停，不保存提醒正文、不标记完成。拒绝或不可核时不交付、不代替调度端处理租约。pending 不能作为后续发送凭据。无离线应付与收件人范围核验、渠道授权和投递契约时，不唤醒沙箱、不发送、不开放明细。

## 隔离回归

按[隔离环境要求](oit-identity.md)运行 `tests/oit/identity.sh monitor`，另用 `ZA48_REVOKE=monitor tests/oit/identity.sh monitor` 验证监控方撤权。macOS arm64、Go 1.26.6、PostgreSQL 18.4、oit-go 7c31386 干净构建。每轮新建隔离合成账套。

- TestMonitorBatches 通过真实 #47 Queue 重复 tick，三批漏跑各自命中并暂停，第四批缩小交集后无匹配，第五批撤销一方 OIT 权限后停止。独立服务 API 和 SQL 核对合成账单 26 的余额 37.25，回读批次状态并拒绝旧尝试、身份互换及重放。仅为在线独立验证，未验真实停机唤醒和微信送达。
- 设 PGHOST 指向隔离实例，ZA39_DATABASE 指向新建的空库，执行 `go test -count=1 -race -run '^TestOrganization$' ./internal/organization`。用合成组织输入验证人员变化、过期暂停及撤销失败保留待办。未计为真实组织同步或离职。#50 渠道及完整 #29 业务 4 联验仍待完成。

## #51 受信宿主的人员关系核验

C/D 在权威库使用[调度器事件登记入口](scheduler.md)。actor 取自已认证的父任务当前归属方，ref 固定目标 Agent、事件计划和原事件。子任务示例使用 #122 的 RegisterChild。

```go
err := queue.SignalTask(ctx, ref.Agent, ref.Plan, ref.Occurrence, func(tx pgx.Tx) (string, error) {
    task, err := collaboration.RegisterChild(ctx, tx, parent.ID, actor, ref, organization.CheckDispatchIn(tx))
    return task.ID, err
})
```

CheckDispatchIn 与 Directory.CheckDispatch 共用同一关系判定。跨人员登记使用传入事务按双方有效主绑定锁定同一账套的组织快照，直到提交或回滚。无需调用方提供账套或额外开启事务。仅在 SignalTask 成功返回后使用登记结果，提交未知时按原三元组对账。已登记任务继续核验归属和业务现权，不重新套用新派发关系。

### 隔离组合

在专用本机 PostgreSQL 上设置 PGHOST=127.0.0.1、PGPORT 和测试登录环境，预留回环 39558。OIT_SRC 指向含 7c31386 的本地仓库，ZAgent 需已有 #122 的 5f80bd3 对象。运行 `tests/oit/dispatch.sh`。脚本取已提交 HEAD 和固定候选的临时组合，复用 #120 的 TaskSchema、CheckTask 及 #47 实际事件计划。四名合成用户分别在线登录，人员上下级由合成快照提供，不代表已接入权威人员来源。

SQL 独立核对父子 UUID、派发人、执行人及原批次。直属与跨级可登记，无关系和调岗后的旧上级被拒，回滚后任务和批次都不存在。新上级可登记。调岗前的任务继续用执行人本人的在线会话核对 AB-1，与独立 API 及 SQL 比对。撤销来源权限后另一旧任务被拒且不返回明细，撤销平台工具权限后新任务不可领取。上下级关系不授予查询权。

[调度并发证据](scheduler.md)沿用 #128。TestOrganization 另用独立连接验证关系核验后不能抢占快照写锁。#122 仅在临时组合中使用，未接生产派发、真实人员同步、汇报审批、撤回或转交。
