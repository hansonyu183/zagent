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

## #29 自动化验收

在仓库根目录用独立 Linux Docker 引擎。测试为单个 Agent 创建一次性 internal 网络，只连接测试模型或专用网关，未发布端口。A1 默认 none 不能访问该网关，接入受控网络待 #42。测试未改 A1 网络。2026-12-17 实测 macOS arm64、Colima Linux arm64、Docker 29.5.2、Python 3.12、Go 1.26.6、PostgreSQL 18.4。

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

**仍开放**。未确认该版本有独立原生插件和子代理入口，嵌套 CLI 不计为通过。两类身份的正式渠道联验、A2 授权工具与外部网关的逐请求审计和密钥隔离仍待联验。无 OIT 业务，未计入真实账套、API 或数据库业务验收。
