# order（企微销售群报单开单插件，#218）

指定销售在企业微信群报单 → #212 分类为 `selected` → 客户/商品唯一命中与价格核对 → 中心开单草稿 → **文员本人确认当前版本** → 创建 OIT BB 销售订单（A 待审核，不自动审核）→ 回读取得单号 → 机器人回执并核验送达。

父级规格：#214；分类：#212；自动收录与出站：#210/#211；取价与写单：#189/#226（模型 38）。操作步骤详见 **[流程说明书与控制台审核指南](docs/flow-and-console-guide.md)**。

## 职责与硬边界

- 本插件负责草稿、中心去重、版本化本人确认、写入核实状态与 `order` 技能；不直连 OIT、不直连 webhook。
- 一期只做人工确认，不做全自动免确认开单，不自动审核、不自动作废。
- 成功回执必须先有 OIT 回读或人工核实的单号；只有 `wecom_send_status=sent` 才算回执送达，回执不含金额。
- 独立模式必须将 `order_confirm` 和 `order_mark_written` 都设为宿主 **`ask`**，不得设为 `allow`。

## 中心去重与部署形态

发布包包含 `order/`、`order_hub/`、`personal_bridge/`。

- **独立运行**：个人实例独占自己的 `order.db`。`order_confirm` 与 `order_mark_written` 在 Console 会话触发宿主 `ask` 审批卡，只能由本人批准。企业多实例部署不能只靠各库自己的 UNIQUE 约束。
- **Hub 中心模式**：中心独占 `plugin-data/order/order.db`。个人运行时经 `ORDER_BRIDGE_TOKEN` / `ORDER_BRIDGE_SOCKET` 调用 `/order/tool`，桥组件自动注入临时身份凭据；个人实例不建中心业务副本、不传自报用户身份。
- 中心按 `(roomid, source_msgid)` 全局唯一，重复创建仅返回 `duplicate`，不泄露创建者草稿。两个文员实例并发处理同一报单也只能产生一个草稿、一个本人确认候选；unknown 后同样禁止跨实例重放。
- Hub 模型桥的 `order_confirm` 固定返回 `console_confirmation_required`，`order_mark_written` 固定返回 `console_verification_required`。文员通过已登录会话的 **`/order/review`** 审单页本人操作。

## 版本化确认与核实规则

草稿包含 `revision/content_hash`，并记录 `confirmed_by/confirmed_revision/confirmed_content_hash` 和 `written_by/written_revision/written_content_hash/verification/oit_record_id`。

- 修改草稿会递增版本、更新哈希并清除旧确认；旧版本返回 `confirmation_stale`。
- `needs_pricing` 确认返回 `pricing_required`。
- `approved` 只能以 `verification="oit_readback"` 记单号，表示已按 create 返回 `id` 回读详情取得 `voucher_no`。
- `unknown` 只能以 `verification="manual_verified"` 补录，表示人已去 OIT 订单管理核实；核实前禁止重新写单。
- 记录单号时同时提交 `record_id`（create 返回的记录 id／核实记录标识）与当前 `revision/content_hash`。

## 状态机

```text
pending / needs_pricing → approved → done
pending / needs_pricing → rejected →（修改后）pending / needs_pricing
approved → needs_pricing（价格或规格冲突，重新询价并再次确认）
approved → unknown（结果不明，禁止重放）→ done（人工核实补录）
```

工具共九个：`order_create`、`order_list`、`order_get`、`order_update`、`order_reject`、`order_confirm`、`order_mark_written`、`order_mark_unknown`、`order_mark_quote_conflict`。

## 文员 SOP 与模型 38 边界

首版 SOP 已按访谈回填到 `skills/order-zh/SKILL.md`：客户简称 + 商品名 + 明确桶数，按业务员消歧同名客户、新客户先由文员建档、OIT BB quote 取专属价、不擅自加库存信用门槛、创建后人工审核分工、群回执单号与送货单截图由人处理。

模型 38 的 BB `create` 只创建 A 待审核，单号需用返回 `id` 回读详情取得 `voucher_no`；报价 `unitPriceYuan` 原字符串不得舍入。简式 `values` 支持五元组及可选 `date/note`；交货地址等简式契约外字段不伪造，账套强制要求时转文员在 OIT 补录或手工建单。多品项 `lines` 字段结构未完全固定前不自动猜组。

原始访谈与后台观察仍保存在 [访谈记录](docs/sop-interview.md)，接口结构研究见 [BB 规则研究](docs/oit-bb-study.md)。

## 构建与验证

```bash
python plugins/order/build.py
PYTHONUTF8=1 python -B plugins/order/tests/unit_order.py
PYTHONUTF8=1 python -B plugins/order/tests/unit_order_review.py
PYTHONUTF8=1 python -B plugins/order/tests/unit_order_bridge.py
PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/order/tests/e2e_order.py
PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/order/tests/dryrun_order.py
QWENPAW_SOURCE=/path/to/QwenPaw-0ba5923f6 PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/order/tests/unit_order_hub.py
QWENPAW_SOURCE=/path/to/QwenPaw-0ba5923f6 PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/order/tests/unit_order_console.py
WECOM_212_SOURCE=/path/to/wecom-212/plugins/wecom PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/order/tests/e2e_order_selected.py
```

`e2e_order_selected.py` 使用 #212 实际的分类入库和查询代码，与 order 发布 zip 联测；测试目录本身保持只读，数据全部为合成内容。

## 联验边界

当前代码与路由验证不等于生产上线。真实销售群 + #212 当前候选 + 模型 38 端到端仍需在明确授权环境中逐单验收；任何真实写单必须先出示真实群报单，不以合成样例代开真实单，且未授权时写单调用为零。
