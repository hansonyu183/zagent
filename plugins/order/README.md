# order（企微销售群报单开单插件，#218）

销售群内自然语言报单（"某公司 A 货 3 桶"）→ 主数据唯一命中 + 单位硬校验 → OIT 客户专属价 → 开单草稿 → **文员控制台确认** → `oit_call` 写 OIT 产品销售订单 → 机器人回执单号。

父级规格：zagent #214；触发依赖：#212（`sender_group=selected`）；出站：#211（`wecom_send`）；写单与取价：#189（oit 插件）。

## 职责边界

- 本插件只管**开单草稿与确认状态机**、明细硬校验、开单技能（`skills/order-zh`）。
- **不直连 OIT、不直连 webhook**：`order_confirm` 返回写单载荷，Agent 按文员 SOP 经 `oit_call` 写单；回执经 `wecom_send(kind="order_receipt", source_key=报单消息 msgid)`。
- 一期只做人工确认，不做全自动开单（二期）。

## 状态机

```
pending / needs_pricing → approved → done（记单号）
pending / needs_pricing → rejected →（修改后）pending / needs_pricing
approved → needs_pricing（价格或规格冲突，重新询价并再次确认）
approved → unknown（写入结果不明，禁止自动重放）→ done（人工核实补录单号）
```

- `needs_pricing` 确认返回 `pricing_required`，禁止确认。
- 草稿按 `(roomid, source_msgid)` 唯一去重；按创建者隔离，他人与不存在同一拒绝。

## 工具

| 工具 | 作用 |
| --- | --- |
| `order_create` | 建开单草稿；完整明细要求 OIT `product_id`、商品名、`unit`、正数 `quantity`；单商品报价简式要求 `spec`、`unit_price` 原字符串与 1–250 整数 `buckets`；`unit_price` 空 = 待人工定价 |
| `order_list` / `order_get` | 本人草稿摘要（可状态筛选）/ 详情 |
| `order_update` | 修改待确认 / 待定价 / 已驳回草稿 |
| `order_reject` | 驳回，可改后重新提交 |
| `order_confirm` | 文员确认 → `approved`，返回写单载荷；报价简式另返回原始 `oit_values`，可直接作为 BB 创建的 `values` |
| `order_mark_written` | 补录 OIT 单号 → `done`（`approved` / `unknown` 可操作） |
| `order_mark_unknown` | 写入结果不明 → `unknown`，禁止自动重放 |
| `order_mark_quote_conflict` | 价格或规格冲突 → `needs_pricing`，作废旧确认；重新询价更新后必须再次人工确认 |

报价简式一次只允许一个客户、一个产品。`buckets` 只能来自明确桶数，不得把业务 `quantity` 直接当成桶数；多品项或单位换算不明确时继续使用完整明细，无法确定则转人工。展示舍入值不得覆盖 OIT 的 `spec` / `unitPriceYuan` 原字符串。

## 文员开单 SOP（待确认）

技能中 SOP 一节为**占位**。第一个任务是与文员梳理书面 SOP，确认后替换 `skills/order-zh/SKILL.md` 对应小节；程序严格按 SOP 执行，SOP 没有的步骤不自行发明。

访谈时使用 [文员开单 SOP 访谈提纲](docs/sop-interview.md)。访谈记录与附件必须脱敏，确认后的步骤清单回填到 #218；若必填字段超出现有结构，同步扩展工具、校验和测试。

## Agent 模板（开单方向）

与报价方向同一模板（default 模板创建 Agent）：

1. 安装 `wecom`（≥0.4.0）、`oit`、`order`（本插件）；报价方向再装 `quote`。
2. 启用本插件提供的 `order` 技能。
3. 管理员配置：wecom `datasets` + `schedule` + `outbound.targets`（销售群）；oit 绑定文员本人操作员授权（#189）。
4. #212 落地后，技能仅处理 `sender_group="selected"` 的销售报单。

## 构建与验证

```bash
python plugins/order/build.py            # dist/order.zip（顶层 order/，含 skills/）
PYTHONUTF8=1 python -B plugins/order/tests/unit_order.py
PY="/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe"
PYTHONUTF8=1 "$PY" -B plugins/order/tests/e2e_order.py
# 联验演练（dryrun）：合成报单样例 → 草稿 → 确认 → 写单载荷只记录不发送
PYTHONUTF8=1 "$PY" -B plugins/order/tests/dryrun_order.py
```

真实销售群 + 真实 OIT 的联验（报单 → 确认 → 写单 → 回执）需真实环境单独执行并记录，不以模拟结果替代。联验准备方案、分层步骤（演练 → 半真实 → 真实写单）与核对清单见 [联验准备](docs/joint-verification.md)；合成报单样例见 `tests/fixtures/sales-messages.json`。OIT 销售订单（BB）真实契约与数据结构研究见 [开单规则研究](docs/oit-bb-study.md)（2026-12-25 只读实测，model-38）。
