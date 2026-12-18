# OIT 0.2.0

适配 hansonyu183/QwenPaw 2.3.2b1（5cb2f8dea），macOS Local 隔离，Python 3.12。个人插件使用 SDK 1.0 tools。中心组件通过该版本的 ASGI 工厂组合原生 Hub，依赖同环境的 FastAPI、uvicorn、httpx、cryptography 和 jsonschema 4。Hub 组件依赖该版本的宿主 Python 接口，升级需重新联验。两个组件同包交付，无需修改宿主源码。

## 安装与启停

1. 用 `sh build.sh` 生成 dist/oit.zip，解压至宿主管理员专属目录。构建需要 macOS 的 zip、unzip 和 trash。使用仓库版 oit-go 182736b 的 contracts 目录，含格式 3 的 manifest.json 和同版 oit.openapi.json。配置独立的受信客户端，保护其密钥。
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

从 0.1 升级时同步替换 Hub 组件、个人插件和契约目录。旧版本与新清单不匹配时，Hub 保留绑定和加密凭证，暂停调用。管理员在原服务、客户端和账套下重新填写密钥并保存新清单的 version，重启个人运行时。

选择账套，输入该账套管理员通过 POST /api/v1/_session/token 直接登录取得的临时 Bearer 和 CSRF。可选读取已启用的组织目录。按每行 `<Hub 用户完整 ID> <操作员编号>` 绑定。未勾选时签发或更新本账套全部绑定，勾选可单独操作。明确失败显示 failed 及原因，使用仅重试失败项。verify 须查证，reauthorize 须重新签发，revoke_pending 须重试撤销后再换绑。轮换响应丢失无法恢复明文。审计使用 oit.audit 日志，保留 INFO 级别。

管理 API 为 GET /oit/admin 和 POST /oit/admin，均使用 Hub 管理员 Bearer。后者的 action 可选 configure、directory、bind、issue、retry、check、revoke、unbind。除 configure 外提供 ledger 和 session（token、csrfToken）。bind 传 pairs 数组，每项含 user、operator。批处理可传 users 数组。页面退出后清空临时输入。

在有权读取 AB 的测试账号请求 `oit_apis(keyword="by-number",detail=true)`，预期看到 路径模板及参数。新会话直接调用 `oit_call(method="GET",path="/sup/v_ab/by-number/AB-1")`，核对默认账套单据。撤销后同一用户所有 Agent 均应拒绝。工具只接受相对 /api/v1 的路径。目录和调用共用一份契约，无需选择协议。Hub 从清单的 browserModelVersion 读取业务请求头 X-OIT-Model-Version。

当前覆盖有明确权限声明的 AA、AB 读取、AB 送审与撤回，以及应付账簿的 bills、parties、brands 查询。示例为 `oit_call(method="POST",path="/ebm/ebm_rep.pay/books/bills/read",body={"domain":"party-ledgers","kind":"C","view":"bills","limit":25})`。请求中的 C 对应权限资源 party-ledgers:party:DX:bills，须同时具有 read 和 query。未映射的操作不开放。服务端最终核验数据范围和状态。写入结果未知时先查证，禁止自动重放。

“全部账套批量签发”按账套分别输入管理员临时凭据，一次处理所有绑定并逐项显示结果。单个账套失败不影响其他账套。中心组件以单进程串行处理授予、轮换和业务请求，慢请求会使其他调用等待。撤销及换绑在正在执行的请求结束后生效。对签发或续签结果存疑时，通过查证授权同步服务端状态，查证不会重新签发。短会话过期按需续签，读取请求（含应付 POST 查询）遇 401 最多续签后重试一次，写入不会重放。

## 隔离验证

使用临时 HOME、原生 Local 沙箱以及已装本项目依赖的 QwenPaw Python 环境。另需 pytest、Playwright Chromium。以下命令从源码插件目录执行，OIT_SOURCE 指向 oit-go 182736b 检出，MYSQL_HOME 指向 MySQL 8.0 安装目录。模拟测试的管理页通过 Playwright 路由到同一 Hub TestClient，模型使用本地合成流，个人运行时仍通过真实 Unix 套接字调用。

```sh
sh build.sh
lab=$(mktemp -d /private/tmp/oit.XXXXXX)
export OIT_PACKAGE="$lab/package" OIT_BINARY="$lab/oit"
unzip -q dist/oit.zip -d "$OIT_PACKAGE"
export PYTHONPATH="$OIT_PACKAGE:$PYTHONPATH"
python -m pytest -q tests
(cd "$OIT_SOURCE" && go build -o "$OIT_BINARY" ./cmd/oit)
python tests/real.py
trash "$lab"
```

真实联验只读取外部项目的合成 SQL，临时创建两个独立账套，关闭 MySQL 网络端口。预期同号 AB-1 分别返回 11.25 和 22.50，另一操作员受创建人范围限制。应付明细只返回部门范围内的账单。服务重启后仅续签一次，收回读取权限和撤销后均拒绝。验收脚本结束时停止运行时、测试网关、oit-go 和临时数据库。
