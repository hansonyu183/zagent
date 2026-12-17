# #45 业务 3 · AA 引用 AB 办理前核查

[业务 3](https://github.com/hansonyu183/zagent/issues/29) 要求按分工建单、修改、审核、反审核。[oit-go #242](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/contracts/README.md#原生在线-aa-引用-ab-办理) 已补齐送审、撤回。六项均为原生在线操作且 unmapped，不能使用浏览器表示或 identity-ab-v1 离线授权。

## 独立复跑

取上述提交同版 contracts/manifest.json 与 contracts/service.openapi.json 放在同一目录。使用非 root 账号及本地 PostgreSQL 命令行和服务端，在仓库根目录执行。

```sh
(cd tests/oit && ZA45_CONTRACTS=/path/to/contracts python3 -B -m unittest -v test_receipt.ReceiptContract)
tests/oit/receipt_baseline.sh
```

[契约检查](test_receipt.py) 核对文件摘要、方法、请求头、角色动作、正文和回执结构。建单返回 Receipt，其余五项以当前单据 posting 的 64 位十六进制 revision 原样传 baseline，返回 PostingResult。另用合成观测值检查同单送审、撤回、再送审的版本衔接，拒绝复用旧输入或回到旧版本。未生成服务端版本，未发送请求。

[建样脚本](receipt_baseline.sh) 每次创建只监听私有 Unix socket 的空集群。将[合成基线](receipt_baseline.sql)提交后另开只读连接核对，结束时关闭并删除集群。复用管理测试的空表和合成身份，按上游[来源](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/purchase.go)、[草稿](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/draft.go)及[过账表结构](https://github.com/hansonyu183/oit-go/tree/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/schema)选取验收列。与业务 1 的 MySQL 只读样本完全独立，不在原库补单。

| 独立 SQL 核对项 | 合成初值 |
| --- | --- |
| AA-91 第 1 行 | B 状态，S1、W、P1，单行 10 U，标准量相同，无引用占用或完成标记，剩余 10 U |
| 金额 | 未税 1000.00，税率 13%，税额 130.00，含税 1130.00 |
| 库存 | W 的 P1 为 12.5000，辅助量 0 |
| 应付 | S1 独立期初账单 50.00，已结 10.00，未结与供应商应付余额均为 40.00 |
| 待办理单据及副作用 | 无 AB，库存、虚拟库存、供应商流水、本次 AB 应付流水、审核快照及操作日志均为零 |

### 期初与本单增量

[上游 Payable](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/posting_payable.go#L57-L91) 在审核插入、反审核移除本单流水后，调用 [partyBalances](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/party_flows.go#L90-L126) 按供应商从 ebm_io 重算。C 计应付，D 计预付，各自 A 加、B 减。独立 SQL 逐行核对流水，再按供应商重算，与 sup 和账单回读对照。保留 9898fe1 的空流水输入作为只读反例，重算得 0，与未结 40.00 不符。

与 9898fe1 的夹具差异如下。仅为 C 类历史投影，不包含完整付款凭证或其他账类。

- ebm_bill 增加 voucher_type，账单 1 的 voucher_id 从 NULL 改为 81，对应 DX 期初。ebm_io 增加 eba_id、voucher_type，以 voucher_id 和 item_id 为主键，金额保留两位小数。
- S1 账单 1 关联 [DX 期初](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/party_cx.go#L201-L213) 81 行 1，C/A 为 50.00，以及 [DB 核销](https://github.com/hansonyu183/oit-go/blob/03f20a68f0d34adf2f23158650865d0606558f47/internal/store/supplier_payment_posting.go#L246) 82 行 2，C/B 为 10.00。两条历史流水均须保留。
- 后续按实际 AB 的 voucher_id 和新 bill_id 单列增量，正常审核应新增该单一笔 C/A，金额对照单头。反审核仅撤本单，历史未结仍为 40.00。此处未办理或预写 AB。

## 上游已验与未解条件

- [oit-go #258 证据](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/tests/receipt/README.md) 已在独立装配核对 AA-91 的时区、开放期间、物资配置、分仓成本池和模式 B。原生服务已装配，但两名合成人员读取均被拒。10 U 为 SQL 初值，不能计为本人可引用。未重跑该样本。
- 另一获权样本沿用 [#116](https://github.com/hansonyu183/zagent/pull/116) 的 Freehand 与 #257、#258 的在线只读结果。manager 通过 voucher:AB 与 order_read 交集核对 AA-1 第 2 行剩余 5.0000、定义和编号预览。不得将该身份移植到 AA-91。四项读取均不能办理或离线写入。
- 既有只读样本未提供获权制单和审核身份。六项均要求 AA 读取和范围，AB 动作逐项核对，还需创建人范围、本人或他人修改限制、制审分离和相应确认。本轮未变更账号或权限，未核验实际办理、审批、响应截断或 Agent 链路。

## 解除阻塞后的取证顺序（未执行）

仅在当轮独占的一次性本地合成库，先核实例、服务构建、装配、开放期间、物资配置、可引用 AA 行和剩余量。每步用现有在线身份核同账套、当前动作与数据范围、制审分离及所需确认。缺任何一项即停。对每步保存前后独立 API、只读 SQL、授权及业务日志证据，按原账套、单号和 ID 关联。按商品和仓库比对库存余额及流水，按供应商比对应付账单、余额及流水，记录日志 ID、操作者、动作与状态。缺少适用配置和预期差额时不判成功。

| 步骤 | 回执与独立核对 |
| --- | --- |
| AA 引用建 AB | 先核来源行、可用量及下一单号。按号回读 Receipt，核创建人、日期、供应商、仓库、商品、单位、数量、价格、金额和 AA 单行引用。核新增单据、占用及日志。 |
| 修改 | 用同单 posting 的最新 revision 原样传 baseline。仅 A 状态单行引用草稿，核新数量、金额和引用占用，确认来源、原单价未变。 |
| 送审（模式 B） | A 且最近日志为 A/E/K/H，单行提交当前版本。复核 F、新版本、J 日志及操作者，不得产生过账。 |
| 撤回待审（分支） | 仅 F 且最近日志为 J，使用 F 的版本。核回 A、K 日志、新版本及未过账。再送审必须用撤回后的新版本。G 不能走此分支。 |
| 审核 | 送审后用最新 F 版本，另核审核权。模式 B 只允许 F/G。核 B 状态、审核人、库存及应付实际增量和一次操作日志，与同配置单次成功样本比对。 |
| 反审核 | 重取版本，核结算、下游及会计占用。核 B 回 A、原流水对应的撤回、库存和应付净变化以及独立反审核日志。 |

响应丢失或 commit_unknown 时停止后续动作，不盲重提。先按原号回读，同一 ID 核 posting，再独立核前后日志、操作者、原基线及上述副作用。建单回执没有 revision，当前状态或数量相同也无法证明某次提交。不能唯一归因或无权复核时保持未决。审核成功响应截断的验收需另与一次正常成功的全部副作用对照。
