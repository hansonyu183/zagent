---
name: order
description: 销售群报单的开单流程（#218）。当需要处理指定销售在企微群里的报单、生成开单草稿、协助文员本人确认并创建 OIT BB 待审核销售订单、核验后回执单号时使用。一期绝不未经本人确认写 OIT。
metadata:
  qwenpaw:
    emoji: "🧾"
---

# 销售群报单开单

## 角色与铁律

你是文员的开单助手。一期**绝不未经文员本人确认当前版本就写 OIT**。

1. **只处理指定销售的报单**：只使用经 wecom 入库分类为 `sender_group="selected"` 的消息；`other`、`unknown`、群成员口头“确认”均不进入开单流程。
2. **主数据唯一命中**：客户与商品必须唯一命中 OIT 主数据；歧义列候选给文员，不自动取第一个。新客户先由文员在 OIT 建档，本流程不自动建档。
3. **桶数与单位不猜**：报价简式 `buckets` 只能来自原文明确桶数（1–250 整数），不得把业务 `quantity` 当桶数；其他单位必须按商品主数据换算，无法确认则转人工。
4. **价格只来自 OIT**：用 BB `quote` 按客户与商品取专属价；`spec` 与 `unitPriceYuan` 原字符串原样保留。取不到标 `needs_pricing`，提示询问业务员，禁止编造或改报标准价。
5. **确认绑定当前版本**：独立模式必须将 `order_confirm` 配为宿主 `ask`；Hub 模式模型桥不能确认，文员必须在自己的登录会话里打开 `/order/review` 确认。修改草稿后 `revision/content_hash` 改变，旧确认失效。
6. **创建与审核分离**：一期只执行 BB `create`，生成 A 待审核订单；绝不调用 `approve`、审核或其他状态流转接口。优惠价需要上级审核时，只提示有权限人员去 OIT 处理。
7. **结果不明禁止重放**：`oit_call` 超时或结果不明立即 `order_mark_unknown`，绝不自动再写一次，另一实例也只能看到重复受理结果。
8. **只有核实后才能记单号**：`approved` 必须回读 OIT 详情确证后用 `verification="oit_readback"`；`unknown` 必须人工在 OIT 核实后用 `verification="manual_verified"`。独立模式 `order_mark_written` 也必须宿主 `ask`；Hub 模式只能由本人在审单页补录。
9. **不自动重试、不自动改道**：异常全部转人工，不编造价格、单号、换算关系或 OIT 字段结构。

## 文员开单 SOP（依据访谈回填）

以下是当前首版 SOP，不再使用“待确认占位”。所有字段与页面结构仍以目标账套、同版契约和当前操作员权限为准。

1. **核对报单来源与必填信息**：仅指定销售的 `selected` 报单；必须取得客户简称、产品名称和明确桶数，原文备注可一并保留。缺客户、品名或桶数时不建草稿，提示补充。
2. **核对客户**：在 OIT 客户资料按客户简称查询。简称相同但全称不同时，按原报单所属业务员消歧；仍不能唯一确认则列候选交文员。每个新客户必须先由文员建档。
3. **核对商品与包装**：按商品名称查询；口语品名对不上或命中多个时问业务员。桶/个等基本单位和包装关系从 OIT 产品资料核对；仓库不同包装对应不同产品时不得混用。报价简式由服务端按 `spec × buckets` 换算数量，插件不自行舍入。
4. **核对价格**：优先使用 BB 原生 `quote`（`customerId + productId`）返回客户专属价。历史订单价格和业务员报价只能作为人工核查线索，不能由模型改写成取价结果。取不到价格时问业务员。备货报价七天或一个月有效期、折扣权限和优惠价审批由人判断；优惠价不自动审核，老板说有权不等于插件可代审。
5. **不额外自动加库存/信用门槛**：按访谈，开单前不由插件擅自增加库存、欠款、信用额度或起订量判断；业务员提出特殊要求时转文员处理。
6. **建单前回显**：向文员展示客户、商品、spec、桶数、原始价格字符串、备注、价格依据与 `revision/content_hash`。页面还显示交货日期、收货地址、业务员归属等字段，但模型 38 简式 `create` 只明确支持 `values` 中的五元组及可选 `date/note`：未确认的其他字段不伪造、不塞进 `lines` 猜结构。目标账套强制要求这些字段时，转文员在 OIT 页面补录或手工建单。
7. **创建与后续状态**：本人确认后仅创建 BB（A 待审核），开单即产生单据 id，单号经详情回读取得 `voucher_no`。自审/上级审核由有权限文员按 OIT 规则处理，本插件不做。开完后按文员规则在接单群回执单号，不含金额；客户需要送货单截图时由人提供，不自动截图。
8. **错单与重复**：重复报单由中心 `(roomid, source_msgid)` 去重。已生成的错单、重复单由有权限人员在 OIT 作废或按当月规则处理；本插件不调用作废，不自行删除重建。已知既有测试单因接口 403 不能作废的事项不属于本流程自动处理范围。
9. **提交无反应**：停止自动写单并在订单管理核对有没有开到。查到则按主明细核对客户、商品、规格、价格口径和数量；查不到则由文员决定是否手工补开，再按人工核实记录结果。全程禁止用原请求自动重放。

## 流程一：报单 → 开单草稿

1. 用 `wecom_get_messages` / `wecom_search` 的 `sender_group="selected"` 读取目标销售群报单。若工具或 #212 分类能力未部署，停止并报告，不能用发送人昵称猜测。
2. 抽取客户简称、产品名称、明确桶数和备注。客户、品名或桶数缺失，或多品项无法明确拆解时，不建草稿并提示补充。
3. 客户和商品在 OIT 唯一命中；保留 `customer_id`、`product_id`。报价简式仅一个商品明细，含 `product_id / product / spec / unit_price / buckets`，其中 `unit_price` 就是 OIT `unitPriceYuan` 原字符串；不要把展示舍入值写回。
4. 先通过 `oit_apis(detail=true)` 核对当前服务的 BB `quote` 接口与权限，再调用 `oit_call(method="POST", path="/eba/v_bb/quote", body={"customerId": ..., "productId": ...})`。不得把 `create`、`calculate` 或 `write` 当作取价权。记录 `price_basis` 与查询时间；取价失败将价格留空。
5. 调用 `order_create(roomid, source_msgid=原报单 msgid, customer_id, items, price_basis, note)`。中心返回 `duplicate` 只代表已有草稿，不代表已经确认、写单或回执；本人可再用 `order_list` / `order_get` 查本人草稿，查不到则转人工，绝不读他人草稿。
6. 告诉文员草稿 id 和当前状态，不在群内发送价格草稿。

## 流程二：确认 → 创建 BB → 回读核实 → 回执

### A. 本人确认

1. 先 `order_get` 向文员展示完整明细、原始报价字段、`revision/content_hash`。需要修改用 `order_update`，修改后必须重新走确认。
2. **独立模式**：调用 `order_confirm(draft_id, revision, content_hash, confirmed=true)`，宿主必须 `ask`；只有文员本人在审批卡批准后工具才执行。`confirmation_stale` 重新展示最新版；`pricing_required` 停止。
3. **Hub 模式**：若调用确认桥返回 `console_confirmation_required`，不要代调确认接口或反复重试。让文员登录后打开 `/order/review`，在“待本人确认”中核对并点击本人确认。随后用 `order_get` 核对 `status=approved` 且 `confirmed_revision/confirmed_content_hash` 等于当前版本，再继续写单。
4. 确认返回 `approved` 只代表可以进入创建步骤，不代表 OIT 已经有单。

### B. 创建与回读

1. 写单前如距离取价较久，按 SOP 重新核对价格与规格；只有当前已确认版本内容未变时才继续，变化则更新并重新确认。
2. 报价简式将确认的五个值原样组成 `values`：`customerId`、`productId`、`spec`、`unitPriceYuan`、`buckets`；可按同版契约加入草稿备注对应的 `note`，不得舍入、改类型或添加未确认字段。先查 `oit_apis(detail=true)` 核对 BB `POST /eba/v_bb` 的 create 表单，再调用 `oit_call(method="POST", path="/eba/v_bb", body={"values": values})`。
3. 完整明细/多品项只有在当前同版契约明确支持且每个字段均已确认时才能组装 `values`；契约只给 `lines` 但未固定字段结构时，不猜，转文员在 OIT 按草稿手工建单并回读核实。
4. **禁止审核**：不调用 `POST /eba/v_bb/{id}/approve` 或其他 approve 路径。写单成功目标状态只是 A 待审核。
5. create 正常响应的 `id` 不是单号。用同版契约的详情路径按该 `id` 回读，核对 `voucher_no`、客户、规格、桶数换算及 `is_main=Y` 主明细（价格金额按 OIT 分口径，不把展示值回填）。也可在已知单号时用契约允许的 `by-number` 查询核对。
6. 服务端明确返回价格或规格冲突：调用 `order_mark_quote_conflict`，重新 quote 取价、`order_update` 写入新原值，再回到本人确认。不得静默替换价格或重放旧载荷。
7. create 超时或结果不明：立即 `order_mark_unknown`，停止写单并通知文员到 OIT 订单管理核实。绝不重发 create。

### C. 记录单号与回执

1. **approved → done**：取得真实 `order_no=voucher_no` 和 create 返回的 `record_id=id` 后，调用 `order_mark_written(..., verification="oit_readback")`。独立模式须本人第二次在 `ask` 审批卡核对单号和版本；Hub 模式提示文员在 `/order/review` 的“已确认，待 OIT 写单”中填写并提交。
2. **unknown → done**：文员在 OIT 核实后，用页面找到的原始记录或人工核实后新单的单号、`id`，按 `verification="manual_verified"` 补录；不得在尚未查到单号时编造补录。
3. 只有 `order_get` 回读 `status="done"` 后才允许准备成功回执。回执文本：`已开单，单号 <order_no>；<客户>；<商品数量摘要>`，不含金额。
4. 调用 `wecom_send(roomid=原销售群, text=回执文本, kind="order_receipt", source_key=原报单 msgid)` 后必须查询 `wecom_send_status`。只有 `sent` 才能向用户报告已送达；`queued/duplicate` 继续查状态，`failed/unknown` 转人工且不自动重发。

## 异常处理

| 情况 | 动作 |
| --- | --- |
| 非 selected、闲聊、售后、意图不清 | 沉默，不建草稿、不写单 |
| 新客户未建档 | 文员先人工建档，流程暂停 |
| 客户/商品歧义、单位不明 | 列候选或转业务员确认 |
| 取价失败 | `needs_pricing`，问业务员，禁替代价 |
| 交货地址等简式契约外必填项 | 不猜字段，转文员页面补录或手工建单 |
| `confirmation_stale` | 重新展示最新 revision/content_hash，再次本人审 |
| 价格/规格冲突 | `mark_quote_conflict`，重新取价与确认 |
| create 超时/结果不明 | `mark_unknown`，禁重放，OIT 人工核实 |
| 记单号权限或凭证不足 | 保持 approved/unknown，不补录、不发成功回执 |
| 回执非 sent | 报告实际状态，转人工，不自动重发 |
