# 单机管理服务 · D1

[需求 #37](https://github.com/hansonyu183/zagent/issues/37) · [管理 OpenAPI](../contracts/openapi.yaml) · [沙箱 OpenAPI](../contracts/sandbox.yaml)

## 启动与查询

从仓库根目录执行。使用 Go 1.23 以上、Docker Compose、Node 26、pnpm 11 和能读取 zerp-ui 发行包的 gh。先用独立密码配置 POSTGRES_PASSWORD 和 ZAGENT_PASSWORD，后者用于本地 admin。保留原数据库卷时使用初始化时的数据库密码。

```sh
export PGHOST=127.0.0.1 PGPORT=5437 PGUSER=postgres PGDATABASE=zagent
export POSTGRES_PASSWORD ZAGENT_PASSWORD PGPASSWORD="$POSTGRES_PASSWORD"
docker compose up --wait
(
  cd web
  gh release download ui-v0.52.0 -R hansonyu183/zerp-ui -p zerp-ui-0.52.0-mobile-summary.tgz --skip-existing
  shasum -a 256 -c SHA256SUMS-mobile-summary &&
    pnpm install --frozen-lockfile && pnpm build
)
go run ./cmd/zagent
```

服务仅监听回环地址，默认打开 http://127.0.0.1:8737/ 。可用 ZAGENT_PORT 同步修改服务和 CLI 端口。宿主机进程从当前目录提供 web/dist、/openapi.yaml 和 /sandbox.yaml，启动时在指定数据库建管理审计表。结束进程后执行 `docker compose down` 保留数据卷。

- 登录名填 admin 或 `账套:操作员`。登录后显示管理实例状态。输入 Agent 编号查询沙箱，操作编号优先用于回读审计。
- 接入 OIT 时在服务端设置可信本机 OIT_URL（例如 http://127.0.0.1:8080）。经 oit-go 服务接口登录，再按会话读取账套和操作员编号。每次管理请求都复核该身份。只有显式配置的 OIT_ADMIN（一个 `账套:操作员编号`）获得管理权，默认无人获权。OIT 自身管理员标志无效。授权配置变更后重启。管理服务不接收员工消息，不转发工具调用。
- 启用[沙箱操作](sandbox.md)时同时设置 ZAGENT_SOCKET 为专用引擎 Unix socket 绝对路径、ZAGENT_IMAGE 为宿主已安装的受信镜像。复用同一管理会话和权限。
- CLI 从标准输入读取一行密码，输出 JSON，非成功退出码表示查询失败。示例在另一终端执行，OIT 登录还须导出 OIT_LEDGER 并将 ZAGENT_OPERATOR 改为操作员编号。

```sh
export ZAGENT_OPERATOR=admin
go run ./cmd/zagentctl status < "$PASSWORD_FILE"
go run ./cmd/zagentctl status "$AGENT" < "$PASSWORD_FILE"
go run ./cmd/zagentctl audit "$OPERATION_ID" < "$PASSWORD_FILE"
```

## 状态与审计

本地会话有效期 15 分钟，OIT 会话遵循 oit-go 返回的到期时间。令牌只保留在内存，退出及重启使管理会话失效。登录、退出、实例状态、沙箱操作和权限拒绝返回 X-Operation-ID。管理端使用 Bearer 凭证读取 /operations/{id}，或用支持请求头的流式客户端读取 /events/{id} 的 operation 事件。完成即关闭，未确认时最多跟踪 30 秒。审计保留时间、身份摘要、操作、HTTP 结果和已观察的运行状态，沙箱编号取摘要。沙箱调用前登记，结果写回失败或中断时 code 为 0，先读实际容器状态再决定后续动作。

## #29 自动化验收

在独立测试引擎和上述独立 PostgreSQL 容器执行。需 psql、createdb、dropdb、curl，空闲端口 18737 和 18738。先完成 Web 构建，设置 ZAGENT_SOCKET。测试镜像需支持 sleep 命令，下面复用数据库镜像启动无网络的临时容器。OIT_SRC 默认指向相邻 oit-go 检出，仅构建到临时目录。

```sh
(cd web && pnpm exec playwright install chromium)
ZAGENT_IMAGE=postgres:17-alpine tests/management/run.sh
```

脚本新建并清理两个临时数据库，用合成账套运行真实 oit-go。通过独立会话 API 和账套 SQL 核实操作员，以 REST、CLI、Chromium 操作管理服务，重启后对照 REST、SSE 和独立 SQL。标准输出列版本和脱敏操作编号。

2026-12-17 在 macOS arm64、Go 1.26.6、Docker Engine 29.5.2、PostgreSQL 17.12、Node 26.5.0、Playwright 1.61.1、@zerp/ui 0.52.0 mobile-summary、oit-go 2b4c77416a924f22cac10ab8f1b5fdcd76dace61 实测通过。以下为该轮操作编号前八位，临时库在取证后删除。

| 身份 | REST | CLI | Web | 三端结果 |
|---|---|---|---|---|
| 本地 admin | edf4902c | 2210ae07 | b04d75ee | 200 running |
| 普通 OIT | 9d2f1a88 | d62c55f0 | 4ae00191 | 403 无状态 |
| ZAgent 单独授权的 OIT | f080d57b | efd96e58 | ea5a5a25 | 200 running |

两个 OIT 操作员在隔离库均启用且非 OIT 管理员。三端同身份的审计摘要一致。普通用户停机被拒后 Docker 仍为 running，管理员查询 d448247e 与真实容器 ID 一致，停机 6fe5d608 返回 204 后 Docker 为 exited。重启后旧令牌返回 401，12 条记录的 API、事件和数据库结果一致。未调用模型或运行框架。仅验证身份接口，业务账套全量结构、长期授权与业务查询见 [B1](research/oit-go.md) 及后续任务。

## OIT 员工本人状态和唤醒

部署 `go build -o ./bin/ ./cmd/zagent ./cmd/zagent-presence`。管理进程沿用现有数据库、沙箱引擎、已安装框架和受信网关配置。仅在管理进程预置 `ZAGENT_PRESENCE_PUBLIC_KEY`，使用 [oit-go #249](https://github.com/hansonyu183/oit-go/blob/b1acdd7166183e9e6fa46f3748e57b0d0bcef6ac/docs/presence-proof.md) 专用 Ed25519 公钥的无填充 base64url，不能复用操作确认、消息或会话密钥。私钥留在 OIT。

在受信宿主同一系统账号下，给管理进程和渠道管理适配器指定同一 `ZAGENT_PRESENCE_SOCKET` 绝对路径。父目录由该账号独占，权限 0700，禁止挂进沙箱。未设置时不启用。不要把套接字、数据库、管理员密码或 Docker 权限分给 OIT。无新增 HTTP 路由。

聊天和业务页面共用以下渠道适配器调用。仅冷态时由受信适配器以固定路径执行 `zagent-presence status` 或 `zagent-presence wake`。使用私有管道向标准输入写入对应动作的 proof 原字节后关闭，不加换行。不得用命令行、日志或环境变量传证明。不得传正文、目标、原会话或原 HTTP 请求。仅传所需套接字配置，调用取消时停止等待。

| 命令结果 | 渠道侧 Manage 处理 |
| --- | --- |
| 退出 0，sleeping | EntrySleeping。仅在 status 后重新核权签发 wake |
| 退出 0，pending | EntryPending，保留原请求等待 |
| 退出 0，probe | EntryReady 仅触发重新 Probe，须实际探测本人入口后才可直发 |
| 退出 3，denied | 身份、证明或绑定被拒绝，停止操作 |
| 其他退出、断连或未知输出 | 未确认，等待重新核验，不推断交付状态 |

管理端每次验签后重新核验本人绑定、启用和实际安装。管理审计只记录脱敏处理人、动作、时间与结果码，0 表示结果尚未确认。无效证明未取得员工身份。适配器不负责渠道签发、投递或回执。

定向核验时将 OIT_PRESENCE_VECTOR 指向 #249 的 internal/presence/testdata/presence-v1.json，运行 `go test -race -count=1 -run '^TestPresence' ./internal/management`。

## 受信宿主操作确认

管理进程默认不监听确认通道。启用时使用同一受信账户独占的私有目录和不同的绝对 Unix socket 路径，均不得挂入沙箱。无 HTTP 路由。

* 管理端监听 `ZAGENT_CONFIRM_SOCKET`，限定工具宿主按原执行键对账及检查管理实例生命周期。使用 `management.Confirmations{DB: db, Current: current}` 的 Wait 登记，Reconcile 查原 ID 和状态。消费前用 WatchManager(ctx) 建立连接，将 watch.Ready 交给 Ready，结束关闭 watch。只有 Consume(ctx, id, key) 成功才可继续原调用一次。管理断连、状态未知或返回错误均不可放行。consumed 不能证明业务成功，办理结果由工具按原请求做 aa-check 结果核对，不盲重投。
* 管理端监听 `ZAGENT_DECISION_SOCKET`，只信部署预置的 `ZAGENT_CONFIRM_PUBLIC_KEY`（独立 Ed25519 公钥，无填充 base64url）。员工适配器在可信展示原操作并取得 oit-go employee-confirmation v1 本人证明后，无参数运行 `zagent-confirm`，私有 stdin 写入小写确认 UUID、一个空格、proof 后直接 EOF。仅成功提交打印 recorded。失败或回执丢失走原键对账。不得传正文、口令、会话或自报操作。
* 工具宿主监听 `ZAGENT_CONFIRM_CURRENT_SOCKET`。每次决定管理端从等待记录取原执行键，发一个 JSON 字符串。工具按同一 Current 规则重核本人、现权与原基线，成功用 `json.NewEncoder(conn).Encode(evidence)` 写一份 management.OperationEvidence（最多 4096 字节）后关闭，失败直接关闭。仅传绑定、操作名与目标、参数、版本的摘要。缺来源保持等待。
* 操作名为 `operation:oit:` 加 tool。按号只读与 oit-go #266 onlineActions 六项分别绑定，禁止复用批准。办理需要工具用原在线会话做 aa-check permission 和相应来源复核。核查本身不能登记为办理。管理端不签发、不执行业务。员工展示及签发接线、环境密钥轮换和工具现权服务需分别落实。

定向测试使用全新合成 PostgreSQL 库 za46decision。PGHOST 与 ZA46_CONFIRM_BIN 指向同一独占绝对目录，内置本次构建的 zagent 和 zagent-confirm。设置 OIT_CONFIRM_VECTOR 指向 oit-go 的 internal/confirmation/testdata/confirmation-v1.json，运行 `go test -count=1 -run '^Test(DecisionHost|ConfirmationVector)$' ./internal/management`。进程测试使用临时签名及合成来源，不调用业务接口。
