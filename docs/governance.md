# 用户、权限、模型与费用管理

[#41](https://github.com/hansonyu183/zagent/issues/41) 使用[管理服务](management.md)的管理员会话和操作审计。Web 进入「平台治理」，从「管理配置」选择一行编辑并保存。CLI 运行 `zagentctl govern ACTION`，标准输入第一行密码，第二行为对应的 [JSON 请求](../contracts/governance.yaml)。查询空参数传 `{}`。每个动作对应 `POST /governance/ACTION`。

## 用户与独立 Agent

- create 为用户建立唯一同编号 Agent。独立 Agent 填 dedicated、部门编号（公司直属用 company）和负责人用户编号。编号使用 1 至 63 位小写字母、数字、下划线或短横线，以字母或数字开头。
- sync 需要当前 OIT 会话同时具备平台管理权和该账套的操作员目录读取权。按账套与操作员匹配已有绑定，排除已登记的独立账号，只新增未启用用户。先登记专属账号，已有手建用户先用 associate 关联主账套，避免生成额外候选。department 设置归属，组织单元不自动推断为部门。
- 关联时通过 [OIT 身份模块](oit-identity.md)预留身份，预留独立提交。中断时用相同编号和身份重试。用户须完成首次本人绑定，独立 Agent 如需 OIT 只能绑定专属账号。activate 在启用时核验绑定，负责人身份不传递。业务调用仍须通过来源系统授权。

## 权限

template 以 name 完整替换规则，assign 将一个模板应用到一个范围。effective 按 enterprise、department:部门编号、agent:编号依次覆盖同名规则。check 在每次请求读取已提交配置，未启用、缺少许可及拒绝返回 403。confirm 要求调用侧取得批准，不能直接执行。Web 每行填一个键值，接口使用 rules 对象。

```text
tool:files=allow
operation:files:send=confirm
network=allowlist
network:example.org:443=allow
document:work:read=allow
document:work:space:folder:file:read=deny
```

[工具服务](tools.md)部署和调用直接复用同一套权限计算，调用对应 operation:包名:call。操作受工具总许可约束，拒绝优先。文档从来源到空间、目录、文件取最具体规则，动作支持 read、create、update、delete、share。网络模式支持 offline、allowlist（默认）、internet、intranet、open。目标按主机与端口允许或拒绝。网络执行端应提供解析后的 IP 和目标沙箱身份，其他沙箱恒拒绝。管理端策略验证不执行网络或文档请求。

## 模型与费用

管理进程和独立受信网关使用相同 PostgreSQL 和 ZAGENT_VAULT_KEY（32 随机字节的十六进制表示）。凭证仅放在受控宿主。key 在同一供应商账号内按编号新增或轮换，revoke 清除密文，下一次预留拒绝使用。models 只显示元数据。model 配置唯一模型，单价以微元/Token 计。可预设更低单价的模型，在当日累计费用达到 switchAt 后、无在途请求时于下一次获准预留切换，持续至管理员重新配置。

limits 完整替换范围配置，零表示不限。日月按上海时间和预留发起时间计算，费用按当时部门及单价归集。企业、部门、个人的费用、Token、请求数及并发上限须同时满足。warn 指定预警百分比，达到上限后暂停新增请求。usage 和 alerts 展示最近准入检查的告警，下次准入重新计算。

受信供应商适配器调用 `zagent-quota reserve`，从标准输入发送如 `{"agent":"alice","tokens":100}`，Token 数须覆盖最大用量。事务提交后标准输出返回预留编号及唯一模型等元数据，私有管道或套接字 FD 3 交付密钥。适配器须隔离密钥并限制真实用量。用 `zagent-quota settle` 输入 `{"id":"预留编号","tokens":80}` 结算，禁止重复或超额。中断保留最大预留，核实实际用量后再结算。管理端不转发推理。验收覆盖网关准入和结算，未接入真实付费供应商。

## #29 验收

按[管理验收](management.md#29-自动化验收)运行 tests/management/run.sh。实际工具撤权另按[工具验收](tools.md#29-自动化验收)运行 tests/tools/acceptance.py。管理脚本用真实 oit-go、隔离账套和合成身份验证目录及首次绑定，对照 Web、CLI、审计 API 和数据库，启动独立网关进程争用最后一个额度。2026-12-17 在 macOS arm64、Go 1.26.6、Node 26.5.0、PostgreSQL 17.12、Docker 29.5.2、oit-go fe74577b 实测。文档拒绝的 Web 与 CLI 操作编号前缀为 6ad279d6 和 b9cdf62f。四个并发请求仅一个获准，最终独立 SQL 回读 3 次、15 Token、55 微元。
