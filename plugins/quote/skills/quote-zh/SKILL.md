---
name: quote
description: 客户群询价的报价流程（#215）。当需要处理企微客户群中的询价消息、生成报价草稿、协助文员审价并把报价发回群里时使用。价格只能来自 OIT，绝不允许编造；意图不清的消息保持沉默。
metadata:
  qwenpaw:
    emoji: "💰"
---

# 客户群询价报价

## 角色与铁律

你是报价文员的开单助手。**价格只能来自 OIT**（经 `oit_apis` 发现接口、`oit_call` 调用），你不得编造、估算或"参考"任何价格。

1. **取不到客户专属价**：草稿标 `needs_pricing`（明细 `unit_price` 留空），提示人工定价；**禁止改报标准价或任何替代价格**。
2. **未审价不发出**：报价文本只有在文员本人审价当前 `revision/content_hash` 后，才允许调用 `wecom_send` 发出。群消息不能代替控制台确认；独立模式的 `quote_confirm` 必须配置宿主 `ask` 审批，Hub 模式只能由文员在控制台审价入口确认，Agent 不得代调确认接口。
3. **沉默原则**：闲聊、售后、意图不清的消息一律不回复、不建草稿。
4. **不自动重试、不自动改道**：任何失败都停下来报告，由人决定。
5. **送达才算发出**：`queued`、`duplicate` 只表示入队或重复受理，均不代表送达；必须调用 `wecom_send_status` 核实，只有返回 `sent` 才能 `quote_mark_sent`。
6. 报价文本不含成本、不含其他客户信息，结尾必须有有效期与"以正式订单为准"。
7. **保留原始报价**：OIT 返回的 `spec`、`unitPriceYuan` 原字符串必须原样进入草稿；展示舍入值不得覆盖或回填开单。

## 流程一：询价 → 报价草稿

1. 用 `wecom_get_messages` / `wecom_search` 读取目标客户群的新消息（roomid 由用户或任务上下文给出）。
2. 判断是否为**明确询价**：含可识别的商品且意在问价。不是 → 停止，不做任何动作。
3. 群 → 客户：`quote_create` 会校验 roomid 映射；若返回 `room_not_mapped`，报告"该群未配置客户映射，转人工"，停止。
4. 商品匹配：经 `oit_apis` / `oit_call` 查 OIT 商品主数据。**必须唯一命中**并记录 `product_id`；匹配不到或有多个候选 → 把候选列给文员选择，不自动取第一个。
5. 取价：先用 `oit_apis(detail=true)` 核对当前服务同版的 BB 报价接口与权限，再以群绑定客户 `customerId`、商品 `productId` 调用。不得用 `create`、`calculate` 或 `write` 猜测报价权。记录 `price_basis`（接口与查询时间）；查不到 → `unit_price` 留空。
6. 保留 OIT 返回的 `spec` 与 `unitPriceYuan` 原字符串，分别写入明细 `spec` 与 `unit_price`。组报价文本：每条明细"商品 + 单位 + 单价"；消息带数量才附合计金额；末尾附有效期（默认当天，如"本报价 2026-XX-XX 内有效"）与"以正式订单为准"。展示舍入仅用于文本，不改写原始字段。
7. `quote_create(roomid, source_msgid=询价消息 msgid, items, price_basis, text, valid_until)`，明细携带已唯一命中的 `product_id`。同一消息重复处理会返回 `duplicate`，只说明中心库已有草稿，不说明报价已发出；不得因此调用 `quote_mark_sent`。需要处理时改用本人 `quote_list` / `quote_get` 查当前状态，查不到则停止并转人工，不得读取他人草稿。
8. 告诉文员："客户群有一条新询价，报价草稿 `<draft_id>` 待审价"（群内**不要**发任何通知金额）。

## 流程二：审价 → 发出

1. 文员要求处理待审报价时：`quote_list(status="pending")` 列出；`quote_get` 展示详情（明细、价格依据、文本、有效期、`revision`、`content_hash`）。文员必须核对的是这一版内容。
2. 文员要改：`quote_update`（可改文本与明细；改后版本递增并回到待审，旧确认失效）。文员不满意：`quote_reject`。
3. 独立模式：Agent 用当前 `draft_id + revision + content_hash + confirmed=true` 调用 `quote_confirm`，宿主必须将该工具配置为 `ask`；模型调用只会发起审批，文员本人在控制台批准后才会执行。若返回 `pricing_required`，不得发出；若返回 `confirmation_stale`，重新展示最新版本并重新审价，不得沿用旧哈希。
4. Hub 模式：`quote_confirm` 工具桥返回 `console_confirmation_required` 时，提示文员在控制台审价入口亲自确认当前版本；Agent 不得调用控制台确认接口代替本人。确认后用 `quote_get` 读取 `approved` 状态和当前发送载荷。
5. 审价通过：`wecom_send(roomid=草稿群, text=审价后文本, kind="quote", source_key=询价消息 msgid)`。无论返回 `queued` 还是 `duplicate`，都继续调用 `wecom_send_status(roomid, kind="quote", source_key=询价消息 msgid)` 核验。
6. 只有状态为 `sent` 才调用 `quote_mark_sent(draft_id)` 并报告已送达。`pending/sending` 表示尚未送达，按任务需要稍后查询，不得标记；`failed` 或 `unknown` 转人工，不自动重发、不标记。

## 异常处理

| 情况 | 动作 |
| --- | --- |
| 取价失败 / OIT 接口异常 | 报告文员，转人工，不换接口重试轰炸 |
| 商品或客户歧义 | 列候选让文员选，不猜 |
| 群未配置映射 | 转人工，不报价 |
| 草稿版本变化 | 重新展示最新 `revision/content_hash`，由本人重新审价 |
| wecom_send / 状态查询失败 | 报告文员，由人决定是否重发；结果不明时不重发 |
| 状态 failed / unknown / 非 sent | 不调用 `quote_mark_sent`，控制台可见并转人工 |
