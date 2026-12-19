# OIT 0.2.1

适配 hansonyu183/QwenPaw 2.3.2b1（5cb2f8dea），macOS Local 隔离，Python 3.12。个人插件使用 SDK 1.0 tools。中心组件通过该版本的 ASGI 工厂组合原生 Hub，依赖同环境的 FastAPI、uvicorn、httpx、cryptography 和 jsonschema 4。Hub 组件依赖该版本的宿主 Python 接口，升级需重新联验。Hub 依赖的 packages/personal_bridge 随包提供，只安装在中心目录。两个组件同包交付，无需修改宿主源码。

## 安装与启停

1. 在源码目录 `plugins/oit/` 运行 `sh build.sh`（需要 zip 和 trash），用 unzip 将 `dist/oit.zip` 解压至宿主管理员专属目录。已有安装包可直接解压。使用仓库版 oit-go 182736b 的 contracts 目录，含格式 3 的 manifest.json 和同版 oit.openapi.json。配置独立的受信客户端，保护其密钥。
2. 使用独立 Hub 数据目录或先停原 Hub 并备份数据。在解压目录按下例启动单进程 Hub。套接字父目录仅宿主账号可写，路径使用绝对短路径。由现有受信反向代理通过该 Unix 套接字提供 Hub，使用 HTTPS 并保留原有访问控制。不要将 /oit/tool 暴露给外部。不要允许外部直接访问无管理员的初始化页面。
3. 在每个获授权用户的个人工作目录 plugins/ 下安装解压出的 oit 目录，按宿主插件管理页启用。重启个人运行时以接收本次启动签发的独立凭据。进程中只注入本人的临时桥接凭据及套接字路径，不能把中心包、密钥或全员凭证复制到个人目录。
4. 在插件管理页停用 oit 即卸载两个工具。全局停用前先撤销授权，停止实例与组合 Hub，按原方式启动 Hub。保留 Hub 数据目录下的 oit.enc，单独保护和备份 secrets/oit.key。丢失密钥须在服务端撤销并重签。授权库及审计不得提交。

```sh
umask 077
export QWENPAW_HUB_DIR=/private/var/oit-lab/hub
export OIT_BRIDGE_SOCKET=/private/var/oit-lab/hub.sock
export OIT_CONTRACTS=/private/var/oit-lab/contracts
python -m qwenpaw.plugins.check ./oit --runtime
python -m uvicorn oit_hub:create_app --factory --uds "$OIT_BRIDGE_SOCKET" --workers 1
```

## 管理与使用

打开 Hub 同源 /oit，输入 Hub 管理员登录令牌并读取绑定。在服务设置填写 https://oit.example.org、客户端 ID sync、客户端密钥、manifest 的 version、账套 east,west 和默认 east。仅隔离测试允许 HTTP 127.0.0.1。服务和客户端变更前先解绑。管理端只允许受信服务，配置前核实地址，禁用代理对认证头和正文的采集。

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

操作后点击“退出”清空页面输入。审计使用 `oit.audit` 日志，保留 INFO 级别。

### 管理 API

`GET /oit/admin` 读取启用用户、配置和绑定。`POST /oit/admin` 接收 JSON，两者均要求 Hub 管理员 Bearer。按 `action` 提供以下字段。

- `configure` 传 `url`（不含路径的服务地址）、`client`、`secret`、`version`、`ledgers`（非空且不重复的账套 ID 数组），可选 `default` 指定其中一个账套。
- 其余操作都传 `ledger` 和 `session`（含 `token`、`csrfToken`）。`directory` 返回组织人员，`bind` 另传 `pairs` 数组，每项含 `user`、`operator`。
- `issue`、`retry`、`check`、`revoke`、`unbind` 可用 `users` 数组限定 Hub 用户 ID。省略时选中该账套全部绑定，空数组不选中任何人。响应中的 `bindings` 列出所有账套的现有绑定。按账套和用户核对结果。解绑成功的记录不再返回，撤销结果待确认的记录保留为 `revoke_pending`。

### Agent 工具

同一 Hub 用户的多个 Agent 共用该用户在对应账套的授权。两个工具都可传 `ledger`，省略时使用配置的默认账套。未配置默认账套时须显式指定。未绑定的账套会被拒绝。

- `oit_apis` 的参数均可选。`module` 精确匹配路径首段（如 `sup`），`path` 匹配路径子串，`keyword` 在方法、路径和说明中忽略大小写查找。默认返回简表，`detail=true` 附带参数、请求体及响应定义。
- `oit_call` 必填 `method` 和 `path`。路径以 `/` 开头，省略 `/api/v1`，填入实际路径参数。按契约用 `query` 和 `body` 对象分别传查询参数和请求体。目录和调用共用一份契约，无需选择协议。Hub 从清单的 `browserModelVersion` 读取业务请求头 `X-OIT-Model-Version`。

在有权读取 AB 的测试账号请求 `oit_apis(keyword="by-number",detail=true)`，预期看到路径模板及参数。新会话直接调用 `oit_call(method="GET",path="/sup/v_ab/by-number/AB-1")`，核对默认账套单据。撤销后该用户所有 Agent 对此账套的调用均应被拒绝。

当前覆盖有明确权限声明的 AA、AB 读取、AB 送审与撤回，以及应付账簿的 bills、parties、brands 查询。示例为 `oit_call(method="POST",path="/ebm/ebm_rep.pay/books/bills/read",body={"domain":"party-ledgers","kind":"C","view":"bills","limit":25})`。请求中的 C 对应权限资源 party-ledgers:party:DX:bills，须同时具有 read 和 query。未映射的操作不开放。服务端最终核验数据范围和状态。写入结果未知时先查证，禁止自动重放。

中心组件以单进程串行处理授予、轮换和业务请求，慢请求会使其他调用等待。撤销及换绑在正在执行的请求结束后生效。短会话过期按需续签，读取请求（含应付 POST 查询）遇 401 最多续签后重试一次，写入不会重放。

## 隔离验证

使用临时 HOME、原生 Local 沙箱以及已装本项目依赖的 QwenPaw Python 环境。另需 pytest、Playwright Chromium。真实联验还需满足 oit-go 的 go.mod 要求的 Go 工具链和 MySQL 8.0。以下命令从源码插件目录执行，先导出绝对路径环境变量 `OIT_SOURCE`（oit-go 182736b 检出）和 `MYSQL_HOME`（MySQL 安装目录）。模拟测试的管理页通过 Playwright 路由到同一 Hub TestClient，模型使用本地合成流，个人运行时仍通过真实 Unix 套接字调用。

```sh
(
set -eu
: "${OIT_SOURCE:?}" "${MYSQL_HOME:?}"
sh build.sh
lab=$(mktemp -d /private/tmp/oit.XXXXXX)
trap 'trash "$lab"' EXIT
export OIT_PACKAGE="$lab/package" OIT_BINARY="$lab/oit"
unzip -q dist/oit.zip -d "$OIT_PACKAGE"
export PYTHONPATH="$OIT_PACKAGE"
# 避免 Python 优先导入当前源码目录的 oit_hub
python -P -m pytest -q tests
(cd "$OIT_SOURCE" && go build -o "$OIT_BINARY" ./cmd/oit)
python tests/real.py
)
```

真实联验只读取外部项目的合成 SQL，临时创建两个独立账套，关闭 MySQL 网络端口。预期同号 AB-1 分别返回 11.25 和 22.50，另一操作员受创建人范围限制。应付明细只返回部门范围内的账单。服务重启后仅续签一次，收回读取权限和撤销后均拒绝。验收脚本结束时停止运行时、测试网关、oit-go 和临时数据库。
