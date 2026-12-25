# OIT 0.6.0

## 安装与启停

工具联验宿主为 hansonyu183/QwenPaw（`387b29e52`）。使用支持 `qwenpaw.hub.plugin_admin.PluginAdmin` 的 QwenPaw Hub。中心组件依赖宿主 Python 环境、cryptography 和 jsonschema 4。个人插件继续使用 SDK 1.0 tools。部署前备份 Hub 数据、密钥和原插件包。

1. 在 `plugins/oit` 运行 `sh build.sh`，将 `dist/oit.zip` 上传到平台插件管理，保存并启用。上传只安装个人插件。中心组件只部署在受信 Hub 端。
2. 将同一交付包中的 `oit_hub` 和 `personal_bridge` 安装到 Hub 专用 Python 搜索路径，禁止普通用户写入。配置 `OIT_CONTRACTS` 指向与目标 oit-go 服务匹配的只读 contracts 目录，含格式 3 的 manifest.json 和同版 oit.openapi.json。
3. 仅部署管理页面时，在 Hub 启动环境的 `QWENPAW_HUB_PLUGIN_ADMINS` 列表中加入 `oit_hub:create_admin`，重启单进程 Hub。管理组件只注册页面及配置操作，不自动授权 Agent 或启动个人调用桥。
4. 管理员打开「插件管理」，在已保存的 `plugin/oit` 行点击「配置」。组件复用 Hub 登录态，管理页在独立沙箱中运行。停用或卸载后管理入口关闭。停用前按需撤销授权，保留 Hub 数据目录的 `oit.enc` 和 `secrets/oit.key`。丢失密钥须在服务端撤销并重签。

### 带个人调用桥的组合部署

已有个人调用桥的环境使用下列组合入口。它与工具共用一个授权库实例，自动注册管理组件。此模式不要同时在环境变量中重复注册。仅允许宿主账号写入套接字父目录。由受信代理通过 Unix 套接字提供 HTTPS，保留访问控制，禁止外部访问 `/oit/tool`。每个已授权个人运行时需要独立的临时桥接凭据及套接字访问，中心包、密钥和全员凭证不得分发到个人目录。

```sh
umask 077
export QWENPAW_HUB_DIR=/private/var/oit-lab/hub
export OIT_BRIDGE_SOCKET=/private/var/oit-lab/hub.sock
export OIT_CONTRACTS=/private/var/oit-lab/contracts
python -m uvicorn oit_hub:create_app --factory --uds "$OIT_BRIDGE_SOCKET" --workers 1
```

供受信 Mattermost 扩展组合时，install 返回的 app.state.oit_control 是本进程共享的 Control。用其 chat_scope(uid, ledger, operator, owner, directory_session) 上下文核对有效授权和聊天映射，作用域内同步调用同一实例的 tool，禁止跨 await 持锁。owner 为聊天用户 ID，directory_session 返回主账套 ID 和管理员直接登录会话。此接口不通过 HTTP 暴露。

## 管理与使用

单人操作从「用户管理 → 选择用户 → 个人凭证 → plugin/oit」进入。打开个人页或切换账套时自动读取组织目录，选择或输入操作员编号。展开「管理员临时凭据」可手动读取，展开「授权维护」管理授权。使用该账套的管理员临时凭据绑定、签发或更新。每个账套独立展示操作员和授权状态，切换时清空临时凭据和候选列表。查证、重试、撤销和解绑均限定当前用户。服务配置和批量操作仍从插件管理进入。

组合部署可向 install 传入 directory_session(ledger) 回调，按指定账套从受信配置选择独立会话，禁止用请求值拼接文件路径，返回受信服务根地址、账套 ID、管理员直接会话。仅个人页读取匹配服务及账套的组织目录时使用。未配置会话的账套须手动填写临时凭据。

在「服务与契约」填写受信服务地址（如 `https://oit.example.org`）、客户端 ID、客户端密钥、manifest 的 version 及可选的默认账套。插件在配置、刷新管理页和执行账套管理操作时自动从 `GET /api/v1/_session/ledgers` 读取全部可用账套。读取失败不采用旧清单，不删除绑定或自动签发。仅隔离测试允许 HTTP 127.0.0.1。服务和客户端变更前先解绑。禁用代理对认证头和正文的采集。

从 0.1 升级时同步替换 Hub 组件、个人插件和契约目录。旧版本与新清单不匹配，或服务返回的模型版本与当前契约不符时，Hub 保留绑定和加密凭证，暂停目录检索和业务调用。模型版本失配会清除已保存的契约版本，重启后仍须重新配置。管理员在原服务、客户端和账套下重新填写密钥并保存新清单的 version，重启个人运行时。

### 绑定与批量操作

选择账套，使用该账套管理员直接登录 OIT（`POST /api/v1/_session/token`，请求头 `X-OIT-Ledger` 指定账套）。仅向 OIT 发送登录 JSON，`operator` 和 `password` 均为非空字符串。将返回的 `token` 和 `csrfToken` 填入 Bearer 和 CSRF 栏。可选读取已启用的组织目录。每行填写 `<Hub 用户完整 ID> <操作员编号>`，点击“更新绑定”。同一账套内用户与操作员一一对应。换人会先撤销旧授权。

**未勾选用户时，当前账套的批量操作面向全部绑定，包括撤销和解绑。** 只处理部分用户时先勾选。“全部账套批量签发”独立于勾选范围，按已绑定账套分别输入管理员临时凭据，逐账套签发并显示结果。单个账套失败不影响其他账套。

签发或更新会跳过已停用或不存在的 Hub 用户，以及处于 `verify`、`revoke_pending` 的绑定。根据返回状态处理：

| 状态 | 操作 |
| --- | --- |
| `failed:原因` | 排除原因后点击“仅重试失败项”。 |
| `verify` | 点击“查证授权”同步服务端状态。查证不会签发，也无法恢复丢失的轮换凭证明文。 |
| `reauthorize` | 重新签发。 |
| `revoke_pending` | 重试撤销，确认后再换绑。 |

操作后关闭配置窗口以清空页面输入。审计使用 `oit.audit` 日志，保留 INFO 级别。

### 管理 API

使用宿主插件管理通道。传 `null` 读取启用用户、配置和绑定，传 JSON 对象执行操作。按 `action` 提供以下字段。

- `configure` 传 `url`（不含路径的服务地址）、`client`、`secret`、`version`，可选 `default` 指定服务返回的可用账套。
- 其余操作都传 `ledger` 和 `session`（含 `token`、`csrfToken`）。`directory` 返回组织人员，`bind` 另传 `pairs` 数组，每项含 `user`、`operator`。
- `issue`、`retry`、`check`、`revoke`、`unbind` 可用 `users` 数组限定 Hub 用户 ID。省略时选中该账套全部绑定，空数组不选中任何人。响应中的 `bindings` 列出所有账套的现有绑定。按账套和用户核对结果。解绑成功的记录不再返回，撤销结果待确认的记录保留为 `revoke_pending`。

### Agent 工具

0.4.0 将插件类型从 General 改为 Tool。宿主不支持跨类型覆盖。旧版升级前备份并解除平台资源引用，卸载旧包并保存后再安装新版。保留 Hub 授权库和密钥。

管理员在 Agent 模板中启用 `oit_apis` 和 `oit_call`，指定可调用工具的模型及足够的额度，向成员分配模板。单独完成 OIT 绑定和签发不会让工具出现在模型中。

同一 Hub 用户的多个 Agent 共用该用户在对应账套的授权。两个工具都可传 `ledger`，省略时使用配置的默认账套。未配置默认账套时须显式指定。未绑定的账套会被拒绝。

- `oit_apis` 的参数均可选。`module` 精确匹配路径首段（如 `sup`），`path` 匹配路径子串，`keyword` 在方法、路径和说明中忽略大小写查找。默认返回简表，`detail=true` 附带参数、请求体及响应定义。
- `oit_call` 必填 `method` 和 `path`。路径以 `/` 开头，省略 `/api/v1`，填入实际路径参数。按契约用 `query` 和 `body` 对象分别传查询参数和请求体。目录和调用共用一份契约，无需选择协议。Hub 从清单的 `browserModelVersion` 读取业务请求头 `X-OIT-Model-Version`。

在有权读取 AB 的测试账号请求 `oit_apis(keyword="by-number",detail=true)`，预期看到路径模板及参数。新会话直接调用 `oit_call(method="GET",path="/sup/v_ab/by-number/AB-1")`，核对默认账套单据。撤销后该用户所有 Agent 对此账套的调用均应被拒绝。

0.6.0 使用 oit-go 模型 38。升级时同步替换 Hub 组件、个人插件和同版契约目录，按清单版本重新配置。签发和续签时，Hub 根据 `routes`、`permissions.mup` 和 `availability` 生成个人账套目录。检索和直接调用共用该目录，服务端逐次核验数据范围和业务状态。

- 单据和主数据从路由第二段取原生权限对象，要求读取 A 和对应路径的 `availability.entries` 操作。新增还需 B 或 S，修改需 B 或 U，删除需 B 或 T。办理操作按原生动作码和同名操作核验。管理员沿用原生管理员资格，仍需账套开放相应操作。
- 报表要求报表执行权限和入口可用。账簿同时核验原生权限和 `availability.books`。有权用户可查询契约中固定的应付 bills、parties、brands。仅限本机直连、路由冲突或无法确认操作权限的接口不开放。

### 客户报价与按报价开单

1. 在同一账套用 `oit_apis(path="/quote",detail=true)` 获取实际路径。报价沿用单据新增资格，服务端还会核对扩展配置、客户范围及商品权限。以 KY 为例，调用 `oit_call(method="POST",path="/eba/v_bb/quote",body={"customerId":"C1","productId":"P1"})`。只读返回的 `data` 中，`spec` 是包装规格，`unitPriceYuan` 是每基本单位含税单价（元，六位小数字符串）。无价或失败时交人工处理。
2. 文员确认后，将原始 `data` 加上 1 至 250 的整数桶数 `buckets` 作为 `values`，向同一单据集合提交 `POST`，请求体含 `type="BB"`、`action="create"` 和 `values`。一次一种商品，保留原始字符串精度。成功返回未审核订单 ID。
3. 服务端明确返回报价开单冲突时，核查订单并重新报价、确认。写入结果不明时先核查，禁止自动重放。文员确认由上层开单流程负责。

中心组件以单进程串行处理授予、轮换和业务请求，慢请求会使其他调用等待。撤销及换绑在正在执行的请求结束后生效。短会话过期按需续签，读取请求（含报价、报表和账簿 POST 查询）遇 401 最多续签后重试一次，写入不会重放。

## 隔离验证

先构建对应版本的控制台，设置 `QWENPAW_CONSOLE_STATIC_DIR` 指向构建产物。只验收管理页面、鉴权、配置保存和轮换时，设置 `OIT_SOURCE` 指向 oit-go 检出，运行 `sh tests/lab.sh admin`，无需 MySQL。

完整工具联验使用临时 HOME、原生 Local 沙箱以及已装本项目依赖的 QwenPaw Python 环境。另需 pytest、Playwright Chromium。真实联验还需满足 oit-go 的 go.mod 要求的 Go 工具链和 MySQL 8.0。以下命令从源码插件目录执行，先导出绝对路径环境变量 `OIT_SOURCE`（oit-go ebadf36 检出）和 `MYSQL_HOME`（MySQL 安装目录）。模拟测试的管理页通过 Playwright 路由到同一 Hub TestClient，模型使用本地合成流，个人运行时仍通过真实 Unix 套接字调用。

```sh
sh tests/lab.sh
```

真实联验只读取外部项目的合成 SQL，临时创建两个独立账套，关闭 MySQL 网络端口。预期同号 AB-1 分别返回 11.25 和 22.50，另一操作员受创建人范围限制。应付明细只返回所属部门的账单。报价、按报价开单和冲突分支使用合成 OIT 响应单独验证。服务重启后仅续签一次，收回读取权限和撤销后均拒绝。验收脚本结束时停止运行时、测试网关、oit-go 和临时数据库。

构建和联调使用[插件临时目录规则](../README.md#临时目录)。
