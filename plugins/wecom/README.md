# wecom（企业微信增量同步与授权查询插件）

QwenPaw 独立插件：将企业微信中**已授权**的数据按数据集增量同步到数据库，并向**有阅读授权**的用户提供只读搜索和会话上下文读取。同步入库与授权查询在同一个插件包内交付，不额外部署独立工具、MCP 服务或定时平台。支持独立运行时本地存储，以及 Hub 中心端集中存储与个人调用桥两种部署方式。

- 插件版本：`0.4.0`
- 清单声明：`type: "tool"`，`sdk.version: "1.0.0"`，`sdk.capabilities: ["tools"]`，`sdk.secrets: ["source_token", "archive_secret"]`
- 适用宿主：兼容 QwenPaw 公开插件 SDK `1.0.0` 的版本；已在 **QwenPaw Desktop 2.3.1**（宿主自带 Python 3.11）实测安装、调用、停用、重启与配置更新
- 第三方依赖：`plugin.json` 的 `dependencies` 为空（**无需 pip 安装任何包**）。
  - `source.type="http"`（默认网关模式）的数据拉取与持久化只使用 Python 标准库；Hub 个人桥接复用宿主已有的 `httpx`，中心组合应用复用宿主 `FastAPI` / `uvicorn`。
  - `source.type="sdk"`（官方 Windows SDK 直连模式）在插件进程内用 `ctypes` 加载本地官方 `WeWorkFinanceSdk.dll`（v4），用宿主运行时自带的 `cryptography` 做 RSA PKCS#1 v1.5 私钥解密（宿主 `channel-runtime/site` 已内置；若无该库则回退 PATH 上的 `openssl pkeyutl`）。DLL 不进仓库、不进插件 zip，也不额外部署网关、容器或 MCP 服务。

## 权限与角色模型

宿主工具上下文 `RequestContext` 提供可信 `user_id / workspace_id / session_id / channel`，不含角色字段。因此本插件按管理员配置的授权映射判定权限，**只读取宿主可信上下文 `ctx.identity.user_id`**，绝不信任工具参数里的身份字段（schema 设 `additionalProperties: false`，handler 再做键白名单复核）。

| 工具 | 权限要求 | 行为 | 参数（JSON，只接受结构化参数） |
| --- | --- | --- | --- |
| `wecom_sync` | 同步管理权 `sync_grants` | 按已配置授权范围触发一次增量同步，不开放任意连接串/SQL/凭证入参 | `dataset_id`（可选；省略时同步当前账号有权的全部数据集） |
| `wecom_sync_status` | 同步管理权 `sync_grants` | 按运行标识查进度与结果；省略时查当前管理范围内最近一次运行。**绝不触发拉取** | `run_id`（可选） |
| `wecom_search` | 阅读权 `read_grants` | 授权范围内按关键词、时间段、会话组合筛选，返回摘要与续页游标 | `keyword`、`roomid`、`corpid`、`start`、`end`（毫秒时间戳）、`page_size`（1–50，默认 20）、`cursor` |
| `wecom_get_messages` | 阅读权 `read_grants` | 指定会话按时间顺序分页返回允许查看的字段及正文；支持同一会话内锚点定位前后文 | `roomid`（必填）、`anchor_msgid`、`context_before`（默认 2，0–20）、`context_after`（默认 2，0–20）、`start`、`end`、`page_size`、`cursor` |
| `wecom_send` | 独立发送权 `send_grants` | 向授权群提交机器人文本，返回入队状态和后续核验所需业务键；不代表送达 | `roomid`、`text`（必填）、`kind`、`source_key` |
| `wecom_send_status` | 独立发送权 `send_grants` | 按业务键查询实际发送状态；只有 `sent` 才能作为送达依据 | `roomid`、`kind`、`source_key`（均必填） |

权限规则：

- **同步权、阅读权与发送权完全独立、互不推导**：管理权不自动授予阅读权或发送权，阅读权不授予同步、状态查看或发送权，发送权也不授予消息读取权。
- **范围收敛**：阅读范围取 `read_grants` 与数据集 `scopes` 的交集；只有显式 `rooms: []` 才表示该数据集已配置 `scopes` 内的全部会话，绝不超出 `scopes`。`rooms` 缺失、为字符串或含空串/非字符串元素时，该授权条目无效并被跳过，不会放大为全部会话。
- **统一拒绝**：身份缺失、无权限、越界 `roomid`/`corpid`、跨会话锚点（或会话内不存在锚点）、不存在/无权运行标识、跨范围/跨用户/筛选条件已变或权限已变的游标，均返回完全相同的报文 `{"error":"access_denied"}`（`is_error=True`），不泄露目标是否存在、条数或内容。
- **只读保证**：`wecom_search` 与 `wecom_get_messages` 只读取已提交数据，不访问来源端、不写业务数据、不推进同步游标；仅返回 `visible_fields` 白名单字段（默认 `["text"]`）。排序固定为 `(msgtime, msgid, dataset_id, corpid)` 升序，游标使用 HMAC-SHA256 签名并绑定 `user_id`、当前授权范围指纹与筛选条件指纹，同时携带完整排序键，翻页重新校验。
- **敏感信息最小化**：同步结果、状态结果、错误与拒绝报文只包含计数、状态码、阶段码和恢复提示，不包含消息正文、发送者员工身份、令牌、密钥或 URL/连接串。

## 配置说明

所有配置通过宿主保存的插件配置（`PluginContext.config`）提供。示例（全部为合成值）：

```json
{
  "source_token": "在这里填入合成或获准的数据源令牌（sdk.secrets 托管，也可走环境变量）",
  "datasets": [
    {
      "id": "ds-c1",
      "corpid": "corp-synth-1",
      "scopes": ["room-synth-1", "room-synth-2"],
      "start_cursor": "",
      "page_limit": 100,
      "persist_body": true,
      "persist_fields": ["text", "from", "msgtype"],
      "visible_fields": ["text"],
      "source": {
        "base_url": "http://127.0.0.1:18080/gateway-c1",
        "token_env": "WECOM_SOURCE_TOKEN_C1",
        "timeout_seconds": 15
      }
    }
  ],
  "sync_grants": {
    "admin-synth-1": ["ds-c1"]
  },
  "read_grants": {
    "reader-synth-1": [
      {"dataset_id": "ds-c1", "corpid": "corp-synth-1", "rooms": ["room-synth-1"]}
    ],
    "reader-synth-2": [
      {"dataset_id": "ds-c1", "corpid": "corp-synth-1", "rooms": []}
    ]
  }
}
```

字段约束：

- `datasets`：非空数组才允许同步；未配置 `datasets` 时 `wecom_sync` 返回 `config_missing` 错误且不写库。每个数据集 `id` 唯一。
- `corpid` 与 `scopes`：必填且 `scopes` 非空（**禁止默认全企业拉取**）。`wecom_sync` 拉取后还会再次按 `roomid ∈ scopes`（以及消息自带 `corpid` 时须等于数据集 `corpid`）过滤后才写库。
- `persist_body` 与 `persist_fields`：必须显式设置 `persist_body: true` 且 `persist_fields` 包含 `"text"`。否则判定为未落实正文持久化授权，该数据集同步返回 `status: "blocked"`、`error_code: "body_persistence_unconfirmed"`，**不请求来源、不写库**。
- `visible_fields`：可选，默认 `["text"]`；决定 `wecom_get_messages` 返回 `fields` 中允许包含的落库字段键。
- 凭证读取顺序：
  - HTTP 网关模式：优先 `context.config.secret("source_token")`（由 `sdk.secrets` 声明托管），其次数据集 `source.token_env` 指向的环境变量。
  - SDK 直连模式：优先 `context.config.secret("archive_secret")`（由 `sdk.secrets` 声明托管），其次数据集 `source.secret_env` 指向的环境变量（默认 `WECOM_ARCHIVE_SECRET`）。
  - 不要把真实令牌、Secret 或私钥内容写进代码库、插件普通配置项或验收证据。
- 进度隔离：`scope_key` 由 `(id, corpid, 排序后的 scopes)` 哈希生成，与数据库进度行绑定。变更 `scopes` 或 `corpid` 会产生新的进度键，从 `start_cursor` 重新开始，不会误用旧范围游标。

### 可选：近实时调度（`schedule`，#210）

```json
{
  "schedule": {"enabled": true, "interval_seconds": 15, "max_backoff_seconds": 300}
}
```

- 缺省或 `enabled: false` 时与按需触发完全一致，无后台拉取。
- 开启后按 `interval_seconds`（默认 15，合法 5–300）轮询全部合法数据集，复用 `wecom_sync` 全链路（游标、去重、范围过滤、脱敏不变）；**每个 tick 重读配置**，修改 `enabled` / `interval_seconds` 下一轮生效。Hub 模式仅由中心端统一调度，个人实例不各自轮询。
- 与手动 `wecom_sync` 共用同一 SyncManager：撞车返回 `busy`，调度跳过本轮、不排队不补跑。
- 瞬时失败（限流/拉取/写库）按 `interval × 2^n` 指数退避，封顶 `max_backoff_seconds`（默认 300），成功即清零；硬失败（授权失效、游标失效、配置非法）暂停该数据集调度，**配置变更或手动同步成功后自动恢复**，不影响其他数据集。
- `wecom_sync_status` 响应新增 `scheduler` 段（`enabled` / `interval_seconds` / 每数据集 `last_run_id`、`last_status`、`consecutive_failures`、`paused`、`next_run_at`）；`run` 记录新增 `trigger` 字段（`schedule` / `manual`），既有库打开时自动迁移。

### 可选：群机器人 webhook 出站（`outbound`，#211）

```json
{
  "send_grants": {"user-sender": ["room-synth-1"]},
  "outbound": {
    "enabled": true,
    "auto_ack": false,
    "targets": [{"roomid": "room-synth-1", "secret_ref": "WECOM_WH_ROOM1"}]
  }
}
```

- **webhook URL 含 key 属敏感凭证**：独立模式按 `secret_ref` 从 secrets / 环境变量读取；Hub 模式由管理员通过中心 `outbound_secrets` 配置，密钥仅保存在受信 Hub 加密凭证库，个人实例不可见。URL 本体不回显、不进日志。
- `targets` 的 `roomid` 必须是已配置 `datasets.scopes` 的子集；此外调用者必须在 `send_grants` 中拥有该群的独立发送权。**同步权和阅读权均不授予发送权**，跨群及撤权后调用统一拒绝。
- `wecom_send(roomid, text, kind?, source_key?)`：业务出站唯一入口（报价 / 开单回执复用）。`kind` 限 `message` / `quote` / `order_receipt`；文本超过 1800 字节拒绝（`text_too_long`），不静默截断；中心 outbox 按 `(source_key, kind)` 唯一去重，缺省 `source_key` 按内容哈希。返回 `queued` 或 `duplicate` 及 `delivery_status`；**两者都不代表实际送达**。
- `wecom_send_status(roomid, kind, source_key)`：经同样的独立发送授权，按业务键核验 `pending` / `sending` / `sent` / `failed` / `unknown`，不返回消息正文。只有核实 `sent` 后，报价或回执流程才可标记送达；失败与结果不明均转人工。
- `auto_ack: true` 时，调度入库新消息后按群合并回复一条「收到」（按 `run_id + roomid` 去重）；机器人自身的「收到」若被存档不再触发应答，防自循环；只应答启用后新入库的消息，不回放历史。
- 失败语义：报价、开单回执及其他业务消息明确失败时直接标 `failed` 转人工，**不套用通用自动重试**；仅自动应答允许指数退避重试。结果不明标 `unknown`，不自动重发；发送中的记录在进程重启后恢复为 `unknown`，避免停机恢复重放。`wecom_sync_status` 的 `outbound` 段只展示启用状态、目标群数量与各状态计数。
- 停用插件即停止调度与出站，无后台任务残留。

### SDK 直连模式配置示例（`source.type="sdk"`）

```json
{
  "archive_secret": "在宿主插件密钥设置中填写会话内容存档 Secret（或直接走环境变量，不要写普通配置）",
  "datasets": [
    {
      "id": "ds-wecom-real",
      "corpid": "填企业ID（后台 我的企业 -> 企业信息）",
      "scopes": ["wr填测试群roomid"],
      "start_cursor": "0",
      "page_limit": 100,
      "persist_body": true,
      "persist_fields": ["text"],
      "visible_fields": ["text"],
      "source": {
        "type": "sdk",
        "library_path": "C:\\path\\to\\WeWorkFinanceSdk.dll",
        "private_key_path": "D:\\path\\to\\wecom_archive_private_key.pem",
        "private_keys": {"1": "D:\\path\\to\\wecom_archive_private_key_v1.pem"},
        "secret_env": "WECOM_ARCHIVE_SECRET",
        "cert_path": "",
        "timeout_seconds": 15
      }
    }
  ],
  "sync_grants": {"wecom-admin": ["ds-wecom-real"]},
  "read_grants": {
    "wecom-reader": [{"dataset_id": "ds-wecom-real", "corpid": "与数据集一致", "rooms": ["wr填测试群roomid"]}]
  }
}
```

`sdk` 模式专用字段：

- `source.library_path`（必填）：本地官方 **Windows SDK v4** 的 `WeWorkFinanceSdk.dll` 绝对路径。本插件只绑定 v4 的 `Init(sdk, corpid, secret, cert_path)` 四参数签名，**不要混用 v2/v3 的 DLL**（官方说明见 [获取会话内容](https://developer.work.weixin.qq.com/document/path/91774)，Windows v4 压缩包官方地址 `https://wwcdn.weixin.qq.com/node/wwcomm/sdk_win_v4.c01a82f8.zip`，解压后取 `C_sdk/FinanceSdkDemo/WeWorkFinanceSdk.dll`）。运行 Python 必须为 **64 位**（与 DLL 架构一致）。
- `source.cert_path`（可选，默认 `""`）：HTTPS CA 证书路径，空字符串表示使用 Windows 系统证书库（官方要求传空字符串而非 NULL，并非关闭证书校验）。
- `source.private_keys`（推荐）：对象映射 `{ "<publickey_ver版本号>": "对应版本私钥PEM绝对路径" }`。按消息外层 `publickey_ver` 精确选私钥；后台换过公钥后旧版本私钥文件也必须保留在磁盘上，不能覆盖删除。
- `source.private_key_path`（可选）：单版本快捷方式。当 `private_keys` 未命中该版本号且配置了 `private_key_path` 时使用它解密（例如首次上传公钥只有一个版本）。`private_keys` 与 `private_key_path` 至少配置一项。
- `source.secret_env`（可选，默认 `"WECOM_ARCHIVE_SECRET"`）：环境变量名，用于在未配置 `sdk.secrets` 的 `archive_secret` 时读取 Secret。
- `source.proxy`（可选，默认 `""`）：HTTP/SOCKS5 代理 URL（如 `http://127.0.0.1:8080`），留空直连。

直连模式与后台设置的对应关系：

- 企业微信后台「会话内容存档 → 开启范围」决定**接口能拉到哪些员工的会话**（成员维度）；插件 `dataset.scopes` 决定**哪些群允许落库**（群 `roomid` 维度）。两者同时生效，缺一不可。
- 官方会话存档返回的**单聊消息 `roomid` 为空字符串 `""`**；插件 `scopes` 不支持空串，因此单聊消息会被过滤不落库，但其占用的 `seq` 游标仍会正常推进（不会卡住重复拉取）。测试请使用**专用群聊**。

## 数据源协议

### HTTP 网关模式（`source.type="http"`，默认）

官方企微会话内容存档接口（`GetChatData`）依赖企业专用加密 SDK 与密钥对解密，且有会话窗口限制（常见为最近 5 天）。当选择网关适配层时，本插件通过 `source.base_url` 对接已完成官方鉴权与解密的来源网关，协议采用与 `GetChatData` 分页语义对齐的 JSON 契约：

- 请求：`GET {base_url}/messages?cursor=<游标>&limit=<page_limit>&scope=<会话1>&scope=<会话2>`
  - 当令牌非空时携带请求头 `Authorization: Bearer <token>`。
  - 首次同步游标为 `start_cursor`（默认空串），后续从上次已提交批次游标继续。
- 成功响应（HTTP 200，`errcode` 为 0）：

```json
{
  "errcode": 0,
  "chatdata": [
    {
      "msgid": "m-synth-1",
      "roomid": "room-synth-1",
      "corpid": "corp-synth-1",
      "msgtime": 1700000000000,
      "msgtype": "text",
      "seq": 101,
      "version": "v1",
      "from": "sender-synth-1",
      "text": {"content": "合成消息正文"}
    }
  ],
  "next_cursor": "next-cursor-token",
  "has_more": true
}
```

  - `text` 支持 `{"content": "..."}` 或纯字符串，落库统一规整为字符串保存于 `payload.text`。
  - `next_cursor` 缺省时按响应记录的最大 `seq` 推导；`has_more` 缺省时按返回条数是否达到 `limit` 推导。
  - `version` 用于可变记录版本语义：同 `(dataset_id, corpid, msgid)` 且 `version`（或内容哈希）变化时更新原行并计 `updated`；完全相同则计 `duplicate` 不新增记录。

- 错误映射与行为：
  - HTTP 401/403 或 `errcode ∈ {40001, 40014, 41001, 42001}`：来源撤权/凭证失效，立即停止拉取，返回 `error_code: "source_auth_failed"`（本批前已提交批次保留，已提交数为 0 时状态 `failed`，否则 `partial`）。恢复授权后重试可从已提交游标继续。
  - HTTP 409 或 `errcode ∈ {40901, 85001}`：旧同步位置不可用，返回 `status: "failed"`、`failed_stage: "source_cursor"`、`error_code: "cursor_unavailable"`，**绝不静默跳到最新位置**。
  - 其他网络、超时、非 200/非零 errcode、报文非 JSON 或缺 `chatdata`：返回 `source_fetch_failed`（`failed_stage: "source_fetch"`），已提交批次与游标保留，重试 `wecom_sync` 从断点续拉。

### 官方 SDK 直连模式（`source.type="sdk"`，会话存档原生接口）

插件在进程内通过 `ctypes` 直接调用官方 Windows C SDK v4（函数签名严格对应官方 `WeWorkFinanceSdk_C.h`）：

1. `NewSdk()` → `Init(sdk, corpid, secret, cert_path)`（每次同步任务创建独立实例，任务结束 `DestroySdk` 释放，不在任务间共享句柄）。
2. 按数字游标 `seq`（`start_cursor` 首次默认 `"0"`；`""` 也按 `0` 处理；非非负整数或超出 uint64 的游标报 `cursor_unavailable`，绝不跳最新）调用 `GetChatData(sdk, seq, limit, proxy, NULL, timeout, &slice)`，`limit` 限制在 1–1000。返回页按最大 `seq` 生成 `next_cursor`，满页且 `max_seq` 前进时继续拉下一页。
3. 每条密文按官方流程解密：先对 `encrypt_random_key` 做 base64 解码并用对应版本 RSA 2048 私钥按 **PKCS#1 v1.5** 解密出 random key（OpenSSL `cryptography` 的隐式拒绝特性下，拿错私钥可能返回伪随机字节并在下一步失败），再调官方 `DecryptData(random_key, encrypt_chat_msg, &msg_slice)` 得到明文 JSON。任一条密文解密失败、缺对应版本私钥或格式非法，**整页失败且不提交、游标不越过该消息**。
4. 每条记录带上外层 `seq` 写库；进度游标 `cursors.position` 存字符串形式的数字 `seq`。同步运行结束时通过 `finally` 调用 `close()`（内部 `DestroySdk`），保证句柄释放。

直连模式脱敏错误码（`error_code` 与 `failed_stage`，报文绝不包含 corpid、Secret、IP 数值、密钥或正文）：

| 场景 | 官方信号 | `failed_stage` | `error_code` | 处理建议 |
| --- | --- | --- | --- | --- |
| Secret / corpid 鉴权失败、许可未授权 | `errcode` ∈ `{40001,40013,40014,41001,41004,42001,48001,48002,48004,48006}` | `source_auth` | `source_auth_failed` | 核对 corpid 与 `archive_secret` 后重试 |
| 调用 IP 不在白名单 | `rc=10009` 或 `errcode=301042` | `source_auth` | `source_ip_not_allowed` | 在后台「可信 IP 地址」更新当前公网出口 IP，等约 1 分钟生效后重试 |
| 会话存档未开启或试用/许可过期 | `errcode` ∈ `{301052,301053,710652}` | `source_auth` | `source_service_inactive` | 在后台确认已点「立即开启」且许可未过期 |
| 同步位置数据过期（超出 5 天可拉窗口） | `rc=10010` | `source_cursor` | `cursor_unavailable` | 不会自动跳到最新；需管理员确认起点并清理对应进度 |
| 私钥未找到 / 私钥文件损坏 | 本地校验失败 | `source_fetch` | `private_key_not_found` / `private_key_invalid` / `private_key_missing` | 核对 `private_key_path` / `private_keys` 路径与版本映射 |
| 密文解密失败（含错私钥触发 OpenSSL 隐式拒绝后 `DecryptData` 拒绝） | `DecryptData` 非零 / `RsaDecryptError` | `source_fetch` | `source_decrypt_failed` / `private_key_mismatch` | 核对后台上传的公钥与本地私钥是否同一版本配对 |
| 底层凭证/网络失败（SDK 内部 gettoken 失败仅给通用 rc） | `rc=10001` 且输出切片为空，或 JSON `errcode=45009/45033/301058` | `source_fetch` | `source_fetch_failed` / `source_rate_limited` | 若为限流稍后重试；若持续失败且 `WeWorkFinanceSdk:access:` 日志报 4xxxx，优先核对 Secret/corpid |

> 注意：官方 `WeWorkFinanceSdk.dll` 自身会向进程 stdout/stderr 打印形如 `WeWorkFinanceSdk:access:{...}` 的原生诊断行（含返回的 errcode/errmsg 片段与出口 IP）。本插件不会把这些内容写入数据库、工具返回值或证据 JSON，但**本地控制台/宿主原生日志文件不要直接贴到 GitHub 工单或 PR**（截图/日志请留在本地脱敏核对）。

## Hub 多用户部署（0.4.0）

Hub 每名用户有独立个人运行实例，不能把各实例工作目录内的 SQLite 当作共享库。本版的组合 Hub 模式参考 OIT：受信中心端独占企微凭证、私钥路径、数据集配置、同步进度、消息库和授权；个人插件只通过 `WECOM_BRIDGE_TOKEN` / `WECOM_BRIDGE_SOCKET` 调用 `/wecom/tool`。中心端使用 `personal_bridge.personal_caller` 从实际运行时记录解析 Hub 用户，逐次核对运行时、个人租户、用户启用状态和插件加载状态，**不接受个人实例自报用户 ID**。

中心组件依赖 OIT 已联验的 Hub 接口（`hansonyu183/QwenPaw@0ba5923f6`，含 `qwenpaw.hub.plugin_admin.PluginAdmin`、资源打包接口及 `personal_bridge`）。QwenPaw Desktop 2.3.1 可用于独立运行时和中心业务回归，但不包含上述完整 Hub 管理接口，不能据此声称真实 Hub 联验通过。升级宿主前须重新执行联验，不修改 QwenPaw 核心。

1. 在 `plugins/wecom` 执行 `python build.py`，将 `dist/wecom.zip` 解压到仅 Hub 管理员可写的目录。备份 Hub 数据与凭证库。上传同一 zip 到平台插件管理时只安装其中的 `wecom/` 个人插件；不要把 `wecom_hub/`、`personal_bridge/` 或中心数据复制到个人目录。
2. 停 Hub 后设置短套接字路径并以**单进程**启动组合应用。由受信代理通过 Unix 套接字提供 HTTPS，保留 Hub 登录鉴权，禁止外部访问 `/wecom/tool`，禁用代理和调试日志对认证头及正文的采集。

   ```sh
   umask 077
   export QWENPAW_HUB_DIR=/private/var/wecom-lab/hub
   export WECOM_BRIDGE_SOCKET=/private/var/wecom-lab/hub.sock
   python -m uvicorn wecom_hub:create_app --factory --uds "$WECOM_BRIDGE_SOCKET" --workers 1
   ```

3. 管理员在「插件管理 → plugin/wecom → 配置」填写 `datasets`、`sync_grants`、`read_grants`，按需配置 `schedule`、`outbound`、独立 `send_grants` 与所需凭证。配置与凭证写入 Hub 加密凭证库，秘密不回显；中心库位于 Hub 数据目录 `plugin-data/wecom/wecom.db`。调度、发送队列、消息库和 webhook 密钥均由中心端统一持有。SDK 模式的 DLL 与私钥路径均指向 **Hub 主机**，不是个人实例。
4. 在 Agent 模板中按职责启用六个 wecom 工具并分配给成员；`wecom_send` / `wecom_send_status` 还需中心 `send_grants` 独立授权。个人运行时由桥接组件注入临时令牌和套接字地址，不注入 `source_token`、`archive_secret`、webhook、私钥内容或整库。Hub 重启后须重启个人运行时刷新临时桥接令牌。
5. 撤销阅读授权时，从 `read_grants` 删除对应用户或收窄范围并保存。后续新查询、旧分页游标和旧消息锚点均重新按当前中心授权判定并统一拒绝。查询只读中心库，不触发同步或推进进度。
6. 停用组合 Hub 前按需撤销授权并停止个人实例，恢复原 Hub 启动方式。中心消息库与加密配置保留供独立核对；卸载个人插件不会删除中心库。

### Hub 自动化与真实多实例联验

- `tests/unit_hub.py` 使用真实 Hub 凭证库和中心 SQLite，覆盖 A 仅同步、B 仅阅读、未授权 C、跨调用共享、字段/会话限制、撤权后旧游标/锚点/新查询拒绝，以及查询前后全库快照和来源请求数不变。
- `tests/unit_bridge.py` 覆盖个人桥接报文：只发送临时桥接令牌、运行时与工具参数，不发送个人上下文中自报的用户身份或企业凭证；异常响应固定返回 `hub_unavailable`。
- `tests/unit_hub_admin.py` 通过真实 Hub 管理通道验证管理员配置、秘密不回显、未登录拒绝和非法配置拒绝。
- `tests/live_hub.py` 是 **Testing 8** 真实 Hub 多实例联验：使用三个独立个人运行时，A 同步并查状态但不能读，B 不再同步即可搜索同批消息和读取上下文，C 无权读取；撤 B 后旧游标、锚点和新查询均拒绝，并独立核对中心库及进度。全部使用合成消息。

  ```bash
  QWENPAW_SOURCE=/absolute/path/to/QwenPaw-0ba5923f6 \
  PYTHONUTF8=1 "<QwenPaw Python>" -B plugins/wecom/tests/live_hub.py
  ```

  Windows Local 实例需要管理员权限完成 AppContainer ACL 与环回访问配置；不可用时脚本写出 `overall: BLOCKED` 并以退出码 3 停止。中心单元测试、单个 PluginTestHost 或单实例身份切换均不能替代 Testing 8。通过证据写入 `dist/hub-live-evidence.json`，不包含真实用户 ID、运行时 ID、凭证或正文。

## 持久化与数据库初始化

- 独立运行时存储位置：`PluginContext.storage.path("wecom.db")`（即宿主工作目录下 `plugin-data/wecom/wecom.db`）。使用插件级共享路径而非按工作区哈希隔离的 `ToolContext.storage`，确保同一实例的不同工作区共享进度与记录库。Hub 模式不使用该个人路径，统一读写上述中心库。
- 初始化：首次激活时自动建库建表，无需手工执行 SQL；启用 SQLite WAL 与 5 秒 `busy_timeout`。
- 逻辑表：
  - `records`：唯一主键 `(dataset_id, corpid, msgid)` 保证跨企业、跨数据集同名消息键互不覆盖；`payload` 仅存 `persist_fields` 允许字段；`source_version` 用于版本去重与更新。
  - `cursors`：按 `(dataset_id, scope_key)` 保存已提交进度位置。
  - `runs`：每次同步运行的状态、提交计数（`inserted / updated / duplicate`）、`failed_stage`、`error_code`、`hint` 与时间戳（不含正文）。
  - `meta`：本地自动生成的分页游标签名密钥（不来自外部、不导出）。
- 事务与恢复：每批 `records` upsert、进度游标更新和运行计数在同一个 `BEGIN IMMEDIATE` 事务中提交；任一行写库失败整批回滚，**游标不越过失败批次**。重启后插件清理上次遗留的 `running` 运行标记为 `interrupted`（不改动已提交记录和游标），下一次 `wecom_sync` 从已提交游标继续。
- 并发互斥：同一 `(dataset, scope_key)` 已有任务持锁运行时，新触发返回 `status: "busy"`，不创建并行拉取任务。

## 安装、检查、触发、启停与卸载

### 1. 构建发布包

在 `plugins/wecom/` 下执行（纯标准库 Python，跨平台；`build.sh` 亦可直接运行）：

```bash
./build.sh
# 或
python build.py
```

生成 `dist/wecom.zip`（包含个人插件 `wecom/`、受信中心组件 `wecom_hub/` 和调用桥 `personal_bridge/`；不含 `tests/`、缓存和本机配置）。普通宿主安装只加载 `wecom/`，组合 Hub 部署按上节由管理员解压中心组件。`dist/` 已被仓库 `.gitignore` 忽略。

### 2. 安装与校验

方式一：QwenPaw CLI（已核对宿主 CLI 命令）：

```bash
qwenpaw plugin validate ./plugins/wecom   # 源码目录校验
qwenpaw plugin install ./plugins/wecom/dist/wecom.zip
qwenpaw plugin info wecom
qwenpaw plugin list
```

方式二：桌面端/HTTP 插件管理入口上传 `wecom.zip` 安装（宿主内部使用同一套 `safe_extract_zip` + `find_plugin_root` 解包定位 `plugin.json`）。

方式三：隔离测试宿主（本仓库端到端测试使用的公开入口）：

```python
from qwenpaw.plugins.testing import PluginTestHost
# 先用 zipfile 或 qwenpaw.plugins.archive.safe_extract_zip 解包到临时目录，找到含 plugin.json 的目录
await host.install(plugin_dir, config=config_dict)   # 复制到宿主 plugins/ 并激活
```

安装后保存/更新插件配置（`config` 字段对应上文 JSON 示例）。在真实宿主中管理员通过插件设置入口保存配置时，宿主会调用 `persist_plugin_settings` 写入 `config.plugins.wecom`；使用 `PluginTestHost.install(path, config=...)` 时 `config` 只作为本次运行时初值（不落 `config.json`），如需在 `set_enabled(False)` → `set_enabled(True)` 后恢复同一配置，应先调用一次 `await host.update_config("wecom", config_dict)` 持久化设置（端到端测试即按此真实保存路径执行）。**安装与启用本身不会拉取任何历史数据**，只有显式调用 `wecom_sync` 才开始同步（US4）。

### 3. 触发同步与核对状态

通过宿主 Agent 工具调用入口（例如测试宿主的 `host.call_tool` 或已授权会话中的工具调用）：

- `wecom_sync` `{}`：同步当前调用者有权的全部数据集；`{"dataset_id": "ds-c1"}`：只同步指定数据集。
- 返回示例（脱敏）：`{"dataset_id":"ds-c1","run_id":"<32位hex>","status":"succeeded","inserted":3,"updated":0,"duplicate":1,"failed_stage":null,"error_code":null,"hint":null}`。
- `status` 取值说明：
  - `succeeded`：有新增或更新，全部页正常完成；
  - `no_change`：正常完成但无新增/更新（`inserted=0, updated=0`，包括重复内容重放）；
  - `partial`：部分批次已提交后中断（来源撤权或写库失败），`failed_stage` 与 `error_code` 指明原因；
  - `failed`：未提交新批次即失败；
  - `blocked`：数据集配置/授权门禁未通过（如未确认正文落库），未拉取未写库；
  - `busy`：同一范围已有同步任务运行中；
  - `interrupted` / `stopped`：插件停用导致中止；
  - `config_missing`（`is_error=True`）：未配置 `datasets`。
- `wecom_sync_status`：`{"run_id": "..."}` 查指定运行；`{}` 查当前账号管理范围内最近一次运行；不会触发同步。无权限或不存在的 `run_id` 统一返回拒绝。

### 4. 停用、重新启用与卸载

- 通过宿主插件管理界面/管理接口停用 `wecom`，或在隔离宿主执行 `await host.set_enabled("wecom", False)`。
- 停用时先调用 `SyncManager.stop()` 停止接收新同步任务（在途任务在当前拉页边界以 `interrupted` 收尾），随后安全关闭 SQLite 连接。停用后六个工具从宿主工具注册表移除，调用均不可用；数据库文件保留，可用独立只读连接核对。
- 重新启用（`set_enabled("wecom", True)`）后自动重开数据库连接，从持久化游标继续同步。
- 卸载（如需保留数据做核对，先备份 `plugin-data/wecom/wecom.db`）：`qwenpaw plugin uninstall wecom`。

## 自动化验证（第一级：真实宿主 + 模拟企微来源 + 隔离真实库）

测试文件：`tests/mock_source.py`（可控 HTTP 模拟来源）、`tests/e2e.py`（端到端验收，纯标准库）。

### 运行命令

需要能导入 `qwenpaw` 的 **Python 3.11**（与宿主运行时一致）。若使用 QwenPaw Desktop 自带 Python：

- Windows（PowerShell / Git Bash）：
  - 默认路径已内置自动定位（自动 `site.addsitedir` 处理宿主 `.pth`），直接运行：
    `"/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe" -B plugins/wecom/tests/e2e.py`（在仓库根目录执行，或将路径换为绝对路径）
- macOS / Linux 或自定义虚拟环境：先激活安装了 `qwenpaw` 的 Python 3.11 环境，再执行 `python plugins/wecom/tests/e2e.py`。非默认宿主包路径可设环境变量 `QWENPAW_SITE=/path/to/site-packages`。

测试过程自动完成：构建 `dist/wecom.zip` → 用宿主 `safe_extract_zip` + `find_plugin_root` 解包 → 在系统临时目录创建隔离 `PluginTestHost` 安装 → 通过 `host.call_tool` 调用相关工具 → 用独立 `sqlite3.connect(...?mode=ro)` 且 `PRAGMA query_only=ON` 连接回读数据库。退出时回收宿主并删除临时目录（不依赖 `lab.py`，因为 `lab.py` 在 macOS 绑定特定外置 ESSD 卷、在非 macOS 依赖 `/tmp` 且使用 Unix 进程组信号，本插件测试已在系统临时盘自清理）。

测试只断言可观察结果：工具返回内容、模拟源收到的外部 HTTP 请求、宿主启停/配置更新结果，以及独立只读连接查到的全库快照（通过 `sqlite_master` 枚举表，按数据内容断言，不绑定插件内部函数、内部调用次数或具体表名）。

### 用例分组、输入、操作与预期结果

| 用例组 | 主要输入与操作 | 预期结果（实测结论见 `dist/e2e-evidence.json`） |
| --- | --- | --- |
| Testing 1 增量去重与范围 | 页 1 `[A, B, 范围外X]`，页 2 `[B, C]`；再重放 `[B, C]`、追加同键新版本 B、跨企业同名 `msgid`、未确认正文落库数据集；随后查状态 | DB 首次仅 A、B、C（`inserted=3, duplicate=1`），X 为 0；重放 `inserted=0`；版本更新计 `updated` 不增行；跨企业同 `msgid` 两行共存；正文落库未确认的数据集 `blocked` 且 0 请求；安装后 0 请求；同步/状态输出无正文、身份、令牌、URL |
| Testing 2 故障与重启续拉 | 空库页 1 `[A, B]`，页 2 首行 C 后跟一条 `msgid=None` 触发写库失败；关闭宿主用同一 root 重启恢复页 2 再同步；再补 D | 页 2 整批回滚（DB 只有 A、B，C 也不落库），状态 `partial` / `persist_failed`，游标停在首批；重启后只新增 C（`inserted=1`）且来源收到的起始游标等于首批游标；再同步新增 D |
| Testing 3 权限与生命周期 | `config={}` 后无 datasets 同步；挂起首请求并发触发第二次；来源中途按页 401 与持续 401；游标 409；停用后再调四个工具；重新启用 | 缺配置返回 `datasets_not_configured` 且不写库；并发第二次 `busy`；中途撤权 `partial`/`source_auth_failed` 保留已提交 m-2、持续撤权只发 1 次请求即停；409 返回 `cursor_unavailable` 不跳最新；停用后四工具均不可用、0 新请求、独立回读数据完好；重启/重启用后续拉新增 1 |
| Testing 5 搜索与上下文 | 两个企业四个会话含同关键词 `SYNTH-ALPHA` 与同时间戳消息；组合筛选、空关键词结果、page_size=3 翻页、命中消息锚点前后文与分页；关闭模拟源后再查并比对全库快照 | 组合筛选命中精确、空结果 `items=[]`；8 条分页结果与不分页结果完全一致且无重漏、按 `(msgtime, msgid, dataset_id, corpid)` 有序；上下文窗口与同会话 DB 顺序切片一致、正文与库一致、仅返回 `visible_fields`；断源后查询正常；查询前后全库（含游标与记录）逐行快照不变 |
| Testing 6 角色隔离与游标安全 | 仅管理权、仅阅读权、单房间阅读权账号；空 `user_id`；越界 room/corp/跨会话锚点/不存在房间；参数伪造 `user_id`/`source_token`/`base_url`；复用他人游标、改筛选条件用旧游标；`update_config` 撤权与缩范围后用旧游标；停用插件 | 管理权不能读、阅读权不能同步/查状态且不产生任何写库；四类拒绝报文逐字节相同；伪造参数 4/4 被拒且不触发来源请求；跨用户游标、改条件游标、撤权/缩范围旧游标均拒绝；停用后四个入口全不可用 |
| Testing 7 评审安全与分页回归 | 落库 `from,text` 但仅可见 `from`；授权正文控制组；`rooms` 分别为字符串、缺失、含非法元素、显式空数组和合法单会话数组；跨企业同时间同 `msgid`，`page_size=1` 逐页搜索和读取 | 隐藏正文不能命中，其他字段命中时摘要也不含正文；授权正文后可搜索；无效授权在搜索和会话读取中均拒绝，合法授权正常；跨企业分页逐页拼接与一次性结果一致，无重漏 |

测试通过后，`plugins/wecom/dist/e2e-evidence.json` 会写出脱敏计数与布尔核对结论（仅合成计数/状态码，无正文与真实身份），可直接摘入 PR 与工单证据。

## SDK 直连离线/受控测试与 Testing 4 真实企微验证

### 1. 离线单元测试 + 官方真实 DLL 冒烟（无需真实凭证）

`tests/unit_sdk_source.py` 使用 `cryptography` 临时生成的合成 RSA 密钥对和内存假密文源测试 `SdkWeComSource` 规则，并用本地官方 v4 `WeWorkFinanceSdk.dll` 做真实加载/绑定测试，以及在真实 `PluginTestHost` 安装发布 zip 后通过 `source.type="sdk"` 调真实 DLL 发起拉取（合成无效 corpid/Secret，预期受控失败、0 记录落库、游标不动、状态可查）：

```bash
PY="/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe"
PYTHONUTF8=1 "$PY" -B plugins/wecom/tests/unit_sdk_source.py
```

默认从 `sdk-local/v4/C_sdk/FinanceSdkDemo/WeWorkFinanceSdk.dll`（主工作区或当前检出根目录下）查找 DLL，也可用环境变量 `WECOM_SDK_LIBRARY` 指定路径。测试通过会向标准输出打印 `result: PASS` 及各项布尔结论（不写文件、不含任何真实凭证）。

调度与出站（#210 / #211）的离线单元回归 `tests/unit_schedule_outbound.py` 使用合成数据，不访问真实企微与网络，任意 Python 3.11+ 可运行：

```bash
PYTHONUTF8=1 python -B plugins/wecom/tests/unit_schedule_outbound.py
```

覆盖配置缺省与非法值回退、出站目标白名单子集、runs.trigger 既有库迁移、outbox 去重、调度退避/暂停/手动恢复/配置变更恢复/停用即停、应答合并、业务失败不重试、超时及停机恢复标 `unknown` 不重发。另有 `tests/unit_send_service.py` 覆盖独立发送授权、跨群/撤权拒绝、按业务键核验真实送达及两个服务实例共享中心库去重。两个脚本通过时分别打印 `result: PASS` 或 `failed=0`。

### 2. Testing 4 真实企微端到端验证脚本（`tests/live_wecom.py`）

凭证与后台开通完成后，使用宿主 Python 3.11 运行：

```bash
PY="/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe"
PYTHONUTF8=1 "$PY" -B plugins/wecom/tests/live_wecom.py \
  --marker SYNTH-REAL- --incremental-marker SYNTH-REAL-002
```

脚本行为与验收口径：

1. 从本地 `.env`（可用 `--env` 指定）读取 `WECOM_CORPID`、`WECOM_ARCHIVE_SECRET`、`WECOM_PRIVATE_KEY`（已预填私钥路径）。若 corpid/Secret 为空或私钥文件不存在，写出 `overall: "BLOCKED"` 与具体阻塞码并以非零退出，**绝不打印任何凭证值**。
2. 未传 `--roomid` 时先在**内存中**按 `--marker`（默认 `SYNTH-REAL-`）定位包含合成标记的非空 `roomid` 测试群（不写盘、不打印消息正文）；也可直接用 `--roomid` 指定测试群。
3. 走与第一级完全相同的公开入口：构建发布 zip → 宿主 `safe_extract_zip` 解包 → `PluginTestHost.install`（隔离临时目录）→ `host.call_tool` 调四个工具 → 独立 `sqlite3` `mode=ro` + `PRAGMA query_only=ON` 回读数据库。临时落库最小化为 `persist_fields: ["text"]`、`visible_fields: ["text"]`（不落员工 `from` 列表）。
4. 核对顺序：
   - 安装后未自动拉取；
   - 首次 `wecom_sync` 由仅同步权账号 `live-sync-admin-synth` 触发并 `inserted >= 1`，独立只读回读行数与库中标记消息一致；`wecom_sync_status` 按 `run_id` 一致；
   - 重跑 `wecom_sync` `inserted=0, updated=0`，记录与已提交游标 `position` 不变；
   - 角色隔离：仅同步权不能读、仅阅读权不能同步/查状态、无授权旁观者四个入口统一返回 `{"error":"access_denied"}`，被拒调用前后业务库不变；
   - 授权阅读账号 `wecom_search` 命中合成标记消息、空关键词组合结果为空，`wecom_get_messages` 以命中 `msgid` 为锚点取前后文（前 2 后 2），与独立 SQL 切片逐条比对 `(msgid, text, msgtime)` 完全一致且 `fields` 不超过 `visible_fields`；
   - 增量核对：提示管理员/测试号在测试群发送包含 `--incremental-marker`（默认 `SYNTH-REAL-002`）的新消息，脚本在 `--wait-seconds`（默认 300）内轮询 `wecom_sync` 直到独立只读库中出现**不在基线 `msgid` 集合中**且含该标记的新行，并确认游标前进、新消息可被授权账号搜索到、再重跑一次 `inserted=0`。
5. 全部通过时向 `plugins/wecom/dist/live-wecom-evidence.json` 写出 `overall: "PASS"`（退出码 0）及脱敏计数/布尔核对表（不含 corpid、Secret、roomid 原文、员工身份或消息正文；roomid 只记 SHA256 前 12 位指纹）。若增量等待超时则写 `overall: "INCOMPLETE"`、`error_code: "incremental_marker_timeout"`（退出码 2）。

## 临时选型与第二级真实企微验证（当前状态）

按 #188 Further Notes 与 Testing Decisions 4，**第一级（真实宿主 + 模拟来源 + 隔离测试库）通过不能替代真实企微接入通过**。当前状态明确如下：

1. **临时数据库选型（非生产定案）**：本版使用 Python 自带 SQLite（WAL）作为链路验证与本地持久化基线选型，满足插件隔离测试与零外部服务依赖；最终生产数据库选型（例如 PostgreSQL/MySQL 或宿主统一数据层）尚未确认，需项目负责人与管理员确认后再定，不能把 SQLite 当作生产强制要求。
2. **真实企微端到端验证（Testing 4）：接入代码与验证脚本已就绪，待后台许可审核通过后执行**。当前真实企业联调进度：
   - 企业微信管理后台已走「企业数据存档 → 会话内容」入口提交**服务版**开通确认函（页面显示免费试用中，确认函审核期最长 3 个工作日，通过后需点击「立即开启」）。
   - 本地已生成 RSA 2048 PKCS#1 密钥对（私钥隔离保存在本地 Git 忽略目录，绝不外传）；后台需上传对应公钥、配置可信 IP 白名单与开启范围（仅测试成员）。
   - 本地 `.env` 交接 `WECOM_CORPID` / `WECOM_ARCHIVE_SECRET` / `WECOM_PRIVATE_KEY`（`.env` 已被 `.gitignore` 忽略）。
   - **插件内已完成 `source.type="sdk"` 原生 SDK 拉取解密实现**（不依赖外部独立网关/容器，符合首版单插件交付边界）；离线测试、官方真实 DLL 加载测试及真实宿主受控失败冒烟均已通过。
   - **尚未完成的真实验证项**：后台确认函审核通过并开启后，还需真实完成「拉取合成测试群消息 → 独立核对首次入库、重跑、增量 → 授权账号搜索与上下文比对」，以 `tests/live_wecom.py` 跑出的 `dist/live-wecom-evidence.json`（`overall: PASS`）作为 Testing 4 通过证据。
   - **其他待确认项**：企业认证主体与确认函公章主体一致；正文落库字段与展示字段白名单（首测建议仅 `text`）；官方接口 5 天窗口内数据及时拉取（超窗游标报 `cursor_unavailable` 不会静默跳最新）；生产数据库最终选型另行确认。
