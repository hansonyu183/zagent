# 轮次退出与发布排空（#40）

**三框架都不能凭轮次退出确认整个目标排空。** [InstallPaused](../internal/governance/publication.go) 要求调用者已取得覆盖提交的独占准入。下面是 C 侧对这个前提的反例，未实现在线发布。

## 隔离证据

2026-12-17，Linux arm64、Docker 29.5.2。每例使用独立容器，先记下容器主进程和回环服务，再启动真实适配器与原生框架。宿主通过 Docker top 确认前台工具运行，向适配器 PID 发送信号，等待该次 exec 退出。复取轮次锁，Freehand 另测加载，随后等 0.5 秒再次从宿主取样。表内为扣除启动基线后的活进程数，排除僵尸。零只表示该次取样未观察到残留。

| 框架 | 普通工具取消 SIGINT | 仅结束适配器 SIGKILL | 嵌套执行及派生后 SIGINT |
|---|---|---|---|
| Freehand 0.1.5 | 0 | 2，原生 CLI 和前台工具 | 1，独立派生进程 |
| Codex CLI 0.177.1 | 0 | 0 | 1，独立派生进程 |
| Pi 1.10.0 | 0 | 0 | 1，独立派生进程 |

- 六次取消都收到 cancelled 和退出码 130，三次强制结束均为 137。九次均能重新取得适配器锁。最后逐一停止测试容器，宿主 inspect 回读 Running=false、Pid=0 后删除。
- 嵌套例中，外层工具在轮次内直接运行同框架原生 CLI。回环端收到带独立标记的请求，内层正常结束。工具随后派生独立进程并进入前台等待。外层取消后前台等待消失，派生进程仍存活。这里没有使用框架子代理。
- Freehand 的三次在途加载都被拒绝，适配器退出后宿主三次加载均成功，包括仍有残留的两次。嵌套例中，残留进程随后以同一沙箱用户自行执行 `--load`，得到与宿主调用相同的 JSON。沙箱内文件仅用于反例比对。

## 可交给 A/D 的边界

1. **准入必须早于启动。** 可信宿主决定是否允许目标上的新执行，放行与计入在途不能留出并发空隙。已放行但尚未启动的轮次也要覆盖。普通轮次、唤醒、续办和其他宿主 exec 都可能产生工作。Freehand 的 `.freehand/runtime.lock` 和 RPC 的 `.runtime.lock` 各自只串行化经过该入口的调用。原生 CLI、工具及派生进程可以不经过入口。
2. **执行范围须覆盖派生进程。** 单次 exec 退出、父子 PID 树、进程组取消或一次进程快照都不足以排除后续执行。需要宿主能控制并确认包含全部后代的执行范围已清空，且准入持续关闭。此次只独立确认了旧容器实例停止。停止不能直接替代在线排空，[现有安装器](../internal/sandbox/install.go)要求运行中的目标，重启后须重新核对实例。
3. **加载是受控例外。** 复用 [A 的受信安装顺序](freehand-install.md)。只有受信宿主针对已核实目标发起的指定加载进程及其直接输出可用于核验，不能凭参数、UID、文件或回执内容识别调用来源。加载成功只说明该次原生配置核验成功。准入须保持至事务结果确认，异常或未知时保持暂停。本实验未调用安装器或登记 appliedVersion。
4. **消息状态单独核实。** 停机、暂停、HTTP 错误和断连无法判定消息是否持久登记。换版须保留去重与未决记录。#67 的接收、原 ID 对账与恢复语义仍待实现，本实验不判定消息可重投或业务已完成。

## 复验

仅使用专用 Docker 引擎、非 root 宿主、Go、Python 3 和 PostgreSQL 工具。[定向程序](../tests/frameworks/drain.py)复用临时治理环境与既有 shell 测试模板。容器使用 none 网络、UID 10001、无 capabilities、禁止提权。回环模拟只下发合成工具命令和文本，未访问供应商。进程名称、等待时长、测试标记均不作为生产排空条件。

```sh
docker build -t za40:drain-freehand adapters/freehand
for f in codex pi; do
  docker build --build-arg FRAMEWORK="$f" -t "za40:drain-$f" adapters/rpc
done
python3 -B -m tests.frameworks.drain
docker image rm za40:drain-freehand za40:drain-codex za40:drain-pi
```
