# Freehand 沙箱运行时

[#40](https://github.com/hansonyu183/zagent/issues/40) 在 [C1](research/frameworks.md) 基础上提供[运行入口](../adapters/freehand/runtime.py)。面向单个已授权的 Agent，每次启动处理一条消息。用户 Agent 与独立 Agent 共用入口，不能从消息指定身份。调用方负责核实渠道、绑定、启用状态及目标容器。管理服务只作配置和审计，不能中转以下报文。

## 部署与调用

构建下述镜像。镜像用 UID 10001 运行，保留 /workspace 私卷，预留 [A2](tools.md) 的 /opt/zagent 工具目录。按 [A1](sandbox.md) 管理启停。受信部署端将无密钥快照安装到容器 /etc/zagent-freehand.json，root 所有，0444。以下为隔离测试网络的示例。

```json
{
  "model": "probe",
  "gateway": "http://gateway:8080/v1",
  "enterprise": "标注来源。",
  "department": "列明数量。",
  "agent": "用中文回复。",
  "native": {"max_output_tokens": 256, "bash_timeout_s": 30}
}
```

- 快照使用[治理](governance.md)已选定的模型。网关为 OpenAI Chat Completions 兼容地址。独立网关须在沙箱外绑定调用方、限制路由与模型、逐请求准入并结算。运行时只传固定占位值，禁止在 URL、指令、Hooks、MCP 或沙箱中配置供应商密钥。平台计费依据独立记录。
- 适配器按企业、部门、Agent 顺序写原生 AGENTS.md，管理专用 HOME 下的 .freehand/config.json。native 还可传 reasoning_effort、hooks、mcp_servers，示例见[验收程序](../tests/freehand/acceptance.py)。Skills 放 /workspace/.freehand/skills/名称/SKILL.md。指令、Hook、会话文件与沙箱内日志均不能充当授权依据。
- 渠道直连沙箱内的 `python -I /opt/freehand-runtime.py`。stdin 一行 JSON，例如 `{"message":"统计数量"}`。续接增加 session，取自首个 session 事件的完整 ID。每个沙箱同时只接受一轮。配置变化时拒绝沿用老会话，等待重新核权和上下文处理。
- stdout 为当前用户的私有 JSON 行，含 session、model_call、tool_start、tool_end、text 增量及 completed 最终回复。stderr 为操作日志，正常完成含模型及会话累计用量。按会话取差额，未知美元费用返回 null。不要把正文或原生轨迹送入管理日志。当前轮取消时由可信调用端向该轮适配进程发送 SIGINT，等 cancelled 和退出码 130。失败为 failed 和退出码 1，核实在途副作用后再决定是否续办。
- 升级先停止旧容器，保留私卷和配置备份，以固定新版镜像挂原卷并重新提供快照。用 session 续接并核对结果，不能同时运行两个版本。验证失败暂停并恢复升级前卷及镜像。此处只演练同一 Agent 保卷换镜像，未改变 A1 的容器或网络契约。

## 本地单轮接收（#40，供 #46 准备）

[Inbox](../adapters/freehand/inbox.go) 只供 Agent 受信宿主进程内调用。宿主在独立私有 PostgreSQL 库安装或升级 Schema，所有调用共享同一持久库，换版保留记录。不得把库交给沙箱或管理服务。Current 每次按 deliver 或 read 核实当前身份、绑定、目标启用、策略和相关来源权限（含续接历史或回读结果），缺少证明时拒绝。Command 只按已核定的 Agent 定位上述单轮入口。

- [firstsend.Receiver](../adapters/freehand/firstsend/receiver.go) 供受信宿主接收 [oit-go 消息证明 v1](https://github.com/hansonyu183/oit-go/blob/afb98ecafd196ab84483df399cad1191408ff92a/docs/message-proof.md)。单独预置消息专用 Ed25519 公钥 MessageKey，无默认值。DeliverPrepared 接收原始五字段 JSON 与 deliver 证明，核对两项 ID、首次入口和原文指纹。Read 只收两项 ID 和 read 证明。两者每次都在 Inbox 副本内绑定本次用途及 ID，按已验账套、操作员调用 ResolveSelf 并独立调用宿主 CheckSource。缺少核验即拒绝，消息证明不能替代审批。
- 按[宿主验收](freehand-install.md)准备独占引擎、断网回环镜像、空白 256 MiB 的 za-data-alice 卷、可用的本机 18737 端口及只读 OIT_SRC（干净的 afb98ec），运行 [`python3 -B -m tests.freehand.firstsend`](../tests/freehand/firstsend.py)。通过测试 overlay 调用真实 prepareText 和 signMessage，使用合成员工目录、临时会话和密钥。通过 ResolveSelf 和 freehandhost.Command 定位本人已安装沙箱，核对冷启动首发、热续聊、双入口重试每轮一次模型调用及原 ID 回读。来源许可和回环推理为模拟，未验渠道唤醒证明或完整渠道。另用新卷设置 `ZA40_UPDATE=1` 运行同一命令，验证停机更新后原回复可读、旧会话不可续接和新会话采用新指令。与下述应付撤权用例分开运行。
- Deliver 支持 chat 或 business 文本，可附同账套 AB 的 context.document、有序 context.selection 或应付明细 context.filters，三者互斥。多选按原顺序保留 1 至 50 个不同的正 32 位整数 ID 及单号，单条选择也使用多选指纹。拒绝其他上下文和 replyTo。认证账套、操作员和 messageId 唯一，登记时固定目标、conversationId、AB 原引用或应付筛选标记及包含上下文的上游指纹。提交后才启动。已完成的同一交付返回成功，异内容或目标、会话冲突返回 ErrConflict。Read 按原消息及会话回读回复，原生 ID 留在宿主与沙箱间。
- context.filters 只接受本人账套的 ds_012、供应商编号 supplier 和计划付款日上限 due_through。仅传递筛选范围，不执行查询或授予工具权限。私有收件表以指纹绑定完整条件，只记录 payable_filters 标记。交付、重试及按原 ID 回读时，若本轮或之前的会话轮次含此标记，Inbox.CheckPayables 必须按本人当前身份复核非导出访问。受信宿主使用 `firstsend.PayableCheck` 将 B 的核权函数接到该回调，绑定只取自本次已认证 Scope。仅核权返回 nil 时继续。缺少函数时保留空回调，由 Inbox 拒绝。
- 以上述个人沙箱条件运行 `python3 -B -m tests.freehand.firstsend --payable`。测试 overlay 在合成账套执行上游 payableStore 与 ViewFixedReport 的非导出检查，读取器为 nil。撤销 ebm_rep.pay 后验证原消息和后续回复均不可回读。此用例未运行正式来源进程。接入 [#69 的 b7db826](https://github.com/hansonyu183/zagent/blob/b7db8269d303c6f2eff2c89b243bfa552eecf9cd/internal/oit/reference.go) 时由受信宿主注入 `Inbox.CheckPayables = firstsend.PayableCheck(oit.CheckPayables)`。收件代码独立编译，真实来源联验另需对应客户端和私有服务。未验页面勾选、供应商存在或结果行可见性。
- 受信宿主将 Receiver.CheckABReference 绑定到 [#69 的 oit.CheckABReference](https://github.com/hansonyu183/zagent/blob/b7db8269d303c6f2eff2c89b243bfa552eecf9cd/internal/oit/reference.go)。此回调承担 #69 所述 AB 来源复核，CheckSource 继续负责其他来源和策略，不重复查询 AB。登记事务内、重试及按 ID 回读时，逐张复核该轮与此前原生会话引用的单据。上游签发时核对 ID 与单号，B 按原单号逐项核权。任一项缺核权、需确认或不可见均拒绝整组，不返回部分回复。仅把定位字段作为上下文交给 Freehand。
- 从 main e620714 纯文本库升级时，停用旧收件进程，在私有库一次执行完整的 `freehand.Schema`，成功后才启用新版本。可重复执行。保留原登记、指纹、会话和回执，ab_number、ab_selection 为空，payable_filters 为假。旧记录统一以 turn 0 表示升级前历史，不推断先后或关联来源。新登记的 turn 为空，原生轮次取得终态回执后从 1 开始编号。本人偏好命令沿用上一轮编号，尚无原生轮次时记 0。宿主热态探测同步检查这四列。缺列时探测、登记和回读均失败，不启动执行。用 `python3 -B -m tests.freehand.inbox --upgrade` 在临时 PostgreSQL 库验证纯文本库升级及重复执行，无需镜像。
- 在临时集成树固定 #69 的 a3b6430，使用下述 za40:local 断网镜像、只读 OIT_SRC afb98ec 和空闲回环端口 39495，执行 [`python3 -B -m tests.freehand.ab`](../tests/freehand/ab.py)。overlay 在 B 的实际权限检查点启动独立 Receiver 进程，复用合成账套、真实来源服务和 Freehand，推理为回环模拟。选中 AB-2、AB-1 后仅 AB-2 仍可见时，原回复和后续纯文本回复均须拒绝。此项单独验收来源边界，不覆盖安装与外部渠道。
- 可选的 Inbox.Observe 只在实际执行时同步通知受信宿主，按本次身份范围、messageId 和 conversationId 区分。运行中逐条传递 model_call、tool_start、tool_end 和 text 增量。进程成功退出且回复入库后才发 completed 和原生会话累计 usage。未知费用保留 null。增量是私有内容，不能进入管理日志或代替最终回执。重复投递和 Read 不回放事件，通知不持久化。
- 未决记录阻止同会话新轮次。ErrUnknown 只用原 ID 对账，不换号或自动重发。没有记录也不证明未接收。尚无未决裁定与业务回读，不能据此恢复业务操作。
- 专用引擎构建 `docker build -t za40:local adapters/freehand` 后执行 [`python3 -B -m tests.freehand.inbox`](../tests/freehand/inbox.py)。真实 Freehand 0.1.5、独立 PostgreSQL、合成身份与回环模拟推理。未开放网络接收、未接外部证明或真实来源复核，未完成 #46 联验。

## 受信宿主校验与原生加载回执（#40）

宿主发布对象为 `agentId/framework/version/digest/snapshot`。只将 `snapshot` 安装为上面的 JSON 文件，其中 `agent` 是指令。目标标识、框架选择、发布版本和预期摘要留在宿主。D 持久化、审计并管理 desiredVersion，A 核对目标并管理安装及 installedVersion。以下是 C 的两个独立入口。

1. D/A 在宿主复用同版[适配器](../adapters/freehand/runtime.py)的 `--validate`。按 #41 取得当前模型，从受信部署配置取得 HTTPS 网关，作为两个独立实参传入，禁止从待校验快照提取实参。stdin 只接收快照。成功返回 `type=configuration, valid=true, loaded=false, digest`，无需安装 Freehand。
2. A 安装后在同一目标容器执行 `--load`，与消息轮次共用锁。适配器生成原生设置，通过 Freehand 的 `session.new_config`、`context_block`、Hooks 和 MCP 解析入口核对新会话配置与指令。无需发消息、执行扩展或调用模型。成功返回 `type=configuration, valid=true, loaded=true, frameworkVersion, model, digest`。这是本次原生加载结果，不代表在途会话已切换。
3. 仅当受信宿主确认目标与框架一致、发布版本仍为当前 desiredVersion 且等于 installedVersion、预期摘要与加载摘要一致、框架版本和治理模型匹配，且本次加载进程退出 0、回执 valid 和 loaded 均为 true，D 才可记 appliedVersion。拒绝过期结果。校验或加载失败退出非零，缺失或异常回执均不能确认。禁止使用沙箱文件、消息或历史日志单独确认。

```sh
python3 -I adapters/freehand/runtime.py --validate "$MODEL" "$GATEWAY" < snapshot.json
# 在已核对的容器内
python -I /opt/freehand-runtime.py --load
```

字段和摘要以 `snapshot()` 为唯一实现。沿用 #77 会话 revision，对解析后的快照递归排序对象键，按 Python `json.dumps(config, sort_keys=True)` 的默认 ASCII 转义和分隔符取 UTF-8 字节，计算小写十六进制 SHA-256。重复键拒绝。相同内容的 JSON 排版、键序或宿主版本变化不改变会话。字段缺省与显式空对象属于不同内容。

当前发布面沿用示例的网关根地址或 /v1，不接收用户信息、查询串或片段。HTTP 仅供既有隔离实验直接注入。三级指令合并后不能超出原生 40000 字符上限。Hooks 使用命令字符串数组，MCP 使用本地 stdio 命令及可选参数数组。发布端仍须保证自由文本和命令无密钥，结构校验无法识别任意文本中的秘密。

取消、异常退出与派生进程的宿主观测见[轮次退出与发布排空](runtime-drain.md)。

## 接入受控出口和授权工具

按 [#42](runtime.md) 在 Linux 镜像提供 /usr/local/bin/zagent-bridge，启动宿主 zagent-runtime -egress。每个 Agent 保持独立网络命名空间、none 网络和私卷。正式网关使用 HTTPS，治理模板只允许目标主机与端口，确保沙箱信任其证书。适配器为原生进程设置 HTTPS_PROXY=http://127.0.0.1:3128，关闭自动请求重试、流重试和无限等待重连。代理只支持 CONNECT，普通 HTTP 配置仅用于独立实验网络。授权按建连时判断，存量连接不会被切断，模型仍须逐请求准入。

宿主按 [#38](tools.md) 部署并授权工具，在已核验的容器上用相同的数据库、目录与引擎配置运行下列命令，每个沙箱一个进程，容器重启后重新连接。

```sh
toolhost -sandbox "$AGENT" python -I /opt/tool.py serve
```

[工具客户端](../adapters/freehand/tool.py)通过 Linux 抽象 Unix 套接字连接该沙箱的标准流。Freehand、脚本和扩展都能调用，同一沙箱内没有额外身份隔离。调用者读取单行 JSON，检查 code 和退出码。断连或结果未知须先核实，沙箱内回显不能替代工具服务审计和独立验签。

```sh
printf '%s\n' '{"Action":"call","Tool":"receipt","Input":"sample"}' | python -I /opt/tool.py
```

## #29 自动化验收

在仓库根目录用独立 Linux Docker 引擎。测试为单个 Agent 创建一次性 internal 网络，只连接测试模型或专用网关，未发布端口。此组历史用例单独验证协议。下节联验使用 #42 的 none 网络和受控出口。2026-12-17 实测 macOS arm64、Colima Linux arm64、Docker 29.5.2、Python 3.12、Go 1.26.6、PostgreSQL 18.4。

```sh
docker build --build-arg FREEHAND_VERSION=0.1.4 -t za40:prior adapters/freehand
docker build -t za40:current adapters/freehand
python3 -B tests/freehand/acceptance.py
```

**真实框架，模拟模型**。0.1.4 上执行 /skill-test，网关核对指令顺序及输出限制。升级到 0.1.5 并重启后原会话回执一次，累计 33 输入、9 输出，与网关三次记录及模拟 0.003 美元相符。检查 Skill 文件、脚本、stdio MCP、pre_bash Hook 和嵌套 CLI 路径，网关分别拒绝改模型和伪造身份，扩展环境未见合成密钥。另测消息指定模型、会话前缀、并发轮次、旧快照拒绝。运行长命令时先读到进度，再取消并检查进程及文件，重启后在原会话收到中断记录，未重跑命令。

**本地真实模型**。使用 [Qwen2.5-0.5B-Instruct Q4_K_M](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/tree/9217f5db79a29953eb74d5343926648285ec7e67) 的 qwen2.5-0.5b-instruct-q4_k_m.gguf（文件可读权限 0444，程序校验 SHA256），llama.cpp build 13368。需非 root 用户和可用的 initdb、pg_ctl。验收创建临时 PostgreSQL 私有 socket 和管理服务，通过 zagentctl 配置独立 Agent，按 zagent-quota 预留的模型运行，私管道只交付测试凭证。模型回答 HELLO，逐项对照 llama.cpp /metrics 后结算。一次实测 877 输入、3 输出，测试费率 2 微元/Token，治理回读 1 次、880 Token、1,760 微元，再预留被拒。输入数量可随原生上下文变化。此为验收端编排的单请求，未证明生产网关会拦截所有旁路请求。

```sh
python3 -B tests/freehand/acceptance.py --local "$GGUF"
```

**外部供应商未通过**。可选 `python3 -B tests/freehand/acceptance.py --live`，QWEN_KEY_FILE 指向受控宿主的 Token Plan 密钥文件。仅独立测试网关接入外网，最多转发一次合成请求给 qwen3.6-flash。实测返回 HTTP 403 AccessDenied.Unpurchased，未取得云端用量与账单。清理本次专用标签用 `docker image rm za40:prior za40:current`。

### 两类 Agent 联验（#38、#41、#42）

在专用空 Docker 引擎上执行[联验程序](../tests/freehand/linked.py)。非 root 宿主准备 Go、OpenSSL 3、PostgreSQL 工具、Python 3.12+ 和只读的 ../oit-go（可指定 OIT_SRC）。保留本机 18737 端口。TEST_LAN_IP 取宿主私网 IPv4，两个临时 TLS 测试端点使用随机端口，只接受来自该地址的连接。使用一次性证书、密钥和合成账套，勿在共享主机运行。

```sh
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
docker build -t za40:linked adapters/freehand
python3 -B -m tests.freehand.linked
docker image rm za40:linked
```

**真实控制链**。2026-12-17，macOS arm64、Docker 29.5.2 Linux arm64、Freehand 0.1.5，oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20。复用 #41 的隔离登录和绑定验证，独立 Agent 拒绝负责人会话，数据库回读两条 active 绑定。两类 Agent 各自通过管理 API 创建、唤醒，启动前复制桥程序。后续数字按单个 Agent 统计。

- 首轮通过 /skill-test 选取 Skill，网关核对工具读取的 SKILL.md 正文后指示执行其配套脚本。原生会话首轮调用 receipt，宿主验签成功。撤销工具授权后主命令、pre_bash Hook、Skill 配套脚本、普通脚本、stdio MCP 和启动嵌套 CLI 的父脚本共六次 403，工具历史回读一次成功和六次拒绝。扩展尝试改模型、冒用身份均被拒，子进程环境未见合成模型密钥。嵌套 CLI 本身仅实测指定其他模型失败，退出后由父脚本发起工具请求。
- 逐请求核对 zagent-quota 的唯一模型和私有 FD 3。变更治理模型后旧快照请求被拒，调低请求上限后返回 quota exhausted，撤销密钥后返回 denied，两次均未交付密钥。沙箱直连与跨 Agent 网关 CONNECT 均失败。回读本 Agent 目标地址摘要对应 32 次建连成功（含应用层拒绝），改 offline 后新增一次 403，网关未收到请求。
- **模拟推理**。每个测试网关固定服务一个 Agent，通过端口白名单隔离。两轮合计 5 个脚本回答、55 输入和 15 输出。此时治理回读 18 次预留，含 13 次选错模型且结算零 Token，合计 70 Token、测试费率下 140 微元，美元费用未知。无真实供应商推理或账单。
- **本组范围**。未覆盖生产网关身份认证和供应商对账、[原生插件与真正子代理](#原生插件和子代理入口核查)、管理配置发布或 #46 渠道。嵌套 CLI 只证明同一沙箱的进程路径。此次 OIT 只验会话绑定，不涉及业务读写或长期授权。

### 管理配置到运行时的边界（#40）

[管理 Web 和 CLI](governance.md#freehand-管理配置40) 已支持三级指令和按 Agent 保存 Freehand 专属配置。#82 在两个隔离目标核实用户 Agent 版本 4、独立 Agent 版本 2 的原生加载，未发模型请求。[受信宿主](freehand-install.md) 已验证两类 Agent 首次安装及停机更新。#110 核对独立 Agent 更新后工作区保留、版本 2 生效和版本 3 加载失败时拒绝放行。用户 Agent 的停机更新及新旧会话边界见上文 `ZA40_UPDATE=1`。在线排空与跨渠道恢复仍未验证。

沿用上节的隔离引擎、合成账套和宿主依赖，无需 TEST_LAN_IP。执行[配置验收](../tests/freehand/configuration.py)时容器仅有回环网络。

```sh
docker build -t za40:config adapters/freehand
python3 -B -m tests.freehand.configuration
docker image rm za40:config
```

- **实际执行**。Freehand 0.1.5，oit-go `d323679`。两个绑定启用后，管理员用 zagentctl 分别选模和换模。验收端按 Agent 回读 `govern models` 填入快照。检查四次实际发出的请求，模型分别从 `probe-alice`、`probe-bot` 变为 `new-alice`、`new-bot`，企业、部门和 Agent 指令依次出现，未混入另一组指令。专属设置映射到请求的 `max_tokens`，用户 Agent 为 256 → 257，独立 Agent 为 512 → 513。仅改部门指令后，两者均拒绝续接旧会话，均拒绝用 `native.model` 覆盖治理选择。
- **合成输入与模拟**。验收端直接安装快照，指令及输出上限由测试提供，容器内模拟推理响应。只证明快照消费，不覆盖自动分发、逐请求准入或计费。

### 加载回执定向验收

在专用引擎运行[固定摘要向量和加载验收](../tests/freehand/load.py)。Freehand 0.1.5 实测宿主校验与原生加载摘要一致。仅保留有效安装文件、让原生指令不可读时，加载确认失败。元数据混入、模型或网关不符、凭证型 URL 和非法专属字段均拒绝。重排同一快照后真实 CLI 会话续接成功，推理为回环模拟。这组用例仅验证加载回执，发布与登记见上节。

```sh
docker build -t za40:load adapters/freehand
python3 -B -m tests.freehand.load
docker image rm za40:load
```

### 原生插件和子代理入口核查

**验收结论（2026-12-17）**：Freehand 0.1.5 未找到原生插件加载或子代理委派入口。两项均为受限场景，工具撤权、审计、模型限制和身份继承仍未验证。[#40](https://github.com/hansonyu183/zagent/issues/40) 保持开放，受限标注不豁免 [#29](https://github.com/hansonyu183/zagent/issues/29) 的验收要求。上游提供入口后，需在目标镜像中复验。

**上游源码复核**（[#117](https://github.com/hansonyu183/zagent/pull/117)）：截至复核时，[PyPI 最新发行版](https://pypi.org/project/freehand-ai/0.1.5/) 为 0.1.5。上游 main 在 `f0e2395` 的 [工具注册](https://github.com/microsoft/FreeHand/blob/f0e2395f46d07c3b55b51c285fd200db9df9979c/src/freehand/runtime/agent.py#L307-L330) 仅包含 `bash`，[ACP 分派](https://github.com/microsoft/FreeHand/blob/f0e2395f46d07c3b55b51c285fd200db9df9979c/src/freehand/acp.py#L285-L313) 仅支持初始化、会话创建、加载、提示和取消。此次只核对源码，未运行上游 main。

**发行包实测**（[#75](https://github.com/hansonyu183/zagent/pull/75)）：在[仓库镜像](../adapters/freehand/Dockerfile)内核对 freehand-ai 0.1.5、Python 3.12.16、Linux arm64。下表及复核命令仅针对该发行包，源码路径相对于镜像内的 `freehand/` 包目录。

| 核查点 | 实测与源码依据 |
|---|---|
| 插件发现与加载 | 发行包仅注册 `freehand.cli:main`。CLI、内置斜杠命令、用户配置和 46 个 Python 文件中均未找到原生插件注册或加载接口。`usercommands.available` 发现内置命令、命令文件和 Skill。`hooks.EVENTS` 列出四个生命周期事件。MCP 有独立入口。以上均不算原生插件。 |
| 子代理创建与执行 | `runtime/agent.py` 的 `Agent.tools` 调用 `tool_specs`，实测只有 `bash`。`Agent.run_turn` 第 1835–1838 行只分派该工具，其他名称返回 unknown tool。无父任务派发、子代理独立执行和结果回收路径。 |
| 容易误判的入口 | `session.fork` 复制会话并沿用工作目录。`session.auto_title` 和 `suggestions.py` 创建临时 Agent 生成标题或输入建议，遇到工具调用不采纳结果。它们不承接用户委派的任务。#73 的嵌套 CLI 也不计入子代理证据。 |
| ACP | `acp.py` 第 286–303 行实现初始化、会话创建、加载、提示和取消。实测 ACP v1 初始化成功，两个探测名 `plugin/list`、`agent/spawn` 均返回 -32601。探测名仅用于反例，结论同时依据完整分派代码。 |

在专用引擎按下列命令复核，无需模型、登录或业务服务。`cli.first_message` 会把未知首词作为用户消息，勿用猜测的子命令触发会话。

```sh
docker build -t za40:native adapters/freehand
probe_freehand_native() {
  docker run --rm -i --network none --cap-drop ALL --security-opt no-new-privileges za40:native "$@"
}
probe_freehand_native freehand --help
probe_freehand_native python -I - <<'PY'
from importlib.metadata import distribution
from pathlib import Path
from freehand import hooks, session, ui
from freehand.runtime import agent

pkg = distribution("freehand-ai")
root = Path(session.__file__).parent
print(pkg.version, list(pkg.entry_points), len(list(root.rglob("*.py"))))
print(list(ui.COMMANDS), session.USER_SETTINGS, hooks.EVENTS)
print([tool["name"] for tool in agent.tool_specs()])
PY
probe_freehand_native freehand acp <<'JSON'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"method":"plugin/list","params":{}}
{"jsonrpc":"2.0","id":3,"method":"agent/spawn","params":{}}
JSON
docker image rm za40:native
```

### 本人偏好记忆（#44 草稿）

在受信 Freehand 宿主停机升级私有库 `freehand.Schema` 后，为本人入口设置 `Receiver.Inbox.PersonalMemory = true`。沿用 `firstsend.Receiver.DeliverPrepared` 和 `Read` 的签名、ResolveSelf、现权与原 ID，所有收件进程须统一版本。当前未启用外部渠道。[宿主热态探测](freehand-install.md#受信宿主的本地入口探测)核对升级结果，不改变本人偏好开关。管理服务和沙箱均不持有记忆库连接。

本人在无附件 chat 中用 `/记忆 记住 格式 表格` 新建，`/记忆` 查看，`/记忆 表` 搜索，`/记忆 修改 格式 列表` 更新，`/记忆 忘记 格式` 删除。格式、语言、详略和顺序仅接受[指定值](../adapters/freehand/memory.go)。不采集自由文本、业务资料、工具输出或模型自述。命令在原登记事务内本地回执，保留此前来源范围，不生成原生轮次。变更按本人账套、操作员和 Agent 保存版本快照，并发争用同版最多提交一次。忘记从当前快照移除，原消息和变更历史保留，回读仍须复核现权。

新会话首轮在宿主登记时读取当前偏好，随后由 Freehand 沿用原生上下文。记忆版本改变后旧会话续接返回 ErrMemoryChanged，需要另开会话。已进入执行的请求不追溯取消。模型继续由治理配置指定。运行 `python3 -B -m tests.freehand.memory` 使用真实断网 Freehand 0.1.5、临时 PostgreSQL 和合成身份及授权，独立读取 SQL 与 deepseek-chat 回环请求。未调用供应商，未验管理员读取、自动归纳和恢复。

扩展选型依据（2026-12-17，发行包静态核对）。Freehand 0.1.5 通过 Bash 调用 MCP stdio（2025-06-18），同一用户能直接读写本地文件。[mcp-memory-service 13.4.0](https://pypi.org/project/mcp-memory-service/13.4.0/) 支持本地 sqlite_vec，需新增 Python 依赖和向量扩展，stdio 没有远程 OAuth 范围。[参考服务 2.2.3](https://www.npmjs.com/package/@modelcontextprotocol/server-memory/v/2.2.3) 需要 Node 24 以上，读写整份 JSONL 图。每 Agent 分库可隔离文件，二者均缺少对本人逐次验签及原来源撤权的强制检查。采用私有宿主存储，未安装第三方服务或同步资料。

### 原消息回执对账（#46、#67）

设置 OIT_SRC 指向含 [oit-go #269](https://github.com/hansonyu183/oit-go/pull/269) 的本地仓库，执行 `python3 -B -m tests.channel.reconcile`。在临时归档里按 4b1957c 的工作区配方装入当前渠道适配器，使用隔离 PostgreSQL、真实 Dispatch 和签名 Receiver。员工目录、绑定、探测与推理为合成。触发器保存实际回复但让外层更新报告零行，核对当次签名回读、业务页转聊天重试只执行一次、无终态仍未决，并按两库原 ID 比对。

仅覆盖同一员工共享首发映射的两个入口。#269 固定版 4b1957c 的 Dispatch 对已标记 attempted 的记录只回读。映射缺失或尚未标记时仍可能发起交付，不能用于只读恢复扫描。该版本缺少只按本人和原键、消息及会话 ID 查已有记录的接口。不据此恢复在线发布、重发或清除未决。

### 员工渠道构建（#46）

在本仓库根目录设置 OIT_SRC 指向含 [oit-go #269 的 6bc849f](https://github.com/hansonyu183/oit-go/blob/6bc849f/docs/channel-dispatch.md) 的本地仓库，使用 Go 1.26.6 运行 [`adapters/channel/build.sh "$OUT"`](../adapters/channel/build.sh)，OUT 为受信宿主上的新目录。只读导出固定的 oit-go 源码，在临时 Go 工作区直接编译当前 ZAgent 检出。员工宿主保留 #149 的私库检查及 #170 的启动周期检查。不要用旧测试配方替换 probe.go。仅在命令成功后使用输出。

- `channel.sql` 仅用于初始化独立空渠道库。`inbox.sql` 来自当前 freehand.Schema，沿用停机备份和升级约束。禁止清空原映射、收件或未决记录。构建不连接数据库或安装服务。
- 按[员工终端契约](https://github.com/hansonyu183/oit-go/blob/6bc849f/docs/employee-desk.md)由受信启动方运行 `"$OUT/oit-desk" -employee "$OUT/employee" -config "$LEDGER" -employee-host "$HOST" -record "$RECORD"`。私有配置的 PresenceBinary 使用输出目录下 zagent-presence 的绝对路径。按[管理宿主约定](management.md)单独配置本人状态与唤醒套接字。禁止将管理凭据、原件目录或密钥挂入沙箱。
- 该版本的 Input 和 Reconcile 不携带 [#171 采购办理](aa-current.md)的首份登录原件或执行键。业务引用和“发送”均不能代替原件或员工决定。未接入同次登录及专用工具管道时不得开放采购办理。

### 员工终端双入口与原件恢复（#46）

按[用户安装验收](freehand-install.md)准备独占引擎、空白 256 MiB 的 za-data-alice 卷、断网回环 host 镜像和空闲的 127.0.0.1:18737。OIT_SRC 指向上节固定版本的干净检出。运行 `python3 -B -m tests.channel.desk`。使用上述构建入口和独立私库，使用合成账套、临时密钥与真实员工登录。终端驱动只输入员工按键。管理进程仅持状态唤醒公钥，员工进程不接收管理员凭据。

以业务文本首次交办，冷启动后从聊天入口在同一会话续聊。再次启动 oit-desk 和 employee，重新登录并用首份原件执行 -resume。对照终端回复、渠道库原键和两个 ID、收件库、Freehand transcript 和管理审计。预期两轮回复、一次 status 与一次 wake。推理由本地回环模拟。本项只验终端两个文本入口，未覆盖浏览器选取、单据和筛选的外部核权进程或跨系统恢复。-resume 沿用 Dispatch，不能用于只读扫描。

### 只读对账已完成的终端交办（#46）

沿用上节环境。执行 `python3 -B -m tests.channel.desk --reconcile`，只运行此分支。终端和员工宿主均从该提交构建。先交付一条业务文本取得真实回执。随后每次重启终端、本人重新登录，以 `-reconcile` 从私有原件取得请求键，输入原消息 ID 和会话 ID。只读路径不提交或展示原文，不使用 `-resume`。

热态须返回原完成回复，原生会话不变。停下同一沙箱后应提示尚未就绪，不披露回复或启动沙箱。逐次比较原件、两库的消息 ID 与 PostgreSQL 行版本、容器状态和启动时间，并核对没有管理状态或唤醒调用。未就绪保留原件，不据此补投、清除未决或放行业务。

### 登记期间重启（#46、#170）

用相同前置单独执行 `python3 -B -m tests.channel.desk --restart`。一轮真实终端交付完成后，在一次性私库用表锁暂停下一轮登记，确认签名交付已等待写入，再重启同一容器并释放表锁。旧入口不能在新启动周期执行。两份原件分别使用 -reconcile 核对，前一回复仍可读，后一条保持未决。核对私库、原生会话和管理审计。此项不证明在线发布已排空或业务操作已回滚。

### 员工本人入口（#44）

受信的 **同进程** OIT 渠道宿主在安装后配置 [channel.Freehand](../adapters/channel/freehand.go)，替代自行拼装接收器。沿用 #145 的 Channel.Manage 处理 status/wake。仅在负责 Freehand 本人入口的部署显式打开 PersonalMemory，零值关闭。启动前完成上述私有库升级并配套 #149 热态检查。公钥来自独立受信配置，CheckEntry 和 CheckSource 均由部署方提供，不能从报文或测试常量推导。AB 和应付核权沿用宿主私有套接字。下面的类型来自 oit-go 的 httpapi 包及其内部 firstsend 和 identity 包。

```go
host := channel.Freehand[firstsend.Message, ChannelReceipt]{
    Platform: platform, Inbox: private, MessageKey: messagePublicKey,
    PersonalMemory: true, CheckEntry: checkEntry, CheckSource: checkSource,
}
c.Probe = func(ctx context.Context, a identity.Actor) (AgentEntry, error) {
    return host.Probe(ctx, string(a.Ledger), string(a.Operator))
}
```

每次 Dispatch 用当前员工探测，只有核实休眠才返回空入口。交付使用原签名消息。成功或 Freehand 返回 ErrUnknown 时，渠道适配器分别返回空状态或 unknown，由 Dispatch 复核现权并另签一次 read。明确拒绝、冲突和取消原样返回。回读仍未知时保留未决，不推断未接收或业务已完成。重试保持原键。ErrMemoryChanged 需要新会话，渠道已标记 attempted 的旧请求只能按原 ID 对账。员工终端与宿主的私有连接见上文，管理端不接收正文。按[用户安装验收](freehand-install.md)准备独立引擎、空 za-data-alice 卷、回环 host 镜像及 OIT_SRC，运行 `python3 -B -m tests.freehand.employee`。只在临时归档内运行 oit-go ae86e70 的真实 Dispatch，使用合成员工、策略和模拟推理。

**历史消费**。#89 的 read_delta 对首轮完整原生文本核准，带偏好的输入与签名正文不同。不得去前缀猜原文、扩大许可或把本地命令回执当作原生轮次。枚举会话须限定 native_session 非空。#89 取副本及再次归纳、#143 交接均应将已有可信 Inbox 的 `inbox.ForHistory()` 副本传入消费入口，保留原 Current 和来源核权。逐条回查会话首轮版本，拒绝无首轮、过时版本及控制回执，含失效来源的摘要不可继续投喂。原 Inbox 仍用于本人的签名回读。上述两个草稿仍需在组合时采用该入口，原先直接传 Inbox 不提供版本保护。
