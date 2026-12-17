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

## 待联验

- 两类 Agent 由验收端按框架分别部署。生产网关、真实供应商和管理员统一框架选择仍待验证。
- #46 仍需可信直达接收、执行前持久去重、渠道会话与原生会话映射、按消息查结果及逐渠道唤醒验证。当前锁仅串行化单沙箱执行，结果未知应先核实业务来源，禁止盲目重投。
- #51 四种协作组合、批准后限定披露、未批拒绝和任务审批记录独立回读待联验。未进行 OIT 业务读写。
