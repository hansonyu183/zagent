# C 文本、AB 引用及应付筛选交付与回读证明 v1（内部候选）

对应 [#16](https://github.com/hansonyu183/zagent/issues/16)、[#67 建议一至三](https://github.com/hansonyu183/zagent/blob/42ecdd1/docs/oit-entry.md) 和 [#97 Inbox](https://github.com/hansonyu183/zagent/blob/3af39fa/adapters/freehand/inbox.go)。[内部交付流程](channel-dispatch.md)仅使用进程内模拟接收端验证，无路由、默认密钥或平台连接。首发映射库由 ZAgent 渠道维护。

## 受信渠道签发

[Sign](../firstsend.go) 每次复核在线员工 POST 会话、账套、CSRF 和启用状态。离线短令牌不可用。按认证账套、操作员、原 messageId 和 conversationId 只读核对[首发映射](first-send.md)，不补建。用途由受信调用路径确定。只向 C 传对应输入与证明，原会话不交给 Agent。D 仅处理绑定、状态及唤醒，不收正文或摘要。

| purpose | C 的输入 | 签发与验签约束 |
| --- | --- | --- |
| deliver | messageId、conversationId、首次 entry、原 text、空 context、单一 AB 引用、AB 选中记录或应付明细筛选，无 replyTo | 纯文本 fingerprint 为 SHA-256(首次入口 UTF-8 字节 + 单个零字节 + 原文 UTF-8 字节) 的小写十六进制，必须与首发记录和实际交付分别一致 |
| read | 仅原 messageId、conversationId | 不传正文、入口或 fingerprint。只能回读，不能启动执行 |

按环境单独预置 OIT 消息专用 Ed25519 公钥，私钥仅由受信渠道宿主持有。不得使用确认密钥、请求自带密钥或样本密钥。证明不表达批准或业务授权。两类证明共用[编码](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/signedproof/envelope.go)，不共用信任。

proof 是 `payload.signature`，最长 2048 字节。两段分别为 UTF-8 JSON 和 Ed25519 对第一段 ASCII 字节签名的无填充 base64url。先验签再解析。固定 aud 为 `zagent.freehand`，purpose 见表。ledger、operator、messageId、conversationId 都是非空字符串。iat、exp 为 Unix 整数秒，0 < iat ≤ C 当前时间 < exp，最长 60 秒。过期后重新在线核验，沿用原 ID。

## 单一 AB 引用

无引用时 context 仍为 `{}`。单张引用沿用以下形状。document、selection、filters 三者互斥，不接受空引用或额外字段。

```json
{"context":{"document":{"ledger":"east","type":"AB","number":"AB-1"}}}
```

账套与采购服务从在线认证身份取得。引用账套必填且须完全一致。单号按已有 by-number 校验，不截断、不改写。首发、重试及每次签发 deliver / read 都调用 FindPurchaseReceipt，按当前 AB 对象、MUP 读取权限、对象限制及创建人范围核对原单。不可见或核验失败时不签发。read 在受信渠道内按原映射取单号，向 C 仍只传两个 ID 和证明。

AB 的 fingerprint 取下列六段原值的 UTF-8 字节，以单个零字节连接，末尾不追加分隔符，再做 SHA-256 并编码为小写十六进制。顺序为 `oit.ab.v1`、首次 entry、已核对的 ledger、`AB`、number、原 text。重试沿用首次入口。移除引用、换号或转为纯文本都会改变摘要。原纯文本算法不变。

C 需用同一算法验签并持久去重。[#97](https://github.com/hansonyu183/zagent/blob/3af39fa/adapters/freehand/inbox.go) 仅支持纯文本，接入前须拒绝带引用的消息，禁止剥离引用后转发。引用只定位原单。B 每次读取仍须按本人当前绑定、来源权限和范围调用 `sup.v_ab.by-number`。未新增工具或授权。

## 选中的 AB 记录

按 [#29 用户故事 8](https://github.com/hansonyu183/zagent/issues/29) 和 [#67 建议二三](https://github.com/hansonyu183/zagent/blob/4674be2/docs/oit-entry.md) 提供内部候选。浏览器[列表行](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/usecase/browser_receipts.go)有原生字符串 id 和可空 number。[业务页](https://github.com/hansonyu183/zerp-oit/blob/f897b986/frontend/src/business/vouchers/family-vouchers.ts)按行 ID 定位。[批量办理](https://github.com/hansonyu183/zerp-oit/blob/f897b986/frontend/src/business/vouchers/family-batches.ts)按输入顺序处理 1 至 50 个不同 ID。本候选沿用这个上限和顺序，只引用已保存的单据，未接页面或执行批量办理。

```json
{"context":{"selection":[{"ledger":"east","type":"AB","id":"4","number":"AB-2"},{"ledger":"east","type":"AB","id":"1","number":"AB-1"}]}}
```

- 每项必须属于认证账套，类型固定 AB，id 为正 32 位整数的规范十进制字符串。仅受信渠道输入可省略单号，此时通过当前账套获权的 VoucherNumber 按原 ID 补齐。C 收到的每项必须有单号。首发与重试逐单调用 FindPurchaseReceipt，核对 ID 与单号一致。任一项失权或无法定位即整组拒绝，不能丢弃失败项后继续。
- 交付和只带原 ID 的回读签发均从首发映射取完整原选择，逐单复核现权和范围。禁止凭选中记录授予工具权限。C 应按当前绑定和来源权限复核整组，B 仍只能按现有获权路径逐单读取。未支持 selection 的接收端必须拒绝，不能降级为纯文本或单张引用。
- 指纹字段按顺序为 `oit.ab.selection.v1`、首次 entry、十进制条数、每项依次追加 ledger、type、id、number，最后追加原 text。按 UTF-8 编码，相邻字段用一个零字节分隔，结尾不追加分隔符，取 SHA-256 小写十六进制。禁止排序或合并。即使只有一条也与 document 区分。
- [独立向量](../firstsend/testdata/ab-selection-v1.json) 用样本 publicKey 和 now 验签 deliver，核对 fingerprint。调换顺序、删项、重复或换单均须拒绝。对应的 read 格式不变。

## 应付明细筛选

[浏览器固定报表](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/cmd/oit/httpapi/browser_payable_report.go)仅取 ds_012 应付明细中明确勾选的 supplier 和 due_through。受信页面按当前表单定义解析 checked 和 value，两项都启用时才传下列四个字段。供应商用编号，日期为 YYYY-MM-DD。禁止传名称、未勾选默认值、SQL、表达式、任意字段、执行凭据或结果行。页面接线不在本次实现内。

```json
{"context":{"filters":{"ledger":"east","report":"ds_012","supplier":"S1","due_through":"2026-01-31"}}}
```

- ledger 必须等于在线认证账套。使用[原生参数校验](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/script/ds/payable.go)，供应商编号非空、至多 16 个字符，不允许首尾空白和控制字符。[原报表](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/store/report_payable.go)按供应商及计划付款日筛选，从指定日期所在月往前推三个月的月初起计单据，按单据日期加账期天数判定到期日不晚于指定日。不能套用未结账簿的 through 或汇总口径。
- 首发、重试、交付和按原 ID 回读签发都检查当前账套已装配报表和往来账、目录已注册 ds_012，并使用 [ViewFixedReport](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/store/fixed_report.go) 的非导出权限检查。沿用 [OpenPayables](https://github.com/hansonyu183/oit-go/blob/7fdbe789b8a5855edd63d35fe39395c25536e371/internal/store/report.go) 的报表入口、对象读取、ebm_rep.pay 读取和范围限制。只检查能否使用报表，不执行查询、不证明供应商存在或任何结果行可见。映射只标明需要重新检查此固定报表，read 不携带筛选。
- 指纹依次取 `oit.filters.v1`、首次 entry、ledger、report、supplier、due_through、原 text 的 UTF-8 字节，相邻字段用单个零字节分隔，无尾分隔符。取 SHA-256 小写十六进制。[独立向量](../firstsend/testdata/payable-filters-v1.json) 用样本 publicKey 和 now 验签 deliver，核对 fingerprint。改供应商、日期或移除条件必须拒绝。
- 筛选仅表达范围。identity-ab-v1 没有应付查询工具。C 未支持此类型时必须拒绝，禁止丢掉条件转发。未来实际取数、回传历史结果仍须独立核对绑定、工具授权及来源现权和数据范围。

## C 接入

1. 以实际调用确定用途。在受信边界拒绝上述约定之外的 context、replyTo 和未支持字段，不能先丢弃再验签。[接收端 verify](../../../adapters/freehand/firstsend/receiver.go) 按实际用途、两个 ID 和消息指纹验签。[Verify](../firstsend/proof.go) 供测试向量核对。回读 Message 只填两个 ID。
2. #97 的 Current 参数不含正文。交付时须在进入 Deliver 前核对上述完整消息，令本次调用的 Current 仅接受同一用途和两个 ID，避免并发串用。每次按已验 ledger、operator 独立复核当前本人绑定、目标用户 Agent、启用状态和来源权限。OIT 无可信目标来源，证明不签 Agent。禁止信任客户端自报目标或转给独立 Agent。必要核验不可用时停止。
3. C 仍按本人身份与 messageId 持久去重，并检查原目标、会话和指纹。重复交付不得再次执行。回读只披露当前仍可见的本人成果。结果未知时沿用原 ID 核实。

## 复验

[Node.js 合成向量](../firstsend/testdata/message-v1.json) 以 publicKey（32 字节无填充 base64url）、now 和 message 为输入，deliver、read 应返回给定 ledger 和 operator。wrongAudience 签名有效但须拒绝。私钥未保存。

[AB 固定向量](../firstsend/testdata/ab-document-v1.json) 同样由 Node.js 独立生成。按样本 now 验签 deliver 并比对 fingerprint。替换单号、账套、类型或去掉引用均须拒绝。

按[构建说明](../README.md)运行模块测试。
