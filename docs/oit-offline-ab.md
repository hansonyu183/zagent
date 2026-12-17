# #52 受信工具侧 AB 离线核验

仅供 A 线对接 [#52](https://github.com/hansonyu183/zagent/issues/52)。[身份与授权](oit-identity.md) 的 NewToolService 在受信工具进程内构建。恢复端不接收服务密钥、密文、长期凭证、短令牌、在线会话或单据内容。

```go
func (s *Service) CheckOfflineAB(ctx context.Context, agent, ledger, expectedOperator, number string) ABDecision
```

调用方从受信的计划和批次目标取四个明确参数。操作固定为 identity-ab-v1 的服务侧 AB 按单号读取。单次只核一个账套，不解析任务正文、不推断操作员、不选主账套、不传在线证明。先核对本地绑定归属，再经 Receipts 实时换取短令牌，校验本人身份、canReadAB、具体单据可见性及返回来源。读完仅返回本次结论，不缓存结果，不改变绑定。

| 返回值 | 含义 |
| --- | --- |
| oit.ABAllow（allow） | 本次指定身份可离线读取该单据 |
| oit.ABDeny（deny） | 本地无对应有效绑定、归属不符、明确拒绝或上游确认已撤销 |
| oit.ABUnverified（unverified） | 输入缺失、仅在线绑定、无法取得离线证明、未取得匹配记录、服务不可用等 |

只有本次调用明确等于 oit.ABAllow 才可继续其他检查。零值、未知值、无响应和其他结果均保持暂停。GrantStatus 只在离线核验失败时辅助识别撤销，active 不能产生许可。核验不签发、不续存授权，不执行写操作，不授予平台权限。

A 线负责可信调用通道、恢复实例与一次性请求关联、防重放、计划及批次目标、平台策略和确认、入队及领取门禁。不能复用旧结论，实际执行仍须实时核权。该 Go 方法不提供跨进程入口，不能把方法返回值作为可转交的授权凭据。#79 的恢复放行反例见[恢复门禁复验](recovery.md#恢复后的离线-ab-门禁)。

## 隔离验证

按[身份验收环境](oit-identity.md)运行 `GOFLAGS=-run=TestCheckOfflineAB tests/oit/identity.sh`。使用独立 PostgreSQL、合成账套及本地只读构建的 oit-go。两账套同号单据分别核验，west 的独立 API 与验收 SQL 对照。覆盖错误 Agent、账套与操作员、缺参、仅在线、单据缺失、收回 A、收窄创建人范围、取消、中断与重启、仅上游撤销、本地停用。仅上游撤销后回读本地仍 active 且有密文，另一账套不受影响。
