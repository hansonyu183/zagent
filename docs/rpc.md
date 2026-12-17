# Codex 与 Pi 单轮运行时

[#49](https://github.com/hansonyu183/zagent/issues/49) 的[适配器](../adapters/rpc/runtime.py)按镜像选择框架。用户 Agent 和独立 Agent 沿用相同的[单轮消息、事件、取消和退出约定](freehand.md#部署与调用)，启动命令为 `python -I /opt/agent-runtime.py`。调用前必须核实身份、启用状态、沙箱归属和当前权限。渠道不能指定框架、模型或原生会话文件。

部署端将无密钥快照写入 /etc/zagent-runtime.json（root 所有、0444）。以下仅为测试示例。shell 取自[治理](governance.md)对 operation:shell:call 的 check，只有 allow 可启动这一带命令执行能力的配置。配置变化隔离原生 HOME，旧会话不能直接续接。快照与沙箱中的文件均不能代替外部授权。

```json
{"model":"probe","gateway":"http://gateway:8080/v1","enterprise":"标注来源。","department":"列明数量。","agent":"用中文回复。","shell":"allow"}
```

Codex 走 Responses，Pi 走 Chat Completions。供应商凭证仅供沙箱外受信网关使用。网关须独立绑定调用方、限定模型与路由、逐请求准入和结算。沙箱可执行代码，不可在其环境、URL、镜像、卷、扩展或指令中放密钥。工具、脚本和扩展访问业务系统仍须在工具侧核权。禁用插件或过滤子进程环境都不能代替隔离。

## #29 单框架协议验收

在独占 Docker 引擎和可运行 initdb、pg_ctl、Go、Python 3 的非 root 宿主执行。每个框架使用独立 internal 网络，仅连接测试网关。容器丢弃全部 capabilities，禁止提权，使用 UID 10001 与独立 /workspace 卷。Codex 的内层 bwrap 在该环境无法创建命名空间，执行轮次使用 externalSandbox（restricted），文件与网络隔离由外层容器实施。不得在宿主直接启动。验收结束回收容器、卷、网络和临时数据库。

```sh
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:$framework" adapters/rpc
done
python3 -B -m tests.rpc.acceptance
docker image rm za49:pi za49:codex
```

[自动验收](../tests/rpc/acceptance.py)使用真实框架、管理服务、PostgreSQL 和 zagent-quota，合成独立 Agent、测试凭证和[脚本模型](../tests/rpc/gateway.py)。2026-12-17 在 macOS arm64、Colima Linux arm64、Docker 29.5.2 上验证 Pi 1.10.0 和 Codex CLI 0.177.1。验收端只把准入决定发回测试网关。FD 3 读回凭证并比对，命令检查工作目录、身份、环境标记和 Docker socket，验收端检查标准输出和日志。每次允许请求按脚本固定 14 Token 结算，首轮与续轮合计 3 次、33 输入、9 输出，治理回读 42 Token、84 微元。框架累计用量仅作核对，美元费用未知。此处未用真实供应商推理或账单。

| [九项能力](research/frameworks.md) | 验收路径与限制 |
|---|---|
| 启停重启 | Docker 重启后重新启动 Codex App Server 或 Pi RPC |
| 会话与消息 | Codex thread/start、thread/resume，Pi get_state、--session。网关核对历史中的首轮输入、工具结果和回复 |
| 流式进度 | 读取 text 增量，长命令完成前收到 model_call、tool_start |
| 工具与权限 | 脚本命令写一次回执。模板改为 confirm 后网关拒绝请求，文件不追加。未验证在途撤权或逐命令审批 |
| 中断取消恢复 | 并发轮拒绝。SIGINT 转 turn/interrupt 或 abort，检查长命令退出，重启续接原 ID。恢复会话不能判断业务操作是否成功 |
| 目录与文件 | 宿主独立读取 /workspace 文件。未做渠道间隔离联验 |
| 异常状态 | 拒绝消息指定模型、未知 UUID、配置变更前会话及网关拒绝的请求 |
| 模型用量 | Codex thread/tokenUsage/updated、Pi get_session_stats，核对前述合成用量 |
| 配置与扩展 | 网关核对企业、部门、Agent 顺序。Pi 仅启用 bash，禁用扩展和 MCP，项目扩展未写入标记。Codex 关闭 plugins，插件与子进程环境探针见 C1，未验证受管扩展分发 |

## 两类 Agent 的受控出口和工具联验

[定向程序](../tests/rpc/linked.py)复用 [#73 的双角色绑定、隔离环境及工具服务](freehand.md)。先按该节准备 ZAGENT_SOCKET、TEST_LAN_IP、只读 oit-go 和空引擎。为两个框架镜像增加同一份[工具客户端](../adapters/freehand/tool.py)。仅需运行下列命令。

```sh
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:$framework" adapters/rpc
  printf 'FROM za49:%s\nCOPY --chmod=0444 tool.py /opt/tool.py\n' "$framework" |
    docker build -f - -t "za49:linked-$framework" adapters/freehand
done
python3 -B -m tests.rpc.linked
docker image rm za49:linked-pi za49:linked-codex za49:pi za49:codex
```

使用 [#42](runtime.md) 的 none 网络和回环 CONNECT。适配器为 HTTPS 网关设置 HTTPS_PROXY，Pi 使用 Node 的环境代理和系统信任库，Codex 读取容器 CA 文件。测试只在一次性容器内信任临时服务端证书，验证 IP 和 TLS。每个沙箱只放行自己的测试网关端口，宿主为其启动 toolhost -sandbox。正式部署需独立核实网关身份及证书。

**真实控制链**。2026-12-17，Linux arm64、Docker 29.5.2、Pi 1.10.0、Codex CLI 0.177.1。真实 oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20 仅在合成账套验证绑定。用户 Agent 和独立 Agent 分别在两个框架中执行 receipt。四组都在首轮通过宿主验签，撤销 #38 授权后原会话再次调用返回 403，工具历史按身份回读一次成功、一次拒绝。直连和跨目标 CONNECT 均失败。

| 每个角色的出口审计 | 放行阶段 | 改 offline 后 |
|---|---|---|
| Pi | 4 次 CONNECT 成功 | 1 次 403，原生轮次失败 |
| Codex | 6 次 CONNECT 成功，其中两次请求模型目录，网关返回 501 | 实测 2 次 403。原生客户端会重连，验收端查到拒绝后发送 SIGINT，回读 cancelled 和退出码 130 |

**模拟推理**。每组 4 次合成回答，经 #41 逐请求预留和结算，治理回读 56 Token、测试费率 112 微元、无在途预留。目录查询不计推理。断网后测试网关未收到新请求。未访问付费模型，无供应商账单。

## #49 双角色配置与原生回读

两个框架仅接受本文示例中的六个快照字段。镜像决定框架，模型取自 #41 的当前选项，shell 仍须独立核权。专属设置由适配器固定。额外字段（包括 Freehand 的 native）在启动前拒绝，不能据此声明管理员设置已生效。

| 框架 | 运行时在发消息前核对的原生返回值 | 需在实际推理请求中核对 |
|---|---|---|
| Codex CLI 0.177.1 | thread/start 或 thread/resume 的 model、modelProvider=assigned、approvalPolicy=never、sandbox.type=workspaceWrite、networkAccess=false | Responses 的 model 和 developer 消息中的三级指令。线程设置与上文 turn/start 的 externalSandbox 分属两个阶段 |
| Pi 1.10.0 | get_state 的 model.id、provider=assigned、api=openai-completions、baseUrl | Chat Completions 的 model、system 消息中的三级指令及工具列表仅含 bash |

**安装阶段的宿主调用**。复用[安装回执](freehand-install.md)中的 configuration 事件。只允许受信宿主在封闭准入期间加载，消息和渠道不能传入启动参数。

1. 宿主执行 `python3 -I adapters/rpc/runtime.py --validate "$model" "$gateway"`，标准输入只给快照。校验六项字段、治理模型和受信 HTTPS 网关，成功返回 valid=true、loaded=false 及下文探测所用摘要。HTTP 示例仅用于隔离测试。
2. 安装方核实不可变镜像、目标和只读快照后，在容器执行 `python -I /opt/agent-runtime.py --load`。与单轮共用互斥锁和原生启动路径。Codex 创建临时线程，Pi 读取 get_state，不发送 turn/start 或 prompt。成功回执含 valid=true、loaded=true、framework、frameworkVersion、model、digest。版本取自同一环境的 CLI。两个协议均没有完整指令回显，指令仍由请求侧验收。
3. 宿主须逐项比对预期值，摘要本身不能区分框架。错误退出或缺项一律拒绝。由下述安装路径登记，单独调用加载命令不会写入 appliedVersion。未登记或状态未知不得按冷态处理。

在上节专用引擎和合成账套环境执行[定向验收](../tests/rpc/configuration.py)，无需外部网关。保留本机 18737 端口，使用只读 ../oit-go 或 OIT_SRC。

```sh
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:cfg-$framework" adapters/rpc
done
python3 -B -m tests.rpc.configuration
docker image rm za49:cfg-pi za49:cfg-codex
```

- **安装加载实测**。2026-12-17，oit-go ce56d94，两个框架各覆盖用户和独立 Agent。拒绝 shell 禁用及网关不符的快照，合法快照的校验、原生加载与只读探测摘要一致，未产生 JSONL 历史。另换回环配置执行下述单轮测试。
- **实测**。oit-go d323679、隔离 PostgreSQL、管理 CLI 及真实框架。经 [#82 公共指令入口](governance.md#freehand-管理配置40)写入并回读三级指令。两类绑定分别在两个框架中按 Agent 回读治理模型，按企业、部门、Agent 顺序检查实际请求。同配置续接原会话成功。仅换模型（gpt-5.4 → gpt-5.2）和仅换部门指令分别拒绝原会话，新会话使用新值。四组的两次旧会话和一次未知字段拒绝均未向回环端发送推理请求。
- **合成与模拟**。测试复用单框架验收的 shell 模板，仅在临时账套配置。验收端将管理端回读的合成指令和模型装入快照。容器使用 none 网络，回环端只返回模拟文本，未执行工具。模型名称仅用作测试标识，未验证供应商可用性、计费或管理员自动发布。

取消、异常退出与派生进程的宿主观测见[轮次退出与发布排空](runtime-drain.md)。

## 同框架跨沙箱隔离（#49）

沿用上节两张 cfg 镜像，在删除镜像前单独运行 [`python3 -B -m tests.rpc.isolation`](../tests/rpc/isolation.py)。2026-12-17，Docker 29.5.2、PostgreSQL 18.4、oit-go e9ef748。复用 #84 的管理绑定，alice 为用户 Agent（worker），独立 Agent bot 使用专属账号 manager，本例另建合成负责人 bob。仅 alice 和 bot 启动沙箱。验收端核对归属、选模和 shell 准入，每对容器使用相同模型标识 gpt-5.4、相同三级测试指令及完全相同的快照。容器网络为 none，推理仅由各自回环端模拟。

| 真实框架 | 双向提交对方首轮返回的会话 ID | 两边均被拒后用各自原 ID 续接 |
|---|---|---|
| Codex CLI 0.177.1 | 两次仅返回 failed，推理 POST 为零 | 两次成功 |
| Pi 1.10.0 | 两次仅返回 failed，推理 POST 为零 | 两次成功 |

拒绝时标准输出及错误流均无对方历史标记。四次续接的实际请求都含本方首轮标记及续接消息，均无对方标记和被拒消息。验收端以容器默认用户写入并回读 `/workspace/owner` 和各自专属文件，同名文件各自保留本方内容，均看不到对方专属文件。仅验证独立容器可写层与原生线程，未验证渠道路由、业务恢复、审批或真实供应商。

## 受信本地收件（#49）

沿用 [#109 的私有 Inbox 和签名 Receiver](freehand.md#本地单轮接收40供-46-准备) 及同一持久库。宿主在核实镜像、配置、shell 准入和目标后，把 `rpc.Command(socket, containerID)` 赋给 `Inbox.Command`。由[执行入口](../adapters/rpc/command.go)按认证 Agent 复核当前沙箱归属、运行状态及固定容器 ID，直接经标准输入交付。仅支持已运行目标，不安装或唤醒。身份、来源和模型授权仍由受信宿主及网关逐次核实。换框架不得清库重投或把另一框架的会话当成可续接会话。

在独占引擎设置 ZAGENT_SOCKET 及 `DOCKER_HOST=unix://$ZAGENT_SOCKET`，OIT_SRC 指向干净的 oit-go afb98ec，TMPDIR 指向可执行的私有短路径，预留回环端口 18737。运行[签名收件验收](../tests/rpc/inbox.py)。

```sh
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:inbox-$framework" adapters/rpc
done
python3 -B -m tests.rpc.inbox
docker image rm za49:inbox-pi za49:inbox-codex
```

2026-12-17，Docker 29.5.2、PostgreSQL 18.4、Go 1.26.6。个人用户 Agent，真实 oit-go Prepare、签发、本人绑定与验签，合成账套及来源许可。Codex CLI 0.177.1、Pi 1.10.0 各用独立断网容器与回环模拟推理。

- 两框架均在执行前从库中读到未决登记，此时同键重试返回 ErrUnknown。首轮完成后重启容器并重新启动接收进程，重投原消息未触发推理。业务入口续聊的实际模型请求含原输入和回复。每轮跨入口重试、按原 ID 回读，解绑后拒绝旧证明。
- 逐框架对照渠道与收件库的身份、两个 ID 和指纹，各两条登记、两条回复、一个原生会话，回环端各收到两次请求。只验证本人纯文本本地路径。未验外部渠道传输、独立 Agent 派单、Inbox 取消或跨框架切换。

## 本人沙箱冷启动与 AB 来源复核（#49）

沿用上节隔离环境，改用空闲回环端口 39495 和两个独立测试标签。执行[联验程序](../tests/rpc/ab.py)，复用 [#69 的真实核权进程](../internal/oit/reference.go) 和 [#109 的签名交付夹具](../tests/freehand/ab.py)。

```sh
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:ab-$framework" adapters/rpc
done
python3 -B -m tests.rpc.ab
docker image rm za49:ab-pi za49:ab-codex
```

2026-12-17 在上述版本、oit-go afb98ec 和主线 6eb223d 实测。每个框架独占一次性 PostgreSQL 实例和新建未启动的断网容器。临时平台只有合成本人 buyer，组合 #113 的 shell 测试模板和 #69 的 reader 测试模板。每次交付检查 shell 准入。模型标识和指令来自测试快照，推理为容器内回环模拟。未执行业务工具或修改业务数据。

- 宿主将 Receiver.CheckABReference 接到 oit.CheckABReference。真实签发、验签、本人解析及逐单核权，登记后才进入执行回调。夹具已独立核实目标为 created。首轮用 sandbox.OwnedID 核对固定目标，检查 rpc.Command 尚不可执行，调用 sandbox.Wake 后重新取得命令。热态续聊未改变启动时间。该路径只验证独占目标的本地调度，不能把命令不可用推断为冷态，也不替代 Freehand 专属安装探测或渠道唤醒证明。
- Codex 与 Pi 各收到有序 AB-2、AB-1 和同会话续聊。回环端检查引用顺序及原回答。两入口同键重试后各两次推理、两条回复、一个原生会话。渠道与收件库按身份、消息 ID、引用及指纹独立比对。
- 首次允许、改为需确认、恢复允许、限制制单人四阶段，各框架执行次数依次为 2、0、0、0。第二张单据失权时拒绝整组重试、原回复与后续回复回读，预签但尚未交付的另一条消息同样拒绝，收件库未新增登记。独立 API 返回 404，账套 SQL 确认原单及角色仍在。

## RPC 只读探测与签名唤醒联验（#49）

受信宿主核实本人、当前许可、部署镜像和固定容器 ID 后调用 [rpc.Probe](../adapters/rpc/probe.go)。期望摘要取自受信配置，沿用单轮适配器隔离原生 HOME 的算法，即 Python `json.dumps(config, sort_keys=True)` 的 UTF-8 字节的 SHA-256 小写十六进制。不得以沙箱自报的摘要作为期望值。

- 先检查错误。归属或 ID 不符、状态查询失败、启动代次改变等均不可用。仅明确的 created 或 exited 返回冷态。探测不启动或续期。
- running 时执行 `python -I /opt/agent-runtime.py --probe`。检查框架可执行文件、已有运行锁和快照，复核启动时间。运行中但锁忙、命令失败或摘要不符时等待，禁止按冷态唤醒。探测不创建原生会话，不预留执行机会，也不证明推理或渠道服务可用。
- [独立验收](../tests/rpc/probe.py)沿用本人收件的独占引擎环境。两框架均验证 created、正常运行、锁忙、exited、错误目标和摘要不匹配，核对探测前后工作区文件未变化。无需渠道或模型。

```sh
for framework in pi codex; do
  docker build --build-arg FRAMEWORK="$framework" -t "za49:dispatch-$framework" adapters/rpc
done
python3 -B -m tests.rpc.probe
docker image rm za49:dispatch-pi za49:dispatch-codex
```

**临时组合证据**。2026-12-17，主线 1933c98 加本次 C 探测、[D #67 固定候选](https://github.com/hansonyu183/zagent/commit/937b2e60e0dad0ca022435605dd562901c098602) 和 [oit-go ce56d94](https://github.com/hansonyu183/oit-go/commit/ce56d94584e000f95d5ad8e362d2a841edd99f96)。复用 D 的 channel.py 文本场景、Channel.Dispatch、管理 Presence 验签、local.Host.Probe 和签名 Receiver。仅在临时树将 Freehand 专属状态及执行接线换成 RPC。沿用本人绑定锁、shell 策略、独占目标、sandbox.Wake 和唤醒后复探。未把该接线或 D 草稿合入主线。

| 实际路径 | Codex CLI 0.177.1 与 Pi 1.10.0 各自结果 |
|---|---|
| 聊天冷发，完成后丢失首个确认 | probe → status → wake → probe → deliver → read |
| 业务页热续聊 | probe → deliver → read |
| 两次跨入口原键重试 | 各 probe → read，无额外交付或唤醒 |

临时 PostgreSQL 18.4、Docker 29.5.2、Go 1.26.6 竞态检测。合成员工身份 trial/worker → alice，真实登录、签发及逐用途验签。另核正式向量，跨用途、错误受众、附带目标、过期和篡改均拒绝。各框架渠道与 Inbox 独立 SQL 核对身份、消息和会话 ID、指纹一致，两次 attempted、两条回复、一个原生会话，调度为活动。容器断网，回环模拟端各收到两次推理请求。此为进程内组合，未验正式 RPC 安装登记、并发换容器、跨进程渠道传输或生产客户端。

## 受信宿主安装与唤醒

沿用[管理配置](governance.md#freehand-管理配置40)与[首次安装](freehand-install.md#新建-agent-的首次安装)。[管理服务](management.md)仍须设置 ZAGENT_SOCKET 和 ZAGENT_IMAGE 以初始化沙箱表并回读目标。管理服务与受信宿主使用同一 ZAGENT_RPC_GATEWAY（HTTPS）。宿主设置 ZAGENT_SOCKET 和对应的 ZAGENT_CODEX_IMAGE、ZAGENT_PI_IMAGE，值为本机不可变镜像 ID。Freehand 仍用原部署变量。下面以 Codex 为例，Pi 替换框架名及镜像变量。

```sh
f=codex
docker build --build-arg FRAMEWORK="$f" -t "za49:base-$f" adapters/rpc
docker build -f internal/sandbox/rpc.Dockerfile --build-arg BASE="za49:base-$f" --build-arg FRAMEWORK="$f" -t "za49:install-$f" internal/sandbox
export ZAGENT_CODEX_IMAGE=$(docker image inspect -f '{{.Id}}' "za49:install-$f")
```

在已有模型、身份和 shell 授权的目标上以 framework 操作提交 `{"agent":"alice","framework":"codex","native":{},"expectedVersion":0}`。准备全新配额卷后执行 `go run ./cmd/zagent-first-install -agent alice -disk 256 -version 1`，参数按实际目标、容量和版本填写。只读配置卷内为 runtime.json。切换框架会使原安装失效，禁止直接用另一框架接管原工作区。

宿主直接复用 [LocalStatus、Wake](../internal/freehandhost/status.go) 与 [Inbox.Command](../internal/freehandhost/command.go)。本人入口仅接受已认证身份，独立 Agent 不走本人唤醒。调用方仍须逐条核权。治理解析时核实 shell 现权，调度锁内核实登记、镜像及状态，命令绑定容器及启动代次。缺失或未知返回不可用。启动后网关及工具仍须独立准入。

[定向验收](../tests/rpc/installed.py)只用专用引擎。按上方先构建安装镜像，再从仓库根运行下列命令。每次准备全新的 alice、bot 256 MiB 配额卷，卷根属主 10001:10001。设定 OIT_SRC、ZAGENT_SOCKET，预留本机 18737。测试镜像内置临时 TLS 回环端，只用于模拟推理。

```sh
docker build -f tests/runtime/host.Dockerfile --build-arg BASE="za49:install-$f" -t "za49:host-$f" .
ZAGENT_IMAGE=$(docker image inspect -f '{{.Id}}' "za49:host-$f") python3 -B -m tests.rpc.installed "$f"
```

2026-12-17，Docker 29.5.2、隔离 PostgreSQL 和 oit-go ce56d94 合成账套。Codex 0.177.1 和 Pi 1.10.0 各覆盖用户和独立 Agent。首次安装后核对治理回读、安装表及加载表，断网回环完成冷发和同一启动代次热续聊。用户未安装时拒绝探测和唤醒，撤销 shell 后保持停止。独立 Agent 换到相同摘要的另一框架后版本递增、旧安装不可用。未执行跨框架业务交接。

## 正式安装后的 OIT 本人交付（#49 与 #46 隔离联验）

2026-12-17，基于 239e2f8 和本次验收改动，在独立临时树组合 [D #67 c0c91da](https://github.com/hansonyu183/zagent/commit/c0c91da7cd3f19459489f59b790d99c6c42d9e96)。[首次安装夹具](../tests/runtime/first_install.py)允许用 `ZA49_TEST_FRAMEWORK` 选择测试框架，显式参数优先，默认 Freehand。沿用上节环境和镜像。每次运行前准备全新的 alice 配额卷。两个渠道脚本仅在组合树可用。

```sh
f=codex            # codex 或 pi
scenario=channel   # channel 或 channel_hot
ZA49_TEST_FRAMEWORK="$f" ZAGENT_IMAGE=$(docker image inspect -f '{{.Id}}' "za49:host-$f") \
  python3 -B -m "tests.management.$scenario"
```

- [channel](https://github.com/hansonyu183/zagent/blob/c0c91da/tests/management/channel.py) 使用 oit-go a3693f0。真实登录、本人绑定和正式安装加载后停止沙箱。Channel.Dispatch 走上文签名唤醒表内四条路径。管理 Presence 仅接收 status 或 wake 及对应证明。复探后签名交付，丢失首个确认后按原 ID 回读。业务页热续聊成功。两次跨入口重试均只读。各框架渠道与 Inbox 的身份、消息 ID、会话 ID 和指纹对应，两次模型调用、两条回复、一个原生会话。
- [channel_hot](https://github.com/hansonyu183/zagent/blob/c0c91da/tests/management/channel_hot.py) 使用 oit-go ce56d94。在管理进程退出且端口关闭后，聊天进程直达已安装宿主，持久化后断连。新业务页进程以原键回读原回复。各框架只有一次模型调用，沙箱 ID 和启动时间不变。
- 两项均直接使用主线 local.Host.Probe 和 freehandhost.Command，无 RPC 专用宿主替换。冷唤醒在进程内组合，停管理热直达使用测试匿名管道。合成账套和临时签名密钥，推理为断网 TLS 回环。未验证正式客户端、生产传输、跨进程冷唤醒、业务执行或崩溃恢复。

## 待联验

- 生产网关、真实供应商、已有工作区的跨框架迁移仍待验证。
- #46 仍需正式 OIT 客户端和渠道传输验收。个人微信、企业微信的身份、直达、唤醒与去重尚未联验。结果未知时只按原 ID 对账，原生线程续接不能证明业务完成。
- #51 四种组合及撤回见[固定组合联验](../tests/rpc/collaboration.md)。受信宿主在提交登记后用 TaskRuns 运行任务，按任务 UUID、执行方、批次和轮次中断。调用方负责准入和回送前复核。真实员工意图、渠道和 OIT 业务读写未验。

## 历史协作的跨进程投递（#49）

[disclosure.New](../internal/freehandhost/disclosure/mailbox.go) 供同一受信执行宿主的不同进程调用。业务方负责真实签批、任务准入和固定原请求。两个进程都必须能核实原授权及被请求方的来源。沙箱不持有连接，不相互读取。仅支持已绑定本人用户 Agent 作为接收方。

1. 在独立的私有 PostgreSQL 库安装 `disclosure.Schema`。该库复用 Inbox，须与平台库和员工收件库物理分库。不要把协作回执接到员工会话、历史同步或个人记忆入口。
2. 两端注入相同的 `HistoryRelease`。Source 使用被请求方受信历史读端，接入 #155 后统一使用 ForHistory()，即使未配置偏好也要排除控制回执。Approved 在传入的事务内调用 #122 的 collaboration.Approved，逐项比较原任务、双方、审批展示和指定轮次。Field 只提取本次获批字段，不得返回整段回复或模型归纳。审批锁不跨外部核权和推理。
3. 生产方用 `Stage(ctx, route)` 登记原审批 UUID、任务、双方、原消息与会话及字段摘要。提交后生产进程可以退出。相同请求不可改投。登记结果不明时用原请求核对，禁止改 ID。交接表不写原文，私有收件表保留本次独立会话的框架回执。
4. 消费方用 `Ready(ctx)` 找未领取 ID，按宿主现有任务准入调用 `Deliver(ctx, id)`。Ready 仅作发现，撤批后未领取的记录仍可列出，不表示允许自动轮询重试。宿主重取原字段并比对摘要，Inbox 先持久去重，取得已安装命令后再核权才执行。每次审批独立会话。按原 ID 调 `Receipt(ctx, id)` 仅返回完成、取消或错误，不回传模型回复。断连或执行结果不明留原记录对账，不自动重投，不证明业务回滚。
5. 三库之间没有分布式事务。最后一次核权与框架实际读取之间仍有时间窗口。此入口不承担已在执行的任务中断、撤销既成披露、跨机器恢复或调度器接线。

用 `python3 -B -m tests.rpc.disclosure` 定向复验。脚本在临时树组合当前 HEAD 与 D #122 bbba4b1，三个临时数据库。真实调度登记、Ask、Decide、Approved、Revoke 和本人绑定查询，合成人员、原始记录、AB 权限及框架协议。生产进程退出后，两个独立消费者只产生一次限定颜色输入。另一次模拟执行读取后无终态，重启再查仍未知，无第二次输入。同请求字段变化和撤批均拒投，来源失权后不可回读。独立核对执行日志与收件 SQL。#140 的真实签发、Freehand 和 Pi 回环证据沿用此前分段结果，本轮没有连跑真实渠道和框架。未安装常驻服务。

### 签批后跨进程交付到已安装的请求方

沿用上方专用引擎和 `za49:host-$f` 测试镜像。每轮只准备 requester 的空白 256 MiB 配额卷（属主 10001:10001），令 DOCKER_HOST 为 `unix://$ZAGENT_SOCKET`，OIT_SRC 指向含 225a0a4 的只读 oit-go 检出。对 codex、pi 分别运行 `python3 -B -m tests.rpc.disclosure --installed "$f"`。仅临时组合 #122 bbba4b1 和 #263 测试签发器，另建合成账套库。

合成员工按 Review 展示签批，ApplySignedIntent 验签后 Stage。生产者退出后，独立进程通过 Ready 和 Deliver 冷启首次安装的请求方。回环端核对唯一业务输入为批准的颜色（Codex 0.177.1 另有原生 user 环境块，逐字核对固定内容及日期格式），检查原文标记未进入请求。再次停机后，另起进程按原 ID 回读和重投，核对容器仍停止、启动代次不变，审批和收件 SQL 仅对应一条有原生会话的完成记录。来源轮次、AB 现权和推理为合成，未验证真实员工渠道、供应商或跨机投递。
