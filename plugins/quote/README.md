# quote（企微客户群询价报价插件，#215）

客户专属服务群询价 → OIT 客户专属价 → 报价草稿 → **文员在 QwenPaw 控制台亲自审价当前版本** → 群机器人发送 → 核实实际送达。

父级规格：zagent #214；出站：#211（`wecom_send` / `wecom_send_status`）；取价：#189（`oit_apis` / `oit_call`）。

## 职责边界

- 本插件负责报价草稿、中心去重、所有权隔离、版本化人工审价和报价技能 `skills/quote-zh`。
- 不直连 webhook。审价通过后由 Agent 调 `wecom_send(kind="quote", source_key=询价消息 msgid)`，再调 `wecom_send_status` 核实。
- `queued`、`duplicate` 均不代表送达。只有状态 `sent` 才能 `quote_mark_sent`；`failed`、`unknown` 或其他非 `sent` 状态转人工，不自动重发。
- 不解析消息、不取价；模型不得编造价格，取不到为“待人工定价”。不做 OIT 正式报价单或全自动免审价报价。

## 配置（仅管理员）

```json
{
  "room_customers": [
    {"roomid": "room-synth-1", "customer_id": "cust-synth-1"}
  ]
}
```

- `room_customers`：企微群 roomid → OIT 客户 ID。未配置映射返回 `room_not_mapped`，转人工。
- 同一 roomid 只取第一条有效映射；缺字段项忽略。

## 工具

| 工具 | 作用 |
| --- | --- |
| `quote_create` | 建草稿；中心库按 `(roomid, source_msgid)` 唯一去重；任一无价明细进入 `needs_pricing` |
| `quote_list` | 本人草稿摘要，可按状态筛选；不返回他人草稿 |
| `quote_get` | 本人草稿详情，包含 `revision` 与 `content_hash` |
| `quote_update` | 修改待审／待定价／已驳回草稿；版本递增、内容哈希更新，旧确认失效 |
| `quote_reject` | 驳回，之后可修改重新提交 |
| `quote_confirm` | 独立模式请求控制台人工审价；必须配置宿主 `ask`，绑定当前版本哈希 |
| `quote_mark_sent` | 标记已发送（仅 `approved`；Hub 中心端额外强制核验匹配的报价 outbox 为 `sent`） |

通用约束：

- 所有工具要求宿主可信身份；他人草稿与不存在返回同一 `access_denied`。
- 草稿按 `(roomid, source_msgid)` 全局唯一，但创建者隔离不变；重复创建只返回 `duplicate`，不泄露已有内容，也不表示已经发送。
- 报价文本超过 1800 字节拒绝，不静默截断。
- 明细每条含 `product` / `unit`，可选 `product_id` / `spec` / `quantity` / `amount`；`unit_price` 保留 OIT `unitPriceYuan` 原字符串或为空待人工定价。
- 确认返回 `confirmed_by`、`revision`、`content_hash`；`confirmation_stale` 必须重新展示并审价，`pricing_required` 禁止发出。

## 控制台本人审价

### 独立运行时

将 `quote_confirm` 的宿主工具策略配置为 **`ask`**，不得设为 `allow`。Agent 只能发起审批；文员本人核对当前 `revision/content_hash` 对应内容并在控制台批准后，工具才执行。群通道直接拒绝。若未配置 `ask`，不满足本插件的人工审价部署要求。

### Hub 中心模式

发布包包含 `quote/`、`quote_hub/` 与 `personal_bridge/`。中心端独占配置和 `plugin-data/quote/quote.db`，个人实例通过 `QUOTE_BRIDGE_TOKEN` / `QUOTE_BRIDGE_SOCKET` 调用 `/quote/tool`，不创建个人报价库，也不自报用户身份。

- 所有个人运行时共享同一中心唯一约束，避免两个实例对同一消息分别建单、分别批准。
- 模型桥的 `quote_confirm` 固定返回 `console_confirmation_required`，不能审价。
- Hub 个人桥的 `quote_mark_sent` 由 `QuoteControl` 专门处理，不调用只检查 `approved` 的通用处理器。它核验当前用户是确认人、确认版本与当前 `revision/content_hash` 一致，并通过组合中心注入的只读核验函数查询 wecom outbox：目标群、`source_key=来源 msgid`、`kind="quote"`、正文与已批准文本完全一致且状态为 `sent` 才允许落库。未入队、`pending`、`sending`、`failed`、`unknown`、正文不一致或核验函数不可用均拒绝，草稿保持原状态。
- 文员通过已登录控制台向 `POST /quote/console/confirm` 提交 `draft_id`、`revision`、`content_hash`、`confirmed=true`。Hub 从登录令牌解析本人，接口不接受运行时桥身份；未登录返回 401，越权返回 403，旧版本返回 409。
- 管理员在插件配置页维护中心 `room_customers`。中心组件复用与 wecom 相同的 QwenPaw Hub 管理接口，真实多实例部署仍需单独联验，不以单元测试代替。

### 与 OIT、wecom 共用同一中心 Hub 和 socket

`quote_hub/combined.py` 提供 `install_quote_stack` 与 uvicorn 工厂入口。它把 OIT（可选）、wecom、quote 的个人桥路由和 Console 确认路由挂到同一个 Hub 上，只用一套 Hub lifespan；`personal_caller` 按插件分别签发临时令牌，但三个插件的 `*_BRIDGE_SOCKET` 指向同一个受信 socket。wecom 中心调度/出站只由组合生命周期启动和关闭一次。

部署前备份 Hub 数据与凭证库。将 `wecom.zip`、`quote.zip` 的解压内容和 OIT 的中心组件放在同一个仅管理员可写的组件目录后：

```sh
export PYTHONPATH=/absolute/path/to/components
export QWENPAW_HUB_DIR=/absolute/path/to/hub-data
export QUOTE_STACK_BRIDGE_SOCKET=/absolute/path/to/hub.sock
export OIT_CONTRACTS=/absolute/path/to/oit/contracts
umask 077
python -m uvicorn quote_hub.combined:create_app --factory \
  --uds "$QUOTE_STACK_BRIDGE_SOCKET" --workers 1
```

- 不设置 `OIT_CONTRACTS` 时组合 OIT 之外的两个组件；正式保留现有 OIT 的部署必须设置它并核对既有 OIT 配置未被覆盖。
- `wecom_hub.control` 以 `wecom` 包路径引用核心模块，因此解压时保留 zip 顶层目录结构，并把共同父目录放进 `PYTHONPATH`。
- 组合中心启动后，管理员分别在 `plugin/oit`、`plugin/wecom`、`plugin/quote` 配置页核对配置；quote 的本人确认继续使用已登录控制台 `POST /quote/console/confirm`。
- 停用组合应用即同时停止 wecom 调度和出站并关闭两个中心库。不要再用单个插件包的 `*_hub:create_app` 重复启动同一 Hub 数据目录。

## Agent 模板（报价方向）

1. 安装 `wecom`（≥0.4.0）、`quote`（≥0.3.0）与 `oit`，启用本插件提供的 `quote` 技能。
2. wecom 配置收录、调度、出站目标及独立 `send_grants`；quote 配置群客户映射；oit 绑定文员本人授权。
3. 按上述部署模式配置控制台审价：独立模式 `quote_confirm=ask`，Hub 模式部署中心组件并使用控制台确认入口。
4. 发送后必须查询 `wecom_send_status`，只有 `sent` 才标记，失败或结果不明转人工。

## 构建与验证

```bash
python plugins/quote/build.py
PYTHONUTF8=1 python -B plugins/quote/tests/unit_quote.py
PYTHONUTF8=1 python -B plugins/quote/tests/unit_quote_bridge.py
PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/quote/tests/e2e_quote.py
QWENPAW_SOURCE=/absolute/path/to/QwenPaw-0ba5923f6 \
  PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/quote/tests/unit_quote_hub.py
QWENPAW_SOURCE=/absolute/path/to/QwenPaw-0ba5923f6 \
  PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/quote/tests/unit_quote_console.py
```

- `unit_quote.py`：版本哈希、修改后重新审价、中心跨连接去重及所有权隔离。
- `e2e_quote.py`：真实 PluginTestHost `ask` 审批，覆盖模型发起后等待、本人拒绝、群通道拒绝和批准当前版本。
- `unit_quote_hub.py`：中心库跨个人调用去重、模型桥禁确认与控制台方法。
- `unit_quote_console.py`：真实 Hub 登录路由、未登录拒绝、旧版本冲突与本人确认。
- `unit_quote_stack.py`：OIT/wecom/quote 同 Hub、同 socket 加载，三个临时令牌相互独立，生命周期只启动和关闭一次。
- `unit_quote_delivery.py`：中心 `quote_mark_sent` 对未入队、`pending`、失败、`unknown`、正文不一致和核验器缺失均拒绝，只在匹配批准文本的 outbox 为 `sent` 时落库。
- `e2e_combined_hub.py`：组合工厂上的合成全流程与去重回归（桥请求经同一 ASGI 应用传输）。
- `e2e_combined_uds.py`：macOS/Linux 上使用真实 uvicorn UDS 监听和个人插件默认 UDS transport 验证 OIT/wecom/quote 同 socket 与报价全流程。运行命令：

  ```bash
  python plugins/wecom/build.py && python plugins/quote/build.py
  QWENPAW_SOURCE=/absolute/path/to/QwenPaw PYTHONUTF8=1 \
    "<QwenPaw Python>" -B plugins/quote/tests/e2e_combined_uds.py
  ```

  非 AF_UNIX 平台返回 `BLOCKED` 和退出码 3。证据写入 `plugins/quote/dist/combined-uds-evidence.json`，只含布尔检查与包哈希。
- `live_quote_sim.py`：真实企微测试群与机器人、OIT 工具边界模拟；不是实际 OIT 联验。

真实客户群 + 真实 OIT + 真实 Hub 多实例联验仍需单独执行并记录宿主、插件、服务与契约版本；不得用合成或模拟结果替代。
