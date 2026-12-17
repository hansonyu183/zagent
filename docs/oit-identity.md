# OIT 身份绑定与分账套授权

[#39](https://github.com/hansonyu183/zagent/issues/39) · [身份规则](https://github.com/hansonyu183/zagent/issues/25#issuecomment-7793874621) · [实发契约](research/oit-go.md)

[internal/oit](../internal/oit) 提供可信进程内的 Go 接口。平台负责身份归属和停用指令，独立工具服务负责核验、保管凭证和调用。管理端不转发业务请求。当前可用已认证会话核对收货，**真实离线授权仍受 oit-go 阻塞**。模块没有对外 HTTP 入口，独立工具服务部署和全量操作映射由 [#43](https://github.com/hansonyu183/zagent/issues/43) 接续。

## 接入顺序

1. 用 New 初始化 PostgreSQL 表，传受信的本机 oit-go 地址。管理侧和未接签发方的工具侧均传 nil 密钥和 nil Grants。管理侧仅使用目录能力。Agent 编号、类型、当前渠道和已认证会话由受信调用方提供，不能从模型参数或员工消息解码。平台管理员权限由管理入口校验。
2. 平台手建或同步时按 Identity{Ledger, Operator} 调用 Lookup。pgx.ErrNoRows 表示没有预留，其他错误暂停同步。已有 User 复用 Agent，Dedicated 跳过。系统管理员指定专属账号后用 Reserve 预留，不能借用负责人身份。每个组合只有一个归属，每个 Agent 每个账套只有一个操作员，最多一个主账套。首次分配由管理端明确指定主账套。Reserve 独立提交，冲突后重新查询归属，不能覆盖。
3. 受信 OIT 适配器首次连接时调用 Connect，提供预留的 Binding 和本次短令牌。模块直连 GET /api/v1/_session 比对启用身份，账套与操作员都匹配才激活。Lookup 的 Bound 仅表示绑定状态，不能代替业务鉴权。
4. Receipts 验证按号查 AB 这一项预定义操作。Request.Ledgers 明确指定时逐个取数，否则使用已认证 OIT 渠道的 Current，其他渠道留空使用主账套。Sessions 按账套传本次已有的在线证明，禁止自行拼接身份或保留登录密码。每次取数复核身份，由 oit-go 校验当前权限和范围。任一失败整次不返回数据，结果逐笔携带 Source。Organization 只核验主账套身份，不判定上下级。
5. 解绑、明确停用或撤销由平台对该 Binding 调用 Stop，先持久停止并清除密文，再按绑定撤销上游凭证。签发前已记录申请，即使保存密文失败也须撤销。撤销失败时保留待处理标记，需用相同参数重试。停用主账套会阻断组织操作，其他账套仍可显式选择。停用后保留归属以防同步重复建人，旧会话不能自行重新绑定。会话 401 无法区分到期和停用，只拒绝当次操作，持久停用须有明确通知。

## 外部缺口

oit-go 2b4c774 未提供绑定级签发、换取短令牌及最新权限集、撤销接口。[Grants](../internal/oit/grant.go) 是待对接的服务内契约，不推测上游路径。没有签发方时 Authorize 和无在线证明的取数返回 ErrOffline。不会保存密码、用旧会话续命或通过其他账套重试。

接入后，工具侧单独提供密钥和 Grants。Authorize 经本人核验签发，AES-GCM 随机 nonce 加密，认证数据绑定 Agent、账套、操作员。密钥须独立保管，不进入数据库、沙箱或日志。无在线证明时每次重新换取令牌并核验，当前 Access 只投影收货读取资格。在线证明无效时拒绝该请求。上游须支持按绑定幂等签发与撤销，能在本地提交结果未知时核对授权。真实到期、重启续接、改密保留授权、撤销后旧令牌失效及完整权限刷新均待联验。

## #29 自动化验收

使用独立本机 PostgreSQL 实例、有建库权限的测试账号、Go、curl 和可用的 127.0.0.1:39319。沿用 libpq 环境设置 PGHOST、PGPORT、PGUSER 及所需认证，OIT_SRC 指向干净的 oit-go 检出，默认相邻目录。

```sh
tests/oit/identity.sh
```

脚本复用 #37 合成账套结构，创建两个业务库和一个绑定库，启动真实 cmd/oit，运行带竞态检查的测试后清理进程和三个库。常规 go test 未设测试库时跳过联验。账套数据库直读与状态注入仅在验收端进行。

2026-12-17，macOS arm64，Go 1.26.6，PostgreSQL 18.4，oit-go 2b4c77416a924f22cac10ab8f1b5fdcd76dace61，vcs.modified=false。未使用模型、框架或生产账套。

| 用例 | 证据和范围 |
| --- | --- |
| TestBinding、TestSeparateOwners 真实接口 | east 和 west 同号 worker、同号 AB-1。主账套、当前账套和显式跨账套结果分别为 east、west、east + west。服务、独立登录后的按号 API、验收 SQL 三方均为 east 11.25、west 22.50。两人分别持有同号身份时，即使传入另一人的有效短令牌也不能读其账套。空证明、错账套、错操作员、重复占用专属账号、无权限和部分失败均被拒绝。撤去 west 的 A 权限后 east 可用。停用 east 后组织暂停，west 仍可用，解绑后旧会话不可恢复。 |
| TestSimulatedIssuer、TestSimulatedIssueRollback 模拟签发 | 使用真实数据库与业务接口，仅模拟 Grants。检查密文跨身份替换、重建服务、无效令牌、权限收回、变更密码字段、换取期间撤销、签发后本地写入失败、撤销失败重试和密文清除。模拟返回预先取得的令牌，不能证明真实换发。 |
| TestCredentialBoundary | 序列化请求与授权结果不输出短令牌。 |
