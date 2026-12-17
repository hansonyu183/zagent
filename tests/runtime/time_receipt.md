# #53 定时收货任务的受信宿主接法

基于 #130、#131。仅在隔离的 [临时组合](time_receipt.py) 加入 #122 的 3c0ff5d 和既有 collaboration 门禁。普通调度构建仍拒绝登记任务。参见[定时领取](../../docs/scheduler.md)和[接线样本](../../internal/taskclient/testdata/receipt.go)。

1. 宿主为 Queue 提供事务内 RegisterTime，调用 PlanTask 固定 taskclient.Resource、账套、操作员和单号。已有空 UUID 的批次不能改用新事件补跑。重启测试中，提交前明确断连按原调度退避。恢复后使用原批次的最新受信领取。
2. 将同库 Queue、Directory、进程共享的 TaskRuns、专用于任务回送的持久私库 Returns（freehand.Schema）交给 [taskclient.Client](../../internal/taskclient/receipt.go)。Tool 仅构造以宿主指定 Agent 为参数的 oit-tools 命令。另启私有 oit-tools -ab-reference，凭证仅在工具侧。业务调用与来源复核应分开观测，后者也会按号读，不能把一次工具执行解释为一次 HTTP GET。
3. 调用 Run(ctx, agent, batch.ID, batch.Attempt)。不从沙箱接收身份、目标、执行键或许可，不预先替客户端 submit。客户端用 TimeClaim 回查目标，仅提交成功者经 Directory.RunTask 请求固定工具，校验实际行来源，复核本人、原引用与轮次，回送到本人 Agent 私有 Inbox。原任务 UUID 与批次 ID 确定同一回执键。调度只收键，不收业务内容。
4. 正常成功报 done，回执丢失报 unknown。已有提交引用只对账，checking 成功报 verified。没有可核对的终态回执时保留未决，按调度协议报 unresolved，不推断 absent 或自动重投。明确拒绝时停止。客户端不负责领取、重启探活或队列状态上报。

在独占空引擎按 [host.Dockerfile](host.Dockerfile) 从 Freehand 安装镜像构建 za53:host，按 [volume.sh](volume.sh) 准备 buyer 的空白 256 MiB 卷及 Agent 写权限。设置 ZAGENT_SOCKET 和对应 DOCKER_HOST，OIT_SRC 指向干净的 oit-go 7c31386，仓库根运行 `python3 -B -m tests.runtime.time_receipt`。

隔离 PostgreSQL、合成人员和单据，实际安装 Freehand、调用 oit-go 与受信工具。回环模型仅断言固定目标 east / AB-1 的 11.25 进入回送输入，任务正文故意写另一目标。报告 unknown 模拟上报丢失，旧轮被拒，第 2 轮只对账。独立 SQL 检查任务、批次、提交引用和一条本地原生回执。未验证外部员工收件、真实模型、跨进程重启恢复时间或独立业务 API 与账务 SQL，这些不计入本次通过范围。
