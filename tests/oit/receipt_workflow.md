# #45 业务 3 · AA 引用 AB 办理前核查

[业务 3](https://github.com/hansonyu183/zagent/issues/29) 要求按分工建单、修改、审核、反审核。[#239 原生在线契约](https://github.com/hansonyu183/oit-go/blob/678d21c5bd1f83690a5b406d5135d59db58b0e52/contracts/README.md#原生在线-aa-引用-ab-办理) 是四项办理的依据。均未映射到 Agent。浏览器读取、原生读单和离线 identity-ab-v1 都不能证明具备办理权。

## 本轮停止条件

- [#91 合成身份](sample.sql) 中 reader 仅有 v_ab/A，denied 无角色。四项都缺 AA 读取及相应 AB 办理权。[收货样本](receipt_browser.sql) 的 AA-91 是行内引用，库中没有这张 AA 或可核实的可用量。
- [#35 装配](../../docs/research/oit-go.md#复跑-29-p0) 是一次性只读验收方案，数据库账号只有 SELECT，配置未启用 isolatedReceiptEdits。样本 AB 为审核模式 B，只允许 F 或 G 审核，草稿 A 不能直接审核。不能跳转状态、改审核模式或补权。
- 另一套 [identity.sql](identity.sql) 在本轮新建、只监听私有 Unix socket 的本地 PostgreSQL 空库装入，独立只读 SQL 核实 worker 仅有 v_ab/A，manager 无角色，AA 为零，缺库存流水、应付账单和单据日志表。该夹具不能充当办理基线。

### 送审单列

[#239 的原生 OpenAPI](https://github.com/hansonyu183/oit-go/blob/678d21c5bd1f83690a5b406d5135d59db58b0e52/contracts/service.openapi.json) 已列出 `POST /api/v1/sup/v_ab/{id}/send`，标记为固定注册、未映射，响应仅说明 Registration only。总控核实 10dfd0f 的 [SendReceipt 注册](https://github.com/hansonyu183/oit-go/blob/10dfd0f/cmd/oit/httpapi/router.go#L274) 和 [A → F 规则](https://github.com/hansonyu183/oit-go/blob/10dfd0f/internal/usecase/approval.go#L47)。#239 四项详述未覆盖送审，待上游补齐。具体实例是否装配、当前操作者能否送审及确认条件均未验证。

未连接既有账套，未装配或调用写服务，未测试实际拒绝、审批、响应截断或业务副作用。没有可验的库存、应付或日志结果。

## 独立契约检查

从上述固定提交的发布资料取同版 manifest.json 和 service.openapi.json 放入专用目录。复用 [收货验收入口](test_receipt.py)，仅选以下测试类，无需数据库和登录。单列送审路由注册，检查文件摘要、四项办理的原生请求头、角色动作、请求字段及成功回执与按号、按 ID 回读结构。通过只说明发布契约具备这些字段，不能证明某个账套的服务装配、当前权限或数据值。

```sh
cd tests/oit
ZA45_CONTRACTS=/path/to/contracts python3 -B -m unittest -v test_receipt.ReceiptContract
```

## 解除阻塞后的取证顺序（未执行）

仅在当轮独占的一次性本地合成库，先核实例、服务构建、装配、开放期间、物资配置、可引用 AA 行和剩余量。每步用现有在线身份核同账套、当前动作与数据范围、制审分离及所需确认。缺任何一项即停。对每步保存前后独立 API、只读 SQL、授权及业务日志证据，按原账套、单号和 ID 关联。按商品和仓库比对库存余额及流水，按供应商比对应付账单、余额及流水，记录日志 ID、操作者、动作与状态。缺少适用配置和预期差额时不判成功。

| 步骤 | 回执与独立核对 |
| --- | --- |
| AA 引用建 AB | 先核来源行、可用量及下一单号。按号回读 Receipt，核创建人、日期、供应商、仓库、商品、单位、数量、价格、金额和 AA 单行引用。核新增单据、占用及日志。 |
| 修改 | 用同单 posting 的最新 revision 原样传 baseline。仅 A 状态单行引用草稿，核新数量、金额和引用占用，确认来源、原单价未变。 |
| 送审（本样本模式 B） | 等待送审契约，独立核实实例装配、权限与确认后方可办理。复核 A → F、操作者、日志及库存和应付变化。未核实不得继续审核。 |
| 审核 | 另取当前版本并核可审状态。核 B 状态、审核人、库存及应付实际增量和一次操作日志，与同配置单次成功样本比对。 |
| 反审核 | 重取版本，核结算、下游及会计占用。核 B 回 A、原流水对应的撤回、库存和应付净变化以及独立反审核日志。 |

响应丢失或 commit_unknown 时停止后续动作，不盲重提。先按原号回读，同一 ID 核 posting，再独立核前后日志、操作者、原基线及上述副作用。建单回执没有 revision，当前状态或数量相同也无法证明某次提交。不能唯一归因或无权复核时保持未决。审核成功响应截断的验收需另与一次正常成功的全部副作用对照。
