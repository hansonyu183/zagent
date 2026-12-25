# quote（企微客户群询价报价插件，#215）

客户专属服务群中的询价消息 → OIT 客户专属价 → 报价草稿 → **文员在 QwenPaw 控制台审价** → 经 wecom 插件群机器人发回群里。

父级规格：zagent #214；出站通道：#211（`wecom_send`）；取价：#189（`oit_apis` / `oit_call`，来源 OIT）。

## 职责边界

- 本插件只管**报价草稿与人工审价状态机**、群 → 客户映射校验、报价技能（`skills/quote-zh`）。
- **不直连 webhook**：报价文本由 Agent 在 `quote_confirm` 后调用 `wecom_send(kind="quote", source_key=询价消息 msgid)` 发出，再 `quote_mark_sent`。
- **不解析消息、不取价**：理解询价、匹配 OIT 主数据、按客户取价由 Agent 按技能执行；模型不得编造价格，取不到为"待人工定价"。
- 不做 OIT 正式报价单、不做全自动免审价报价（二期）。

## 配置（仅管理员）

```json
{
  "room_customers": [
    {"roomid": "room-synth-1", "customer_id": "cust-synth-1"}
  ]
}
```

- `room_customers`：企微群 roomid → OIT 客户 ID。未配置映射的群 `quote_create` 返回 `room_not_mapped`，转人工，不自动报价。
- 同一 roomid 只取第一条有效映射；缺字段项忽略。

## 工具

| 工具 | 作用 |
| --- | --- |
| `quote_create` | 为询价消息建草稿；`(roomid, source_msgid)` 唯一去重（重复返回 `duplicate`）；任一明细 `unit_price` 为空即 `needs_pricing` |
| `quote_list` | 本人草稿摘要，可按 `status` 筛选 |
| `quote_get` | 本人草稿详情（明细 / 价格依据 / 文本 / 有效期） |
| `quote_update` | 修改待审 / 待定价 / 已驳回草稿，改后回到待审或待定价 |
| `quote_reject` | 驳回，之后可修改重新提交 |
| `quote_confirm` | 审价通过 → `approved`，返回发送所需文本；`needs_pricing` 返回 `pricing_required` 禁止确认 |
| `quote_mark_sent` | 实际发出后标记 `sent`（仅 `approved` 可操作） |

通用约束：

- 所有工具要求宿主可信身份；草稿按创建者隔离，他人草稿与不存在同一拒绝报文。
- 报价文本超过 1800 字节拒绝（与 `wecom_send` 对齐），不静默截断。
- 明细每条含 `product` / `unit`（必填）、`unit_price`（OIT `unitPriceYuan` 原字符串、人工定价数值或空 = 待定价），可选 `product_id` / `spec` / `quantity` / `amount`。
- OIT 返回的 `spec` 与 `unitPriceYuan` 必须原样保存；展示时的舍入值不得覆盖原字符串，也不得回填后续开单。

## Agent 模板（报价方向）

QwenPaw 内置模板为 default/local/qa；报价 Agent 以 default 模板创建后按下述清单配置即成为"报价模板"：

1. **安装插件**：`wecom`（≥0.4.0，含调度与出站）、`quote`（本插件）、`oit`（取价与主数据）。
2. **启用技能**：本插件通过 `register_skills` 提供 `quote` 技能（`skills/quote-zh/SKILL.md`），安装后按宿主技能入口启用。
3. **管理员配置**：
   - wecom：`datasets`（收录客户群）、`schedule`（近实时收录）、`outbound.targets`（报价群 webhook）；
   - quote：`room_customers`（群 → OIT 客户）；
   - oit：按 #189 绑定文员本人的 OIT 操作员授权。
4. **使用**：文员与自己的 Agent 对话完成审价（`quote_list` / `quote_get` / `quote_update` / `quote_confirm`），Agent 按技能完成发送与标记。

## 构建与验证

```bash
python plugins/quote/build.py            # 生成 dist/quote.zip（顶层 quote/，含 skills/）
PYTHONUTF8=1 python -B plugins/quote/tests/unit_quote.py        # 离线单元回归（合成数据）
```

宿主端到端（PluginTestHost + 发布 zip + 独立 mode=ro 回读）：

```bash
PY="/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe"
PYTHONUTF8=1 "$PY" -B plugins/quote/tests/e2e_quote.py
```

真实客户群 + 真实 OIT 的联验（询价 → 取价 → 审价 → 机器人报价）需真实环境单独执行并记录，不以模拟结果替代。
