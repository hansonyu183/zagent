# 本人状态与唤醒证明 v1（内部候选）

对应 [#16](https://github.com/hansonyu183/zagent/issues/16) 和 [#67 建议一](https://github.com/hansonyu183/zagent/blob/15d1d17/docs/oit-entry.md)。[内部交付流程](channel-dispatch.md)使用此证明。管理服务通过[私有命令](../../../docs/management.md#oit-员工本人状态和唤醒)验签，不新增 HTTP 路由。

## 适配器边界

[SignPresence](../presence.go) 每次要求在线员工 POST 会话、账套匹配、CSRF 和当前启用状态。离线换取的短令牌不可用。操作由受信调用路径限定，账套和操作员仅来自认证会话。签发不读取消息记录，不建消息，不更改绑定或运行状态。

渠道管理适配器只传动作和 proof。禁止携带正文、摘要、消息或会话 ID、原令牌、目标 Agent、其他员工身份及附加权限。不得转发原 HTTP 请求。状态或唤醒失败时不能改用管理员凭据。就绪后交付和回读另用 [C 消息证明](message-proof.md)。

| 动作及 purpose | D/A 需保证的幂等语义 |
| --- | --- |
| status | 只查询本人当前绑定及入口状态，重复查询不启动实例 |
| wake | 对本人当前绑定的同一目标确保就绪。启动中合并并发请求，已就绪直接返回，禁止重复启动、重启或创建消息 |

D 应在每次请求时按已验 ledger、operator 独立核对当前本人绑定、启用及允许的动作。拒绝未绑定、停用、跨身份和独立 Agent。A 按 D 核实的目标处理，不以证明字符串作为幂等键。签发时间可以变化，重试不改变动作语义。核验不可用时等待。仅进程运行或唤醒成功不能证明渠道入口就绪。

## D 离线验签

按环境独立预置本人状态及唤醒专用 Ed25519 公钥，私钥仅留在 ZAgent 受信渠道宿主。不复用操作确认、C 消息或会话密钥，不信任请求自报或样本公钥。此证明不能审批或交付消息。

proof 为 `payload.signature`，最多 2048 字节。两段分别是 UTF-8 JSON 和 Ed25519 对第一段 ASCII 字节签名的无填充 base64url。先验签再解析。[管理端 verifyPresence](../../../internal/management/presence.go) 拒绝重复字段。[Verify](../presence/proof.go) 供测试向量核对，参数依次为预置公钥、proof、由实际操作独立确定的用途、D 当前时间。

仅接受六个字段。aud 固定为 `zagent.management.oit-presence.v1`，purpose 只允许 `status` 或 `wake` 并须与操作一致。ledger、operator 为非空字符串。iat、exp 为 Unix 整数秒，0 < iat ≤ 当前时间 < exp，最长 60 秒。过期须重新在线核验。

## 合成复验

[Node.js 向量](../presence/testdata/presence-v1.json) 使用 publicKey（32 字节无填充 base64url）和 now。status、wake 只在同名用途下返回预期 ledger、operator。wrongAudience 和 extraTarget 签名有效但必须拒绝。样本私钥未保存。

按[构建说明](../README.md)运行模块测试。
