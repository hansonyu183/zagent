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

- 登录名填 admin 或 `账套:操作员`。管理员登录后显示管理实例状态，可输入 Agent 编号查询沙箱，操作编号优先用于回读审计。普通员工登录后只显示个人偏好和会话历史，管理状态查询仍为 403。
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

## #44 管理进程内的人员身份

[身份解析](../internal/management/person.go)仅供管理包内的受信请求处理代码使用。沿用登录时的服务实例，在每次请求上调用。失败时已写入拒绝响应，立即返回。

```go
scope, ok := s.person(w, r)
if !ok {
    return
}
// 在管理进程内核对 scope.admin、scope.agent 和本次 scope.actor。
```

本地管理员及逐请求通过 OIT 核验的 OIT_ADMIN 得到 `(true, "")`。普通用户按经复核的账套和操作员一次查询当前绑定及治理状态，只能得到 `(false, 本人用户 Agent ID)`。不沿负责人关系查找。预留、非活动绑定、独立 Agent 或已停用用户 Agent 均拒绝。请求参数和头部指定的目标不能改变身份。

管理包保留请求、会话和凭证。不得缓存或从客户端反序列化范围。解析成功只确定身份，不授予内容访问。C 在检索、解析旧引用时仍需独立核验目标和来源现权。既有管理接口仍限管理员。

### 会话历史搜索

Web 打开“会话历史”，输入目标 Agent 编号和检索词。CLI 使用 `zagentctl search "$AGENT"`，标准输入第一行为密码，第二行为单行 JSON，例如 `{"term":"采购"}`。两端共用 [POST /history/{agent}/search](../contracts/openapi.yaml)。请求体最多 4096 字节，检索词不得为空。URL、命令参数和审计不包含检索词。成功返回 hits，按宿主顺序列出 messageId、conversationId 和 turn，不返回正文、摘要或原生会话 ID。每次查询和翻页重新请求，不凭命中授权引用。空数组表示没有可见命中。

`management.Register` 第五参注入 [SearchHistory](../internal/management/search.go)。与当前偏好共用人员、目标核验及脱敏审计。本人传本次核实的账套和操作员，限定当前有效绑定的本人 Agent。系统管理员传空 self 和 admin=true，无需另行审批。受信宿主仍须独立确定唯一目标分区并调用 [#162 的 HistoryIndex.Search](https://github.com/hansonyu183/zagent/blob/6d28ccd/adapters/freehand/sync.go)，逐条复核原消息、偏好版本及来源许可。仅投影 [HistoryHit](../internal/endpoint/history.go)。拒绝返回 403，分区歧义返回 409。标准命令接入[独立搜索客户端](../internal/freehandhost/preferences/socket.go)。未配置、超时或私库不可用时返回 503。管理服务不持有私库连接。

#### 历史搜索只读宿主

单独启动 `zagent-preferences -history`，仅提供历史搜索。沿用下文独立只读宿主的专用目录与平台只读配置，管理端与搜索进程共享独立的 `ZAGENT_HISTORY_SOCKET` 绝对路径。只给搜索进程配置 `ZAGENT_HISTORY_DSN`，指向已安装 [HistorySchema](freehand-history.md) 的私库。不得复用或扩大偏好读端权限。宿主不建表、不采集、不启动模型。单次私有调用限时 3 秒，定位响应超过 1 MiB 则整次失败。

- 搜索身份只需 SELECT。[隔离用例](../tests/runtime/history_search.py)列出收件表和索引所需列。AB 单据和应付查询沿用目标本人范围的 ZAGENT_AB_REFERENCE_SOCKET 和 ZAGENT_PAYABLES_SOCKET 核验，缺少核验时隐藏关联轮次。管理员也不能跳过来源核验。
- 部署方在私库提供受信只读视图 `public.zagent_history_permits`，仅暴露源消息及此前上下文当前允许读取、且完整正文仍获独立许可的轮次。按 ledger、operator_id、agent、message_id、conversation（均为 text）和 turn（bigint）唯一定位，question_sha256 与 reply_sha256 为两个 32 字节 bytea，来自采集时同一受信内容策略。不得从索引、收件正文或搜索请求自行生成许可。撤权必须从视图移除，读端逐命中重新查询。无许可或正文不符时跳过，视图查询失败、重复或摘要格式错误时整次失败。
- 运行 `python3 -B -m tests.runtime.history_search`，环境同下文双库联验。标准管理命令、CLI 和独立宿主读取真实 PostgreSQL 私库。索引记录与策略输入为合成样本，不覆盖原生采集、生产许可签发或在途撤权截断。

定向验证沿用下文隔离登录环境，使用合成账套 trial（加载 tests/management/ledger.sql 和 directory.sql）和空管理库 za44search。构建 web/dist，安装 Playwright Chromium 并设置 ZA44_CLI 指向 zagentctl 绝对路径后执行 `PGDATABASE=za44search go test -race -count=1 -run '^TestHistorySearch$' ./internal/management`。使用合成宿主返回，验证员工、管理员两端查阅及审计，不代表私库检索已联通。

### 当前个人偏好只读入口

Web 打开“个人偏好”，填写 Agent 编号后查询。CLI 使用相同的登录环境和密码输入，运行 `zagentctl memory "$AGENT" < "$PASSWORD_FILE"`。普通员工限本人，系统管理员可指定目标。两端显示或输出操作编号、版本和当前偏好。200 且 preferences 为 {} 表示暂无偏好，503 表示读取服务未接通或暂不可用。CLI 成功时输出 id、code 和 data，失败时退出码非零且不输出偏好。

两端凭管理会话调用 [GET /memory/{agent}](../contracts/openapi.yaml)。请求不带查询参数或正文。成功只返回当前 version 与 preferences，禁止缓存。管理审计使用请求人摘要、路由、状态码，目标核对阶段起在 status 记录目标摘要。审计失败不返回内容。

标准命令在 `management.Register(mux, platform, password, read, search)` 第四参注入 [ReadPreferences](../internal/management/memory.go) 的[私有客户端](../internal/freehandhost/preferences/socket.go)。未配置或读端不可达时，符合资格的查阅请求返回 503。不得把 Inbox.DB、私有库凭证、收件器或消息交给管理服务。该接口不提供写入、历史对话或历史版本。

- 普通用户的 target 必须等于本次本人 Agent。仅传经核验的 self 账套和操作员、目标及 admin=false。宿主再次 ResolveSelf 复核目标，按账套、操作员、Agent 三项精确读取。
- 系统管理员无需另行审批。管理端传 admin=true 和空 self，宿主按指定 Agent 读取，不冒用员工身份。不得猜测多归属分区或拼接不同分区。歧义返回 governance.Conflict（409），越权返回 governance.Forbidden（403）。
- 宿主仅交付 #146 校验通过的当前封闭偏好及版本。没有偏好时返回空 map，初始版本 0，忘记后保留当前版本。来源或依赖异常返回错误（503）。管理端不转发错误详情、员工凭证或自报身份。

#### 独立只读宿主

构建 `go build -o ./bin/ ./cmd/zagent ./cmd/zagent-preferences`。管理端和[宿主读端](../cmd/zagent-preferences/main.go)使用相同的 `ZAGENT_PREFERENCES_SOCKET` 绝对路径。父目录由两进程专用的受信系统账号独占，权限 0700。套接字访问权代表信任管理端已核验的身份和管理员判定，不能与员工、渠道、沙箱或其他客户端共享。每次连接仅处理一个请求。没有额外的 HTTP 入口。

- `zagent` 沿用管理端配置，只增加套接字路径。`zagent-preferences` 独立启动，使用自身的 PG 环境连接平台库，仅需读取 oit_bindings 的 agent、ledger、operator、state，oit_agents 的 agent、kind，gov_agents 的 id、owner_id、enabled。
- 仅给读端配置 `ZAGENT_PREFERENCES_DSN`，明确指定[已升级私库](freehand-install.md#受信宿主的本地入口探测)的地址、库名和专用只读身份，仅需读取 freehand_messages 的 ledger、operator_id、agent、memory_version、preferences。无需消息、回执或写权限。读端不安装 Schema，不创建收件器，不启用偏好命令。
- [宿主分区核验](../internal/freehandhost/preferences/read.go)对管理员要求目标为个人 Agent，平台保留的绑定须唯一，解绑后仍可查阅。若私库同一目标有其他归属则返回 409。本人请求独立按当前有效绑定的精确分区查询。最新快照无效时拒绝返回，不取旧版。仅返回 [C 的封闭选项](../adapters/freehand/memory.go)允许的键值。

定向联验使用两个临时 PostgreSQL 集群、空闲回环端口 18737 和只读 OIT_SRC。运行 `python3 -B -m tests.runtime.preferences`。真实管理命令、独立只读宿主、oit-go 登录和绑定，合成写入端通过 Inbox 记住、修改和忘记。独立核对私库记录和管理审计，覆盖未启动、跨人、分区歧义、无效快照及解绑。未验员工写入渠道或模型。

下述隔离环境另建空库 za44access，运行 `PGDATABASE=za44access go test -race -count=1 -run '^TestMemoryAccess$' ./internal/management`。该测试使用真实员工登录和绑定，宿主客户端只核对调用参数并返回合成偏好，未接入私有库。

Web 与 CLI 的联通验收沿用独立只读宿主的环境。按上文构建 web/dist 并安装 Playwright 对应的 Chromium，运行 `python3 -B -m tests.runtime.preferences --clients`。此模式仅运行两端对照，启动标准 zagent、zagent-preferences 和独立 oit-go。员工与本地管理员分别查阅同一项当前偏好，核对员工越界拒绝、忘记后的空版本和读端停止后的 503。按操作编号配对回读管理审计。写入使用合成身份的 Inbox 命令，未接真实员工写入渠道。

#### 员工渠道写入后查阅

按[首次安装的宿主验收条件](freehand-install.md)准备独占空引擎、256 MiB 的全新 za-data-alice 配额卷、断网测试镜像及 ZAGENT_SOCKET、ZAGENT_IMAGE。沿用上面的 Web 构建和 Chromium，使用 OpenSSL 3、具有 [oit-go #269](https://github.com/hansonyu183/oit-go/pull/269) 提交 4b1957c 的只读 OIT_SRC、Go 1.26.6 及上游工作区脚本需要的本地提交与模块缓存。运行 `python3 -B -m tests.runtime.preferences --employee`。此模式只验证一次写入及本人两端回读。

[隔离父进程](../tests/runtime/employee_writer.py)在临时目录从固定上游归档构建 employee，沿用其 workspace.sh 指定的签名渠道和探测版本。仅在该隔离安装启用 PersonalMemory，使用独立临时密钥、真实回环登录和继承的 Unix 连接向已安装的本人 Agent 发送 `/记忆 记住 格式 列表`。核对首发登记、原消息回执和私库最新偏好版本，随后由 Web、CLI 各自登录并按操作编号核对管理审计。管理端不接触消息、员工宿主凭据和私库。此处使用合成账号，未覆盖正式员工界面、冷启动或模型推理。

### 隔离登录复验

在专用本机 PostgreSQL 集群设置 PGUSER、PGPASSWORD。以下端口须空闲。新建三个专用空库，在两个账套分别装入合成数据。仅在该隔离集群执行，测试会变更合成账号状态。

```sh
export PGHOST=127.0.0.1 PGPORT=5494 PGDATABASE=za44person ZA39_PORT=39444
createdb za44person
for ledger in east west; do
  createdb "za44person_$ledger"
  psql -Xq -v ON_ERROR_STOP=1 -d "za44person_$ledger" -f tests/management/ledger.sql
done
```

用相同 PG 环境启动本机 oit-go，指定以下临时配置，保持进程运行到测试结束。

```json
{"listen":"127.0.0.1:39444","ledgers":[
  {"id":"east","driver":"postgres","schema":"isolated","dsn":"dbname=za44person_east"},
  {"id":"west","driver":"postgres","schema":"isolated","dsn":"dbname=za44person_west"}]}
```

```sh
go test -race -count=1 -run '^TestPerson$' -v ./internal/management
psql -XAtc 'SELECT agent,state,kind,enabled FROM oit_bindings JOIN oit_agents USING(agent) JOIN gov_agents ON id=agent ORDER BY agent'
psql -XAtc 'SELECT action,code,count(*) FROM management_operations GROUP BY 1,2 ORDER BY 1,2'
```

2026-12-17，main 968b689、oit-go 10dfd0f、PostgreSQL 18.4。[测试](../internal/management/person_test.go)用随机回环端口登录真实管理处理器，在进程内直接调用解析方法。独立 OIT 会话 API 核对身份后执行绑定。同名 worker 在 east、west 分别得到 alice、bob。预留、独立账号、停用、解绑均为 403。普通用户访问状态和治理列表仍为 403，登录夹带 Agent 为 400。两种管理员可查状态，OIT 员工和配置管理员分别停用后原会话均为 401，本地退出后同样拒绝。独立 SQL 回读 alice 绑定有效但已停用，bob 启用但已解绑，bot 启用且绑定有效、类型为 dedicated。结束后停止临时 oit-go 并清理专用集群。未读取历史或记忆。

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
