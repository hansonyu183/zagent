# OIT 销售订单（BB）开单规则研究（#218）

2026-12-25 实测。来源：`oit.bytesucceed.com:8443` model-38（manifest version `13bc0ae8…`）、ky 账套真实数据 + 同版真实契约 `contracts-model38/oit.openapi.json`（1038 操作）。
**全程只读**：登录、GET 列表/详情、POST quote 取价、POST editor 表单元数据；未执行任何 create/approve/void 等写入，未创建真实订单。本文不含真实客户名、商品名、单号、金额、价格。

## 1. BB 是什么

BB = **销售订单**（详情 `name` 字段实测为"销售订单"）。路由前缀 `/api/v1/eba/v_bb`，账套 ky。

## 2. 状态机（实测 states 全量）

| code | 名称 | 说明 |
| --- | --- | --- |
| A | 待审核 | 创建后的初始状态 |
| B | 已审核 | `POST /{id}/approve` |
| C | 已完成 | `POST /{id}/complete` |
| D | 已作废 | `POST /{id}/void` |
| F | 等待审核 | 审核流中间态 |
| G | 正在审核 | 审核流中间态 |

配套动作：`unapprove`（反审核）、`uncomplete`、`unvoid`、`withdraw`（撤回）、`send`。
**对 order 插件的含义**：写单成功（`order_mark_written` 记单号）只到 A 待审核；审核是文员后续独立动作，一期 order 插件不负责审核，回执单号即可。

## 3. 创建契约（`POST /api/v1/eba/v_bb`，实测 schema）

```jsonc
{ "type": "BB", "action": "create", "id": null,
  "values": {                     // 单商品简式（additionalProperties: false）
    "customerId": "…",            // 必填
    "productId": "…",             // 必填
    "spec": "…",                  // 必填，字符串，原样来自 quote
    "unitPriceYuan": "…",         // 必填，字符串，原样来自 quote
    "buckets": 3,                 // 必填，整数 1–250
    "date": "YYYYMMDD",           // 可选
    "note": "…"                   // 可选
  } }
```

- 多品项走另一种 values：`{ "lines": […] }`（additionalProperties: true，契约未逐字段固定）。
- 还支持 `action: "reference"` + `source: {type, id, items[]}` 从源单引用生成。
- 创建响应：`data: { voucherType, id, readback }`——**单号需用 id 回读详情**（`voucher_no` 在通用头），或 `GET /eba/v_bb/by-number/{number}` 按号查。
- **与 order 插件一致性**：简式必填五元组与 `order_confirm` 返回的 `oit_values` 完全对齐；`buckets` 1–250 整数边界一致。

## 4. 取价契约（`POST /eba/v_bb/quote`）

请求 `{customerId, productId}` → `data {customerId, productId, spec, unitPriceYuan}`，全部字符串。
**实测**：`unitPriceYuan` 为 **6 位小数**的纯数字字符串，`spec` 非空。
→ 印证铁律"原字符串透传、禁止展示舍入值覆盖"：6 位小数精度任何格式化都会破坏。

## 5. 真实 BB 单据结构（实测详情 sections）

| section | 关键字段 | 规则要点 |
| --- | --- | --- |
| 通用头（原值） | voucher_no、voucher_date(YYYYMMDD)、state、create/check 人日期、note_info、ext_1..8 | 单号与状态在通用头 |
| 物资头（金额为存储值） | eba_id（客户）、amount、discount、discount_amount、money_factor、money_type、should_amount、pre_amount | 客户=物资头 eba_id |
| 物资主子项（数量及金额为存储值） | res_id/res_name/res_model/res_spec；**inp_num + inp_unit_type_id/name + inp_num_factor → std_num + std_unit_type_id/name**；inp_price、inp_amount、tag_price/tag_amount、discount_price、tax_rate/tax_price/tax_amount、total_amount、batch_no、ref_voucher_no | 数量与价格均为多轨制 |
| 行属性 / 头属性 | attr_id、attr_val | 扩展属性键值 |
| 通用引用（原值） | — | 引用来源 |

### 5.1 数量双轨制（单位硬校验的真实机制）

- 录入侧：`inp_num`（录入数量）+ `inp_unit_type`（录入单位）；
- 换算：`inp_num_factor`（换算系数）；
- 标准侧：`std_num` + `std_unit_type`。
- 单位主数据（实测 ky 账套全量）：**个、千克、吨、年、张、桶、次、车**。
- → "3 桶"应映射为 inp_num=3 + inp_unit=桶，经 factor 折算千克；无 factor 的商品不能猜换算——与 order 技能"单位无法换算转人工"一致。

### 5.2 价格多轨制

- `tag_price/tag_amount`（牌价）≠ `inp_price`（录入单价，来自 quote）≠ `discount_price`（折后价）；
- 建单表单默认值（editor create 实测）：`discount=100.0000`、税率 `13.00`、`taxInclusive=true`、`partyKind=A`、日期默认当天（YYYYMMDD）；
- 金额均"存储值"字符串——回执与对账不得用展示值重算。

## 6. 对联验清单的更新建议

1. L3 半真实联验的取价核对：确认 `unitPriceYuan` 6 位小数字符串原样进入 `oit_values`；
2. 写单后回读：create 响应只有 id，须经详情回读取 `voucher_no` 再回执；
3. `unknown` 人工核实路径可用 `GET /eba/v_bb/by-number/{number}`（按号查）或列表按 date 过滤核对；
4. 多品项报单（lines 形式）契约未逐字段固定，一期继续走"单商品简式或转人工"，不擅自组 lines。

## 7. 未覆盖事项

- 未实测任何写入（create/approve），create 的冲突返回（价格/规格冲突）形态仍未验证；
- `calculate`（试算）会执行账套已发布脚本，未调用；
- BB 列表分页参数仅实测 `pageSize`；`send` 动作语义未研究；
- 本研究基于 ky 账套当前数据，不代表其他账套配置相同。
