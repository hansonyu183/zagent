# 主账套组织与应付监控（#48 独立验证）

[组织契约 #19](https://github.com/hansonyu183/zagent/issues/19) · [人员变化 #5](https://github.com/hansonyu183/zagent/issues/5) · [验收 #48](https://github.com/hansonyu183/zagent/issues/48) · [绑定与授权](oit-identity.md)

## 真实来源边界

2026-12-17，按总控转交的上游核查结论和以下隔离证据，**尚无权威人员直属关系或正式离职事实**。两项均待业务确认。ZAgent 未接入生产，未添加推测的外部路由或人工维护关系的入口。

- oit-go [管理员用户目录](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/store/browser_system.go#L17) 返回操作员、员工编号、组织单元编号和账号状态等。实测 11 个字段，没有直属上级、明确无上级或离职事实。
- [员工、部门与组织单元](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/store/master.go#L74-L104) 的 dept_id、parent_dept_id、parent_unit_id、post_id 无法确定人员汇报关系。创建人、岗位、部门、负责人和公司直属均不能推导上级或顶级。缺员工编号时归属待核。
- [应付未结查询](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/store/party.go) 在 partyLedgers 开启时核 ebm_rep.pay 的 A 权限与对象范围。[授权 v1](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/agent-grants.md) 只允许身份和受限 AB 读取，未提供离线应付查询或按收件人复核范围的授权。不会以管理员、负责人或其他账套代办。

## 独立规则

[organization](../internal/organization) 的 Source 只定义可信进程内的归一化输入，现仅由测试提供。Run 启动时刷新并每五分钟重复。为连接和管理员手动刷新预留 Refresh，尚未接线。拉取和快照发布按账套串行，本地停用与快照在同一事务提交。提交后用 #39 已有的待撤销标记按绑定重试上游撤销。使用现有治理目录同步候选，不自动启用。CheckDispatch 只核新派发及新子任务的人员关系，双方须已启用且主账套绑定有效、同账套，允许跨级。在来源未确认期间，保守要求链路终止于明确顶级，已知直属但其上层未知时也暂不开放，待业务确认。缺行保留上次资料供比对，暂停相关新派发。拒绝错账套、重复、冲突或环路快照。源不可用保留旧快照并暂停派发，超过五分钟亦暂停。

| 事实 | 独立处理 |
| --- | --- |
| 上级未知或找不到 | 记录异常，依赖该链路的新派发暂停 |
| 调岗 | 保留 Agent 身份，按新关系判断，记录 transfer 供后续复核。未用部门编码直接授予平台权限 |
| 员工档案停用、目录缺行 | 分别记录 employee-review、missing，均不触发离职 |
| 操作员明确停用 | 仅停对应绑定，撤销失败保留待办，下次成功同步重试 |
| 正式离职 | 仅合成独立事实 ConfirmedDeparture 触发主账套用户停用，保留记录，暂停该用户负责的独立 Agent。当前无真实来源 |

异常和人员变化保存在平台库 org_events。既有任务不能按旧业务权续办，也不能仅因关系变化而撤回。实际管理员通知、调岗后的权限和记忆复核、任务停止、归档交接、负责人重指及恢复尚未接线。

PrepareReminder 在查询前后检查双方启用状态及交接记录。原负责人离职后仅重新启用独立 Agent 不能恢复本模块权限，仍须更换负责人。底层 [PayableDetails](../internal/oit/payables.go) 仅供受信工具侧独立验证。使用同账套专属操作员与指定用户各自的在线凭据，分别分页读取 GET /api/v1/ebm/ebm_rep.pay/C/open。验证口径为当前正余额、有效到期日早于账套业务日，返回两方均可见且编号、到期日、余额一致的记录。到期当天、日期缺失、已结和贷余不提醒。该口径只验证 C 类未结账单，不推算账期或替代正式报表。批次宿主另须核对平台工具和渠道权限，结果未授权投递，未开放模型或沙箱入口。

## 隔离回归

按[隔离环境要求](oit-identity.md)运行 `tests/oit/identity.sh`。定向可追加 `-run 'TestOrganization|TestDirectoryFields|TestPayableScope'`。macOS arm64、Go 1.26.6、PostgreSQL 18.4、oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20 干净构建。

- TestDirectoryFields 真实管理员 API 对照验收 SQL 的员工和组织单元字段。TestPayableScope 使用两名非管理员及部分重叠的数据范围，跨页只保留一笔合成明细，独立登录 API 和 SQL 回读均为 37.25。两侧分别撤权、身份互换、绑定停用和 AB 离线令牌越界均拒绝。提交停用后立即拒绝本地查询。用不匹配的测试调用密钥撤销失败，真实 status 仍为 active，使用原密钥重试后回读 revoked。
- TestOrganization 使用合成组织输入、预置绑定与独立 PostgreSQL 库，验证关系、异常、调岗、档案停用、单账套停用、模拟正式离职和连续两次撤销失败时保留待办。五分钟过期由验收端调整快照时间验证。未计为真实组织同步、离职或定时任务验收。
- 未与 #47、#50 联验按批次离线监控、补跑、微信渠道授权或送达。#51 新旧派发集成未验。无真实数据源前不启动后台任务，不关闭 #48。
