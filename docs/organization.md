# 主账套组织与应付监控（#48）

按 [#48](https://github.com/hansonyu183/zagent/issues/48)，计划配置、收件人、业务日、可见范围交集、调度、去重及提醒均归 ZAgent。提醒只发给获授权的员工，不进入收件人的 Agent 会话或任务队列。OIT 按各自当前身份和数据范围返回通用业务查询结果。

[组织契约 #19](https://github.com/hansonyu183/zagent/issues/19) · [人员变化 #5](https://github.com/hansonyu183/zagent/issues/5) · [验收 #48](https://github.com/hansonyu183/zagent/issues/48) · [绑定与授权](oit-identity.md)

## 真实来源边界

管理服务 cmd/zagent 启动时初始化组织目录。管理端不保存 OIT 密码或离线组织凭证，冷启动等待已配置 OIT_ADMIN 的 POST /sessions 登录。该会话连接后立即刷新，此后每五分钟及同账套用户连接时刷新。重登替换定时任务，退出该会话或过期后停止。普通用户只触发信号，不接收目录。管理员仍通过 POST /governance/sync 提交空对象手动刷新，响应 created 为本次新增的候选数。首次连接前先登记专属账号和已有用户的关联，见[治理说明](governance.md)。

按 [oit-go #274](https://github.com/hansonyu183/oit-go/blob/505ba02552592f23a21960ee8c9caae500086947/docs/organization.md) 在主账套开启 organization 并核对结构。仅在线管理员通过 GET /api/v1/_admin/organization 读取同一完整快照。失败不发布，不能以部分目录补齐。state 只管该账套，重新启用不恢复旧授权。按 employeeId 关联的部门和岗位不覆盖治理模板。仅 employment=departed（app_emp.stop_flag=Y）触发主账套离职。superiors 包含间接关系，selfRelation 不代表顶级，直属及明确无上级均保持未知。无人登录时持续拉取仍缺授权。

## 独立规则

[organization](../internal/organization) 由[管理端](../internal/management/organization.go)调用。拉取和快照发布按账套串行，本地停用与快照在同一事务提交。提交后用 #39 已有的待撤销标记按绑定重试上游撤销。管理端不持有工具签发密钥，存在待撤销授权时本地已阻断，上游撤销仍须由持有该能力的工具服务完成。使用现有治理目录同步候选，不自动启用。缺行保留上次资料供比对。拒绝错账套、重复、冲突或环路快照。源不可用保留旧快照。

| 事实 | 独立处理 |
| --- | --- |
| 上级未知或找不到 | 记录异常 |
| 调岗 | 保留 Agent 身份，按新关系判断，记录 transfer 供后续复核。未用部门编码直接授予平台权限 |
| 员工资料不可见、操作员缺行 | 前者待核，后者记录 missing，均不触发离职 |
| 操作员明确停用 | 仅停对应绑定，撤销失败保留待办，下次成功同步重试 |
| 正式离职 | 主账套用户的员工停用标志 Y 触发停用，保留任务和交接记录，暂停其负责的独立 Agent。非主账套员工状态不触发全局离职 |

异常和人员变化保存在平台库 org_events。既有任务不能按旧业务权续办，也不能仅因关系变化而撤回。实际管理员通知、调岗后的权限和记忆复核、归档交接、负责人重指及恢复尚未接线。

## 业务 4 的监控边界

受信宿主每次执行 `oit-tools -payable-monitor agent ledger operator plan recipient recipient-operator`，私有标准输入仅传一份原始 #47 Batch。宿主指定双方及计划，设置 ZAGENT_LEDGER_TIMEZONE 为账套时区并配置[委托密钥与密封密钥](oit-identity.md)。旧计划密钥不能换取明细读取权。

双方绑定均须明确获批 payable-open。查询前后检查批次、计划、交接、平台授权和五分钟内有效的主账套组织快照。收件人须确认在职，监控账号关联员工时也须确认在职。分别换取只读短令牌，在受信进程分页 GET /api/v1/ebm/ebm_rep.pay/C/open。按账单编号及业务字段一致性求交，仅取早于账套当天的正余额。每页独立核权，不保证跨请求同一快照。读取失败或授权不明时停止。明细不交模型、不落库。输出同下，命中仍需在实际投递前重新核验。

### 独立在线检查

受信宿主启动 `oit-tools -monitor-online agent ledger operator plan recipient recipient-operator`，以私有标准输入逐次提交 #47 领取的 Batch、账套当前业务日 Day（YYYYMMDD）及 Monitor、Recipient 两份浏览器登录信封（同 [OIT 登录目录](oit-identity.md)）。计划与双方主账套身份由宿主固定，不解析任务文本。每批按执行时现权查询，不重建历史余额。

查询前后查验计划、定时批次、预定时间、领取次数、租约、平台工具权限和交接记录。负责人正式离职后仅重新启用独立 Agent 仍不可用。监控专属操作员与指定用户须分别通过登录目录、当前绑定、会话与 CSRF 检查。复用主线 ebm.pay.DX.bills 分页读取当前未结，仅双方可见且内容一致、有效到期日早于业务日的正余额触发候选。到期当天、日期缺失、已结、贷余和单方可见均不触发。普通在线工具仍限本人，不开放专属身份明细。

仅在 #47 接受原批次 wait 后，私有输出返回 pending 或 no-match。两者均以相同的中性进度暂停，不保存提醒正文、不标记完成。拒绝或不可核时不交付、不代替调度端处理租约。pending 不能作为后续发送凭据。未获渠道授权和投递契约时，不唤醒沙箱、不发送、不开放明细。

## 隔离回归

按[隔离环境要求](oit-identity.md)运行 `tests/oit/identity.sh monitor`，另用 `ZA48_REVOKE=monitor tests/oit/identity.sh monitor` 验证监控方撤权。macOS arm64、Go 1.26.6、PostgreSQL 18.4、oit-go 7c31386 干净构建。每轮新建隔离合成账套。

- TestMonitorBatches 通过真实 #47 Queue 重复 tick，三批漏跑各自命中并暂停，第四批缩小交集后无匹配，第五批撤销一方 OIT 权限后停止。独立服务 API 和 SQL 核对合成账单 26 的余额 37.25，回读批次状态并拒绝旧尝试、身份互换及重放。仅为在线独立验证，未验真实停机唤醒和微信送达。
- 设 PGHOST 指向隔离实例，ZA39_DATABASE 指向新建的空库，执行 `go test -count=1 -race -run '^TestOrganization$' ./internal/organization`。用合成组织输入验证人员变化、撤销失败保留待办。未计为真实组织同步或离职。#50 渠道及完整 #29 业务 4 联验仍待完成。
