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

- [firstsend.Receiver](../adapters/freehand/firstsend/receiver.go) 只接收签名渠道消息，字段为 messageId、conversationId、entry、text。只允许 chat 或 business 文本。受信宿主核验来源、当前权限、签名和消息指纹。使用 channel_messages 隔离消息与原生会话。旧业务上下文和证明不能续用。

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

```sh
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
docker build -t za40:linked adapters/freehand
python3 -B -m tests.freehand.linked
docker image rm za40:linked
```

- 首轮通过 /skill-test 选取 Skill，网关核对工具读取的 SKILL.md 正文后指示执行其配套脚本。原生会话首轮调用 receipt，宿主验签成功。撤销工具授权后主命令、pre_bash Hook、Skill 配套脚本、普通脚本、stdio MCP 和启动嵌套 CLI 的父脚本共六次 403，工具历史回读一次成功和六次拒绝。扩展尝试改模型、冒用身份均被拒，子进程环境未见合成模型密钥。嵌套 CLI 本身仅实测指定其他模型失败，退出后由父脚本发起工具请求。
- 逐请求核对 zagent-quota 的唯一模型和私有 FD 3。变更治理模型后旧快照请求被拒，调低请求上限后返回 quota exhausted，撤销密钥后返回 denied，两次均未交付密钥。沙箱直连与跨 Agent 网关 CONNECT 均失败。回读本 Agent 目标地址摘要对应 32 次建连成功（含应用层拒绝），改 offline 后新增一次 403，网关未收到请求。
- **模拟推理**。每个测试网关固定服务一个 Agent，通过端口白名单隔离。两轮合计 5 个脚本回答、55 输入和 15 输出。此时治理回读 18 次预留，含 13 次选错模型且结算零 Token，合计 70 Token、测试费率下 140 微元，美元费用未知。无真实供应商推理或账单。

### 管理配置到运行时的边界（#40）

[管理 Web 和 CLI](governance.md#freehand-管理配置40) 已支持三级指令和按 Agent 保存 Freehand 专属配置。#82 在两个隔离目标核实用户 Agent 版本 4、独立 Agent 版本 2 的原生加载，未发模型请求。[受信宿主](freehand-install.md) 已验证两类 Agent 首次安装及停机更新。#110 核对独立 Agent 更新后工作区保留、版本 2 生效和版本 3 加载失败时拒绝放行。用户 Agent 的停机更新及新旧会话边界见上文 `ZA40_UPDATE=1`。在线排空与跨渠道恢复仍未验证。

```sh
docker build -t za40:config adapters/freehand
python3 -B -m tests.freehand.configuration
docker image rm za40:config
```

- **合成输入与模拟**。验收端直接安装快照，指令及输出上限由测试提供，容器内模拟推理响应。只证明快照消费，不覆盖自动分发、逐请求准入或计费。

### 加载回执定向验收

在专用引擎运行[固定摘要向量和加载验收](../tests/freehand/load.py)。Freehand 0.1.5 实测宿主校验与原生加载摘要一致。仅保留有效安装文件、让原生指令不可读时，加载确认失败。元数据混入、模型或网关不符、凭证型 URL 和非法专属字段均拒绝。重排同一快照后真实 CLI 会话续接成功，推理为回环模拟。这组用例仅验证加载回执，发布与登记见上节。

```sh
docker build -t za40:load adapters/freehand
python3 -B -m tests.freehand.load
docker image rm za40:load
```

### 原生插件和子代理入口核查

**验收结论（2026-12-17）**：Freehand 0.1.5 未找到原生插件加载或子代理委派入口。子代理不开放。原生插件受限，工具撤权、审计、模型限制和身份继承仍未验证。[#40](https://github.com/hansonyu183/zagent/issues/40) 保持开放，受限标注不豁免 [#29](https://github.com/hansonyu183/zagent/issues/29) 的验收要求。上游提供插件入口后，需在目标镜像中复验。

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
