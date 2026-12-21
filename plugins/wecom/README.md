# wecom（企业微信增量同步与授权查询插件）

QwenPaw 独立插件：将企业微信中**已授权**的数据按数据集增量同步到本地数据库，并向**有阅读授权**的用户提供只读搜索和会话上下文读取。同步入库与授权查询在同一个插件内交付，不额外部署独立工具、MCP 服务或定时平台。

- 插件版本：`0.1.0`
- 清单声明：`type: "tool"`，`sdk.version: "1.0.0"`，`sdk.capabilities: ["tools"]`，`sdk.secrets: ["source_token"]`
- 适用宿主：兼容 QwenPaw 公开插件 SDK `1.0.0` 的版本；已在 **QwenPaw Desktop 2.3.1**（宿主自带 Python 3.11）实测安装、调用、停用、重启与配置更新
- 第三方依赖：**无**（运行时代码只用 Python 标准库与 `qwenpaw.plugins.tools`），`plugin.json` 的 `dependencies` 为空

## 权限与角色模型

宿主工具上下文 `RequestContext` 提供可信 `user_id / workspace_id / session_id / channel`，不含角色字段。因此本插件按管理员配置的授权映射判定权限，**只读取宿主可信上下文 `ctx.identity.user_id`**，绝不信任工具参数里的身份字段（schema 设 `additionalProperties: false`，handler 再做键白名单复核）。

| 工具 | 权限要求 | 行为 | 参数（JSON，只接受结构化参数） |
| --- | --- | --- | --- |
| `wecom_sync` | 同步管理权 `sync_grants` | 按已配置授权范围触发一次增量同步，不开放任意连接串/SQL/凭证入参 | `dataset_id`（可选；省略时同步当前账号有权的全部数据集） |
| `wecom_sync_status` | 同步管理权 `sync_grants` | 按运行标识查进度与结果；省略时查当前管理范围内最近一次运行。**绝不触发拉取** | `run_id`（可选） |
| `wecom_search` | 阅读权 `read_grants` | 授权范围内按关键词、时间段、会话组合筛选，返回摘要与续页游标 | `keyword`、`roomid`、`corpid`、`start`、`end`（毫秒时间戳）、`page_size`（1–50，默认 20）、`cursor` |
| `wecom_get_messages` | 阅读权 `read_grants` | 指定会话按时间顺序分页返回允许查看的字段及正文；支持同一会话内锚点定位前后文 | `roomid`（必填）、`anchor_msgid`、`context_before`（默认 2，0–20）、`context_after`（默认 2，0–20）、`start`、`end`、`page_size`、`cursor` |

权限规则：

- **同步权与阅读权完全独立、互不推导**：管理权不自动授予阅读权，阅读权不授予同步或状态查看权。
- **范围收敛**：阅读范围取 `read_grants` 与数据集 `scopes` 的交集；`read_grants` 中 `rooms` 为空数组表示该数据集已配置 `scopes` 内的全部会话，绝不超出 `scopes`。
- **统一拒绝**：身份缺失、无权限、越界 `roomid`/`corpid`、跨会话锚点（或会话内不存在锚点）、不存在/无权运行标识、跨范围/跨用户/筛选条件已变或权限已变的游标，均返回完全相同的报文 `{"error":"access_denied"}`（`is_error=True`），不泄露目标是否存在、条数或内容。
- **只读保证**：`wecom_search` 与 `wecom_get_messages` 只读取已提交数据，不访问来源端、不写业务数据、不推进同步游标；仅返回 `visible_fields` 白名单字段（默认 `["text"]`）。排序固定为 `(msgtime, msgid)` 升序，游标使用 HMAC-SHA256 签名并绑定 `user_id`、当前授权范围指纹与筛选条件指纹，翻页重新校验。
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
- 凭证读取顺序：优先 `context.config.secret("source_token")`（由 `sdk.secrets` 声明托管），其次数据集 `source.token_env` 指向的环境变量。不要把真实令牌写进代码库或验收证据。
- 进度隔离：`scope_key` 由 `(id, corpid, 排序后的 scopes)` 哈希生成，与数据库进度行绑定。变更 `scopes` 或 `corpid` 会产生新的进度键，从 `start_cursor` 重新开始，不会误用旧范围游标。

## 数据源 HTTP 契约（网关适配层）

官方企微会话内容存档接口（`GetChatData`）依赖企业专用加密 SDK 与密钥对解密，且有会话窗口限制（常见为最近 5 天）。本插件通过 `source.base_url` 对接已完成官方鉴权与解密的来源网关，协议采用与 `GetChatData` 分页语义对齐的 JSON 契约：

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

## 持久化与数据库初始化

- 存储位置：`PluginContext.storage.path("wecom.db")`（即宿主工作目录下 `plugin-data/wecom/wecom.db`）。使用插件级共享路径而非按工作区哈希隔离的 `ToolContext.storage`，确保不同工作区触发的同步共享同一进度与记录库。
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

生成 `dist/wecom.zip`（zip 内顶层目录为 `wecom/`，含 `plugin.json`、`main.py`、`README.md` 与 `wecom_core/*.py`；不含 `tests/`、缓存和本机配置）。`dist/` 已被仓库 `.gitignore` 忽略。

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
- 停用时先调用 `SyncManager.stop()` 停止接收新同步任务（在途任务在当前拉页边界以 `interrupted` 收尾），随后安全关闭 SQLite 连接。停用后四个工具从宿主工具注册表移除，调用均不可用；数据库文件保留，可用独立只读连接核对。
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

测试过程自动完成：构建 `dist/wecom.zip` → 用宿主 `safe_extract_zip` + `find_plugin_root` 解包 → 在系统临时目录创建隔离 `PluginTestHost` 安装 → 通过 `host.call_tool` 调用四个工具 → 用独立 `sqlite3.connect(...?mode=ro)` 且 `PRAGMA query_only=ON` 连接回读数据库。退出时回收宿主并删除临时目录（不依赖 `lab.py`，因为 `lab.py` 在 macOS 绑定特定外置 ESSD 卷、在非 macOS 依赖 `/tmp` 且使用 Unix 进程组信号，本插件测试已在系统临时盘自清理）。

测试只断言可观察结果：工具返回内容、模拟源收到的外部 HTTP 请求、宿主启停/配置更新结果，以及独立只读连接查到的全库快照（通过 `sqlite_master` 枚举表，按数据内容断言，不绑定插件内部函数、内部调用次数或具体表名）。

### 用例分组、输入、操作与预期结果

| 用例组 | 主要输入与操作 | 预期结果（实测结论见 `dist/e2e-evidence.json`） |
| --- | --- | --- |
| Testing 1 增量去重与范围 | 页 1 `[A, B, 范围外X]`，页 2 `[B, C]`；再重放 `[B, C]`、追加同键新版本 B、跨企业同名 `msgid`、未确认正文落库数据集；随后查状态 | DB 首次仅 A、B、C（`inserted=3, duplicate=1`），X 为 0；重放 `inserted=0`；版本更新计 `updated` 不增行；跨企业同 `msgid` 两行共存；正文落库未确认的数据集 `blocked` 且 0 请求；安装后 0 请求；同步/状态输出无正文、身份、令牌、URL |
| Testing 2 故障与重启续拉 | 空库页 1 `[A, B]`，页 2 首行 C 后跟一条 `msgid=None` 触发写库失败；关闭宿主用同一 root 重启恢复页 2 再同步；再补 D | 页 2 整批回滚（DB 只有 A、B，C 也不落库），状态 `partial` / `persist_failed`，游标停在首批；重启后只新增 C（`inserted=1`）且来源收到的起始游标等于首批游标；再同步新增 D |
| Testing 3 权限与生命周期 | `config={}` 后无 datasets 同步；挂起首请求并发触发第二次；来源中途按页 401 与持续 401；游标 409；停用后再调四个工具；重新启用 | 缺配置返回 `datasets_not_configured` 且不写库；并发第二次 `busy`；中途撤权 `partial`/`source_auth_failed` 保留已提交 m-2、持续撤权只发 1 次请求即停；409 返回 `cursor_unavailable` 不跳最新；停用后四工具均不可用、0 新请求、独立回读数据完好；重启/重启用后续拉新增 1 |
| Testing 5 搜索与上下文 | 两个企业四个会话含同关键词 `SYNTH-ALPHA` 与同时间戳消息；组合筛选、空关键词结果、page_size=3 翻页、命中消息锚点前后文与分页；关闭模拟源后再查并比对全库快照 | 组合筛选命中精确、空结果 `items=[]`；8 条分页结果与不分页结果完全一致且无重漏、按 `(msgtime, msgid)` 有序；上下文窗口与同会话 DB 顺序切片一致、正文与库一致、仅返回 `visible_fields`；断源后查询正常；查询前后全库（含游标与记录）逐行快照不变 |
| Testing 6 角色隔离与游标安全 | 仅管理权、仅阅读权、单房间阅读权账号；空 `user_id`；越界 room/corp/跨会话锚点/不存在房间；参数伪造 `user_id`/`source_token`/`base_url`；复用他人游标、改筛选条件用旧游标；`update_config` 撤权与缩范围后用旧游标；停用插件 | 管理权不能读、阅读权不能同步/查状态且不产生任何写库；四类拒绝报文逐字节相同；伪造参数 4/4 被拒且不触发来源请求；跨用户游标、改条件游标、撤权/缩范围旧游标均拒绝；停用后四个入口全不可用 |

测试通过后，`plugins/wecom/dist/e2e-evidence.json` 会写出脱敏计数与布尔核对结论（仅合成计数/状态码，无正文与真实身份），可直接摘入 PR 与工单证据。

## 临时选型与第二级真实企微验证（当前阻塞）

按 #188 Further Notes 与 Testing Decisions 4，**第一级（真实宿主 + 模拟来源 + 隔离测试库）通过不能替代真实企微接入通过**。当前状态明确如下：

1. **临时数据库选型（非生产定案）**：本版使用 Python 自带 SQLite（WAL）作为链路验证与本地持久化基线选型，满足插件隔离测试与零外部服务依赖；最终生产数据库选型（例如 PostgreSQL/MySQL 或宿主统一数据层）尚未确认，需项目负责人与管理员确认后再定，不能把 SQLite 当作生产强制要求。
2. **真实企微端到端验证（Testing 4）：阻塞，未执行**。本机没有获准的测试企业与接口环境，模拟结果不计为真实接入通过。解除阻塞需要管理员/企业提供并确认：
   - **获准测试企业与认证状态**：可用于联调的企业微信测试主体（非生产全员历史数据），企业认证/会话内容存档许可范围明确；
   - **接口权限与许可席位**：会话内容存档 API 开通及覆盖测试成员的许可席位，测试群与测试成员白名单；
   - **接口凭证与解密链路**：企业 `corpid`、会话存档 `secret`（或网关令牌）与加密私钥的安全注入方式；官方 `libWeWorkFinanceSdk` 解密网关（因为官方返回的是加密数据，需网关或受控适配层完成 `GetChatData` 拉取与解密后对接本插件 `/messages` 契约）；
   - **正文与字段落库授权确认**：明确允许持久化的字段清单、允许向授权 Agent 用户展示正文的字段范围（对应配置 `persist_body` / `persist_fields` / `visible_fields`），若来源协议或制度不允许保存正文，则按工单规则记录阻塞，不能以元数据搜索冒充会话读取验收；
   - **首次起点与回溯窗口确认**：官方会话存档接口的位置游标/时间窗口约束（常见最近 5 天）以及 `start_cursor` 与网关游标的映射关系，防止误拉历史或游标失效后被静默跳最新；
   - **隔离测试目标库**：获准的测试数据库位置与核对账号（不能指向生产库）。
