# C1 · 三框架运行验收

> 暂缓项目历史实验，仅存档。旧环境、身份和外部服务不构成当前安装或验收要求。

[#36](https://github.com/hansonyu183/zagent/issues/36) 对照 [#29](https://github.com/hansonyu183/zagent/issues/29) 的 P0 出口。2026-12-17，macOS arm64、Go 1.26.6、Python 3.12、Node 26.5.0，Colima Linux arm64 / Docker Engine 29.5.2。使用真实框架和本地回环模拟模型，每次请求固定返回 11 输入、3 输出 token。只验证协议、执行与持久化，无法评估推理质量、供应商计费或硬额度。

## 九项能力

“原”表示原生实测，“补”注明外部机制，“缺”表示本轮尚无可依赖的证据。未验证能力不得用于需该保证的业务。

| 能力 | Microsoft Freehand 0.1.5 | Codex CLI 0.177.1 | Pi 1.10.0 |
|---|---|---|---|
| 启停重启 | 补 A1 管容器，原 CLI 每条指令运行后退出 | 原本地 App Server stdio，补验收端终止并重启进程 | 原离线 CLI 两次独立启停 |
| 会话和消息 | 原 -p 与 --resume，核对 ID 和历史 | 原 thread/start、turn/start、thread/resume，核对原轮次和新请求 | 原 --session 指定 JSONL，核对 ID 和历史 |
| 流式进度 | 原 JSON text、tool_end | 原 item/agentMessage/delta、turn/completed | 原 message_update、tool_execution_end |
| 工具记录和权限 | 原 bash 执行指定脚本，补 A1 断网隔离，缺逐操作批准 | 原 exec_command 结果进入模型请求，只读配置仍能读环境变量 | 原 --tools bash 允许，--no-tools 拒绝注入调用 |
| 中断取消恢复 | 原正常结束后续聊，缺在途取消和业务恢复 | 原进程退出后续线程，缺在途取消和业务恢复 | 原结束后重开文件，缺在途取消和业务恢复 |
| 工作目录与文件 | 补 A1 私卷，原脚本写入 /workspace | 原 cwd 和 pwd 一致，缺跨用户隔离验证 | 原 bash 写入临时工作目录，缺跨用户隔离验证 |
| 异常状态 | 原无效会话非零退出，无模型请求 | 原完成状态，插件探针只启动即退出，缺完整 MCP 握手 | 原禁用时工具报错，进程仍返回 0 |
| 模型用量 | 原 result.usage 累计 28 → 42，补采集时按差额记账 | 原 thread/tokenUsage/updated 累计 28 → 56 | 原 agent_end 按回答统计，首轮 28、续轮 14 |
| 配置指令 | 原 openai-chat、API 地址与外部提示 | 原 config.toml、自定义 Responses 供应商和线程参数 | 原 models.json、local/probe 与 CLI 消息 |

## 操作和独立回读

- **Freehand** 先单独运行 CLI，再用 [A1](../sandbox.md) 的测试管理员经 HTTP 启动两个 1 核、384 MiB、网络 none 的沙箱。验收端通过 docker exec 直送合成指令，管理服务不转发正文。模型要求 bash 运行合成工具 receipt v1。两端先完成首轮，再逐个通过 API 重启。inspect 的启动时间改变并匹配日志，容器 ID 不变，CPU 和内存均非零。各自看不到对方的工具文件，重启后回读本方调用文件只有一行 /workspace。续轮模型请求必须含旧指令、工具回执及旧回答，未再调用工具。原生续接沿用保存的模型地址，尝试换端口失败，故每个沙箱内固定 127.0.0.1:18336。Skills、MCP 可从 CLI 配置，本项只验 bash，未验扩展继承权限。
- **Codex** 在临时 HOME 和 CODEX_HOME 用 plugin marketplace add、plugin add 安装本地 sample 1.0.0，核对安装目录与插件启动写出的标记。模型端校验合成 Bearer，插件 MCP 启动子进程两次均未继承 PROBE_KEY。只读线程的 shell 首次能读到该变量，重启前配置 shell_environment_policy.exclude 后同一命令读不到。仅回传可见性。该过滤只覆盖所测路径，禁止据此向任意扩展开放供应商密钥。第二个进程恢复原线程，模型请求同时含首轮输入、回答及新消息。没有核实任何业务写入，不能据此重放未知结果的操作。
- **Pi** 在独立临时 HOME 用合成 Chat Completions 端点运行。核对原生工具事件、模型收到的回执、跨进程历史和调用文件。另起无工具会话，模型仍请求 bash，第二次请求含 Tool bash not found，文件无新增。未验证第三方扩展安装或密钥隔离，不能把内置工具开关当作扩展沙箱。

**外部缺口**　本项无 OIT 操作，不计入隔离账套、真实 oit-go、独立 API 与验收数据库三方核验。三框架的正式渠道、三级指令合并、审批、工具鉴权、在途任务核账、原生记忆恢复及真实模型矩阵仍待后续阶段。

## 复跑

仓库根目录执行，使用专用 Docker 引擎和空闲镜像标签。宿主需 Python 3.12、上述版本 codex、Node 和 npm。探针仅使用合成配置。Go 默认跳过需外部环境的用例。

```sh
export ZAGENT_SOCKET=/absolute/path/to/docker.sock
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
docker build -t zagent-test:36 tests/frameworks
ZAGENT_FREEHAND=1 go test -count=1 -v ./internal/sandbox -run '^TestFreehand$'
docker image rm zagent-test:36

python3 tests/frameworks/codex_probe.py
tmp=$(mktemp -d)
npm install --prefix "$tmp" --ignore-scripts --no-audit --no-fund @earendil-works/pi-coding-agent@1.10.0
PATH="$tmp/node_modules/.bin:$PATH" python3 tests/frameworks/chat.py pi
rm -rf "$tmp"
```
