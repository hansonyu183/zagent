# 在线员工操作确认凭据 v1

对应 ZAgent [#16](https://github.com/hansonyu183/zagent/issues/16)、[#29](https://github.com/hansonyu183/zagent/issues/29) 和 [#67 渠道约定](https://github.com/hansonyu183/zagent/blob/22b7fede94af575566fccfb2e90f787853e2e768/docs/oit-entry.md)。受信终端只处理 [#157](https://github.com/hansonyu183/zagent/blob/ba7190977bf46dc53800118867a07c6ce4fbd766/docs/aa-current.md) 的 AA 引用建 AB、修改、送审、撤回、审核和反审核。按号读取 AB 的恢复入口未提供同样的原请求展示和确认 ID 对账契约，暂不签。普通 oit 无确认入口。

## 专用员工终端

在受信环境构建 `go build -o oit-confirm ./cmd/oit-confirm`。由持有原执行键的受信宿主启动这个 OIT 服务实例，员工在该实例登录。示意命令如下。

```sh
./oit-confirm -config "$CONFIG" -seed "$SEED" -confirm "$CONFIRM" -decision "$DECISION" -requests-fd 3 -current-fd 4
```

- stdin 是本人独占的可读写终端。SEED 是仅服务账号可读的 32 字节原始 Ed25519 种子文件。CONFIRM、DECISION 分别为受信 zagent-confirm 和私有决定套接字的绝对路径。私钥不交给员工、模型或工具。不得共享会话密钥、启用样本公钥或信任请求自报公钥。无默认密钥、签发路由或管理平台直连。
- 两个描述符均为继承的私有 Unix 双向流。3 由宿主串行写入一行 JSON `{"Key":"aa:…","Original":{…}}`，读取一行 state 回执。Original 为 B 登记使用的 Agent、Ledger、Operator、原在线 Login 和 permission Check。宿主先按 B 的 begin 约定保存执行键。原登录只留在受信进程内存中，禁止记录、换令牌或经模型转发。
- 4 独占连接同一 oit-tools -confirm-current 的标准输入输出。宿主在 3 的请求和回执之间必须让出 B 流且无在途请求。终端只发 resume。展示前与本人输入后均用同键同原件复核，要求两次均在等待且 ID 一致。流超时或断连后停用该流，由宿主按原键恢复。
- [展示](../cmd/oit-confirm/review.go)固定本人、账套、Agent、确认 ID、动作及影响、来源 AA 行和目标 AB，按动作列出版本、日期、数量。员工看清后手输“同意”或“拒绝”，再输入当次 OIT 口令，均不回显。聊天文字、模型、工具或回调无法通过请求流指定决定、口令或确认 ID。

## 签发边界

[SignConfirmation](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/cmd/oit/httpapi/confirmation.go) 要求 POST、现有员工会话、匹配账套和 CSRF。离线换取的只读会话不能通过。账套、操作员取自会话，复用原生登录校验当前口令、启用状态及操作员 ID。口令仅在受信确认进程内用于 OIT 本人复核。会话与 CSRF 仅用于受信登录和业务校验。只向 D 提交确认 ID 和 proof，不向模型提供证明，不记录凭据。

[D #148](https://github.com/hansonyu183/zagent/blob/ba7190977bf46dc53800118867a07c6ce4fbd766/docs/management.md) 用 ZAGENT_CONFIRM_PUBLIC_KEY 预置专用 Ed25519 公钥。其 zagent-confirm 无参数，独立员工适配器用私有 stdin 写入原 ID、一个 ASCII 空格及 proof 后直接 EOF。recorded 仅表示决定入账，失败或丢回执按原执行键对账。不得经状态适配器提交确认。

not_submitted 表示本次没有提交。提交未取得 recorded 时只读对账一次，回显同 ID 的 waiting、approved、rejected、consumed 或返回 unconfirmed。未知或断联不得重投。终端不发 apply、不办理。宿主负责原件保管、串行调度及后续消费，部署方负责受信终端隔离和分环境密钥轮换。本次不接浏览器控件或聊天入口。

## D 离线验签

proof 为 `payload.signature`，总长至多 2048 字节。两段均为无填充 base64url。payload 编码 UTF-8 JSON，signature 编码 Ed25519 对第一段原始 ASCII 字节的签名。先验签再解码，不重排 JSON。

| 字段 | 约束 |
| --- | --- |
| aud / purpose | 固定为 `zagent.management` / `oit.operation-confirmation.v1` |
| ledger / operator | 非空字符串，按原值匹配 |
| confirmationId | D 原等待记录的小写标准 UUID v4，必须与独立传入的 id 相同 |
| choice | 同意 `approved` 或拒绝 `rejected` |
| iat / exp | Unix 整数秒，0 < iat ≤ D 当前时间 < exp，最长 60 秒 |

[验签参考](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/confirmation/proof.go) 与[共用编码](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/signedproof)仅依赖 Go 标准库。D 在 [verify(ctx, id, proof)](https://github.com/hansonyu183/zagent/blob/22b7fede94af575566fccfb2e90f787853e2e768/internal/management/confirmation.go) 内用预置公钥、原 id、proof 和 D 时钟调用 Verify。失败返回错误，不产生决定。成功只返回 `oit.Identity{Ledger: c.Ledger, Operator: c.Operator}, c.Choice, nil`。

证明只绑定 ID 和本人选择。D 仍须锁定 waiting，复核当前绑定、处理人、权限和原请求摘要（含目标、参数和基线），仅首次有效决定生效。只有批准可在再次核权后消费一次。响应丢失先按原键对账，仍等待且证明过期时由本人重新操作。不得凭签名直接执行或恢复。

## 隔离复验

在干净候选检出中运行 `MYSQL_HOME=/path/to/mysql8 bash tests/confirm.sh`，需要 Go 依赖缓存、OpenSSL、PostgreSQL 工具和 trash。仅一次性 MySQL 样本给合成账号建单条件，随后开启全局只读。用伪终端模拟本人输入，真实登录、B 登记及对账、D 决定和 PostgreSQL 独立回读。验证换数量拒绝、同意、拒绝和无新增 AB。未运行办理。

[向量](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/confirmation/testdata/confirmation-v1.json) 的 publicKey 是无填充 base64url 编码的 32 字节样本公钥。用样本 now 和 confirmationId，approved、rejected 应返回给定 ledger、operator 和对应选择。wrongAudience、wrongPurpose 签名正确但必须拒绝。样本私钥未保存。

在 oit-go 根目录运行 `go test ./cmd/oit/httpapi ./internal/confirmation`。
