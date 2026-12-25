# order 联验准备（#218）：演练 → 半真实 → 真实写单

本文是销售群报单开单链路的**联验准备方案**。当前阶段（2026-12）只完成演练与测试草稿；
真实取价、真实写单须满足本文前置条件并另行批准后执行。

## 联验目标与分层

| 层级 | 内容 | 现状 |
| --- | --- | --- |
| L1 离线验证 | 单元回归 + 宿主 e2e（状态机、硬校验、隔离） | ✅ 25/25 单元、8/8 e2e（合成数据） |
| L2 联验演练（dryrun） | 合成报单样例重放：建草稿→确认→生成写单载荷与回执文本，**只记录不发送** | ✅ 本目录 `tests/dryrun_order.py` |
| L3 半真实联验 | 真实 OIT 取价、真实客户/商品主数据命中；**写单前停止**，人工核对载荷 | ✅ 2026-12-25 已执行（7/7，写单前停止，见下节实测结果） |
| L4 真实写单联验 | 文员确认后经 `oit_call` 写真实销售订单、群回执真实单号 | ✅ 2026-12-25 已执行（负责人批准，仅一张测试单，9/9；冲突/unknown 真实触发与审核作废未覆盖） |

L2 与 L1 的差异：L1 验证插件正确性，L2 按 SOP 分支重放报单样例并产出
**联验用的核对证据**（载荷、回执文本、transcript），供 L3/L4 逐字段比对。

## L2 演练资产（本次交付）

- `tests/fixtures/sales-messages.json` — 合成报单样例，覆盖 SOP 各分支：
  - `full_normal`：完整明细正常开单（客户/商品唯一命中、口语单位换算、专属价）；
  - `quote_form`：单商品报价简式（`spec`/`unitPriceYuan` 原字符串 + 明确桶数）；
  - `needs_pricing`：取价失败 → 待人工定价，确认必须被拒绝；
  - `ambiguous_customer` / `unit_unclear` / `missing_quantity` / `quantity_not_buckets`：转人工，不得自动建草稿。
- `tests/dryrun_order.py` — 真实发布 zip + PluginTestHost 重放样例：
  - 写单载荷与群回执文本**只生成、绝不发送**（`oit_call` / `wecom_send` 均为 stubbed）；
  - 收尾单号一律 `DRYRUN-` 前缀合成单号，且单号只能来自 stubbed「create（仅回 id）→ 详情回读」两步，禁止创建时编造；
  - 报价样例 `unitPriceYuan` 为 6 位小数字符串（2026-12-25 真实 OIT 实测精度），断言原样透传；
  - 证据写 gitignored 的 `dist/dryrun-order-evidence.json`（含逐案 transcript）。

运行：

```bash
PYTHONUTF8=1 "$PY" -B plugins/order/tests/dryrun_order.py
```

## L3 半真实联验前置条件

- [x] 真实同版 `contracts/manifest.json`、`oit.openapi.json`（model-38，已存于 `working files/contracts-model38/`）；登录可用权限内只读接口已验证；
- [x] 真实 OIT 凭证可用（只读已实测）；报价接口已上线且取价已在 #215 真实联验验证；**按报价开单的真实写入仍未验证**；
- [x] 系统层开单规则已通过只读研究提取（见 [开单规则研究](oit-bb-study.md)：BB 状态机、create/quote 契约、数量双轨、价格多轨与精度分离）；**访谈不再是技术规则的阻塞项**；
- [x] 真实客户/商品主数据脱敏样例已选（L3 实测：客户 A9007、商品 120白电油/UV稀释剂，证据以 sha256 记录）；口语单位换算关系书面确认仍待办；
- [ ] 企微测试群 + `wecom` 插件 `datasets`/`schedule`/`outbound.targets` 配置（#210/#211/#212）；
- [ ] 文员书面 SOP 已确认（访谈提纲见 `docs/sop-interview.md`）。**SOP 待确认范围已收窄**：系统规则无需访谈，仅剩文员操作习惯、审批分工、回执话术等非系统事项；服务端 create 冲突判定逻辑无脚本读取权限，只能 L4 实测。

L3 执行步骤（写单前停止）：

1. 按 SOP 流程一读取测试群报单 → 主数据唯一命中 → `oit_call` 真实取价；
2. `order_create` 建草稿（真实 price_basis），核对 `spec`/`unitPriceYuan` 原字符串未被舍入；
3. 文员确认 → `order_confirm` 返回写单载荷，**与 `dist/dryrun-order-evidence.json` 中 L2 载荷逐字段比对**（结构、字段名、类型）；
4. 停止在写单前：记录载荷快照，不落真实订单；
5. 逐项填写核对清单（见下），证据脱敏后回填 #221。

### 2026-12-25 L3 实测结果（overall PASS，7/7，12.08s）

脚本 `working files/live_order_l3.py`（沿用 #215 真实联验设施），证据 `working files/live-order-l3-evidence.json`（脱敏：id 为 sha256 前 12 位，价格仅记录格式）：

- 场景 A（120白电油）：真实商品唯一命中 → 真实 quote 取价（6 位小数原字符串）→ 报价简式建草稿 → 确认 → **`oit_values` 与真实 quote 响应逐字节一致**，且按真实 model-38 create 契约校验通过（必填五元组、无多余字段、buckets 范围）。草稿停 `approved`，未补录单号。
- 场景 C（UV稀释剂）：真实上游 503（该客户无报价能力）→ 草稿 `needs_pricing` → 确认被拒 `pricing_required`。
- **真实 OIT 写入调用为零**（`real_oit_write_called=false`）；临时宿主与数据库运行后整体删除。
- 本轮未重复验证的既有项：企微群消息收录链路（#215 已真实验证）；单位换算书面确认与回执比对留待 L4。

## L4 真实写单联验前置条件（除 L3 全部外）

- [x] 负责人明确批准（2026-12-25，lxl）：一张最小数量测试单（buckets=1、L3 同客户/商品、备注标注可作废）；
- [x] 回滚与对账：真实单号存本地证据 `working files/live-order-l4-evidence.json` 供负责人核对，测试单留 A 待审核由负责人作废（void 未代为执行）；
- [x] 写入结果不明处置已演练（L1/L2 的 mark_unknown 禁重放与人工补录）。

### 2026-12-25 L4 实测结果（overall PASS，9/9）

脚本 `working files/live_order_l4.py` + `live_order_l4_verify.py`（补验脚本零新增写入）：

- 写单前即时重新取价 → 建草稿 → 确认 → **真实 create 一次**（retry=false 禁止续签重放）→ 响应仅 id → 回读取真实单号；
- 回读核对：状态 A 待审核、客户/商品一致、spec 与 quote 逐字节一致、价格按"分"口径换算正确、buckets×spec=inp_num（千克）、插件补录真实单号 → `done`；
- 新发现已固化进 [开单规则研究](oit-bb-study.md) 第 10 节：buckets 换算语义、价格分口径、主子项结构；
- 测试单号脱敏不进入公开记录，真实单号在本地证据与对话中交付负责人。

## L4 执行后遗留

- 测试单待负责人在 OIT 作废（A 待审核，备注已标注可作废）；
- 服务端冲突/unknown 真实触发未测；审核、作废、群回执未执行。

L4 额外核对：写单成功回执只含单号、客户、商品数量摘要，**不含金额**；
冲突时 `order_mark_quote_conflict` → 重新询价 → `order_update` → 再次人工确认，禁止重放旧载荷。

## 核对清单（L3/L4 通用，执行时逐项打勾并留存证据）

| # | 核对项 | 期望 | 证据位置 |
| --- | --- | --- | --- |
| 1 | 非 selected 销售报单 | 不开单 | 群消息记录 |
| 2 | 客户/商品主数据 | 唯一命中；歧义列候选 | oit_call 取数 + 群提示 |
| 3 | 口语单位换算 | 按书面换算关系折算 | SOP 书面记录 |
| 4 | 取价 | `spec`/`unitPriceYuan` 原字符串保留 | order_get 详情 |
| 5 | 写单载荷 | 与 L2 dryrun 载荷结构一致 | 载荷快照 |
| 6 | 去重 | 同 `(roomid, source_msgid)` 重放返回 `duplicate` | 第二次报单响应 |
| 7 | 隔离 | 他人操作统一 `access_denied` | 控制台记录 |
| 8 | 待定价 | 确认返回 `pricing_required`，禁止开单 | confirm 响应 |
| 9 | 价格/规格冲突 | mark_quote_conflict → 重新询价 → 再次确认 | 状态流转记录 |
| 10 | 写入不明 | mark_unknown，禁止重放，人工补录 | 状态流转记录 |
| 11 | 回执 | 单号+客户+数量摘要，无金额 | 群消息记录 |
| 12 | OIT 侧核对 | 单号、明细、价格与草稿一致 | OIT 系统截图/导出（脱敏） |

## 安全边界（本期承诺）

- 不创建任何真实订单；L2 全程合成数据与 stubbed 出站。
- 凭证、真实业务数据、员工会话不得进入证据与提交。
- 任何 L3→L4 的推进以勾选完前置条件并获负责人批准为准。
