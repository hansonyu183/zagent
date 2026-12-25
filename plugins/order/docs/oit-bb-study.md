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

## 8. 第二轮：多行单与商品主数据（同日追加实测）

### 8.1 多行 BB 单真实存在

近 10 张单中找到一张 14 行明细的真实 BB（已审核）：每行均有 `inp_num` 与 `inp_num_factor`，该单全部行 inp_unit=std_unit=千克。
→ 多品项开单在 OIT 真实使用中存在；但简式 create 的 `lines` 形式契约仍未逐字段固定，一期策略不变（单商品简式或转人工）。

### 8.2 商品主数据的价格/数量规则字段（实测 values）

| 字段 | 含义 | 与开单的关系 |
| --- | --- | --- |
| `res_unit_type` / `ass_unit_type` | 主单位 / 辅助单位 | 单位硬校验与换算来源 |
| `out_ref_price` | 销售参考价 | 价格参照 |
| `out_floor_price` | 最低售价 | 推测为价格底线约束（见 8.3） |
| `in_ref_price` | 采购参考价 | 与销售开单无关 |
| `price_dot_num` | 价格小数位（实测=4） | **展示/录入精度** |
| `num_dot_num` | 数量小数位（实测=2） | 数量精度 |
| `floor_num` / `ceil_num` | 数量上下限 | 数量校验候选 |

### 8.3 价格关系实测（仅布尔结论，不含数值）

对同一真实客户+商品：quote 专属价 **低于** `out_ref_price`（销售参考价）、**高于** `out_floor_price`（最低售价）。
→ 推测服务端核价区间为 [最低售价, 参考价]；**仅为单样本观察，不作规则断言**，create 冲突的真实触发条件仍需 L4 实测。

### 8.4 展示精度 ≠ 存储精度（铁律的直接实证）

该商品 `price_dot_num=4`，而 quote 返回 6 位小数。
→ OIT 自身就是"存储 6 位、展示 4 位"，`oit_values` 必须保留 6 位原字符串；用展示值回填会直接改变写入价格。

### 8.5 客户主数据无价格等级字段

客户 values 中价格相关字段仅 `eba_type`、`groups`，无价格等级/折扣字段。
→ ky 账套的专属价不来自客户主数据上的价格等级字段，quote 内部定价逻辑对插件保持黑盒，**禁止绕开 quote 自行算价**。

## 9. 第三轮：能力边界（如实记录）

- `POST /eba/v_bb/fields`（字段级动态规则）：ky 账套返回 **503「当前账套的这项能力不可用」**——该能力未启用，字段级规则无法从该接口获取。
- `GET /_admin/sources/voucher`（已发布 voucher 校验脚本）：**403 无权限**——服务端校验脚本不可读，create 的服务端核价/冲突逻辑无法从脚本研究。
- 结论：技术规则可从契约+主数据+真实单据提取；**服务端冲突判定与文员操作习惯是仅有的两类系统外信息**，前者只能 L4 实测，后者才需要与文员沟通。

## 10. L4 真实写单实测（2026-12-25，负责人批准后执行，仅一张测试单）

在 ky 账套创建了一张真实 BB 测试单（备注"ZAgent L4 联验测试单（#218），可作废"），只读回读核对 9/9 通过。真实单号不进入本文（留本地证据供对账）。**buckets=1、单商品、创建一次、未审核未作废**。

### 10.1 buckets 的真实语义（实测）

`spec` 是**桶规格（千克/桶）**：测试单 spec="140.0"、buckets=1 → 存储 `inp_num=140.0000`（千克）。
即 **inp_num = buckets × spec**，录入单位与标准单位均为千克。
→ "桶"是报价简式的包装入口，OIT 服务端按 spec 完成换算，无需插件自行折算千克。

### 10.2 价格口径（实测，重要）

- quote 的 `unitPriceYuan`：**元/千克，含税**，6 位小数字符串；
- BB 存储值**单位是分**（元×100，与 ds_012 "金额除以 100"口径一致）：
  - `tax_price`（含税）= quote 值 × 100；
  - `inp_price`（不含税）= tax_price ÷ 1.13，4 位小数（税率 13%）；
  - `total_amount` = tax_price × inp_num（分）。
- → 回读核对必须按"分"口径比较；若未来回执含金额须 ÷100（一期回执不含金额，无影响）。

### 10.3 主子项结构（实测）

明细区段含 `is_main=Y/N` 主副两行（副行伴随主行生成）。回读校验、商品核对只看 `is_main=Y` 主行，不能把副行当作第二条明细。

### 10.4 L4 未覆盖（如实说明）

- 服务端价格/规格冲突的真实触发未测（为避免产生第二张真实单，未用旧价重复 create）；
- `unknown` 真实超时场景未制造（本地状态机已在 L1/L2 验证）；
- 审核（approve）、作废（void）未执行，测试单留 A 待审核由负责人处置；
- 群回执未发（回执链路 #215 已真实验证，且一期回执不含金额）。
