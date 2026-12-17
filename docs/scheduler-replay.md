# #55 容量与故障恢复重放

按 [#18](https://github.com/hansonyu183/zagent/issues/18) 和 [#29](https://github.com/hansonyu183/zagent/issues/29) 准备额定、单 Agent 限额与超额排队样本。前置 #47、#52 已关闭。额定调度与四项故障已有实测，业务端到端指标尚未齐备，#55 保持开放。

## 重放

使用一次性空白 Docker 引擎。按 [#47](scheduler.md#29-自动验收) 设置 ZAGENT_SOCKET，导入已校验的 Alpine minirootfs 为 za47:alpine。需要本机 Go、已缓存的项目依赖、Python 3、PostgreSQL 服务端与客户端。以普通用户从仓库根目录运行，输出重定向到新的报告文件。

```sh
LC_ALL=C GOPROXY=off ZAGENT_IMAGE=za47:alpine python3 -B tests/scheduler/replay.py > replay.json
```

复用隔离管理夹具和 #47 验收入口。私有 PostgreSQL 仅开放临时目录内的 Unix 套接字，管理服务监听随机回环端口。创建一个合成负责人和十个仅分配调度权限的独立 Agent，各有独立的禁网沙箱。宿主通过 zagent-scheduler -control 创建计划，调度进程轮询、唤醒并运行[合成客户端](../tests/scheduler/load.sh)。客户端通过标准流领取及完成任务，按批次 ID 写本地账本。控制器用空文件同步各阶段，无计算密集负载。结束后清理测试进程、库与容器，另行销毁专用引擎。

## 核对口径

- 每组预先下发同一计划时点，到时前必须全部提交。额定组从计划时点算到完成，包含调度轮询、入队、启动和等待客户端、同步放行及上报。观察到十批同时 running 后才允许完成。
- 单 Agent 同时投三批。默认串行时第二次领取为空，调到两个名额后同时持有两批，第三次领取为空。完成后再领剩余批次。
- 超额组先让十个 Agent 各占一个名额，再追加每人两批。每人限额为二，单机仍为十。确认二十批未领取且十个客户端再领均为空后才放行。核对各 Agent 内的四档优先级样本和同级 FIFO。跨 Agent 记录实际顺序，调度器没有全局 FIFO 保证。
- 临时库触发器只向独立观察表写入状态变化。报告按领取排序，queue_seq、claim_seq、done_seq 为入队、领取、完成的观察序号，跨事务不代表提交顺序。dispatch_ms 从计划时点到入队，queue_ms 从入队到领取（包含等待唤醒与客户端启动），total_ms 从计划时点到完成。超额排队单列。P95 取升序第 ⌈0.95 × 样本数⌉ 项。所有批次必须依次经过 queued、running、done，轮次为 1，逐个比对完成凭据与容器账本顺序。

## 2026-12-17 本机隔离样本

macOS arm64、Go 1.26.5、PostgreSQL 18.4、Docker 29.5.2、Alpine 3.22.2，专用 Linux 虚拟机 1 vCPU、2 GiB。每个沙箱上限 1 CPU、128 MiB。一次重放共 43 批，43 条完成记录与账本相符。下表为该次批次 ID，重放时 ID 和跨 Agent 交错顺序可变。

| 样本 | 领取顺序 | 完成顺序 |
| --- | --- | --- |
| 额定 10 | 2 6 3 5 9 1 8 7 10 4 | 3 9 1 7 4 2 6 5 8 10 |
| 单 Agent 3 | 11 12 13 | 12 11 13 |
| 超额组占位 10 | 19 17 18 15 14 23 20 21 22 16 | 16 22 23 19 20 14 15 17 21 18 |
| 额外排队 20 | 43 41 35 29 37 34 27 30 25 36 24 31 26 38 32 42 39 28 33 40 | 43 41 35 29 37 34 30 27 25 36 24 31 26 38 42 32 39 28 33 40 |

load0 的紧急批 34 先于后台批 31，load1 的交互批 41 先于普通批 40，load2 同级批依次为 37、39。额定合成任务总耗时 P95 为 1955.656 ms，额外二十批排队 P95 为 2175.713 ms。同步等待和观察开销均保留，不能代替七项业务 P95 或用于判定整机达标。该次未验证真实人员、模型、OIT、审批、周期并行、冷启动指标、资源曲线、故障恢复或连续稳定性。

## 负载资源曲线（2026-12-17 独立重放）

上述 replay.py 命令现同时输出 resources 和 batches。下图与[脱敏记录](scheduler-resources.json)来自同一轮，保留相对时间和合成批次，去掉 scheduled 绝对时间。环境规格同上。43 批均与账本一致，本轮额定总耗时 P95 为 1755.686 ms，额外二十批排队 P95 为 2156.375 ms。采样及同步开销均未扣除。

![十个隔离沙箱的 CPU、内存与批次时序](scheduler-resources.svg)

| 从各组计划时点到末批完成 | 采样轮数 | CPU 区间均值的最大值 | 内存采样最大值 |
| --- | ---: | ---: | ---: |
| 额定 10 批 | 10 | 25.583% | 7.496 MiB |
| 超额组，含 10 批占位和 20 批排队 | 41 | 35.278% | 14.359 MiB |

- 在 SQL 轮询和分批放行中途，通过管理接口 GET /sandboxes/{agent} 并发读取本轮十个容器，逐一核对 ID 后求和。未启动时接口返回零。memory_bytes 为 Docker 用量合计，cpu_ns 为累计 CPU 时间。相邻轮次的 CPU 增量除以对应时间间隔，换算成单核百分比 cpu_pct，首轮为空。
- 每轮起止时间取自私有 PostgreSQL 所在主机的时钟。at_ms 为该轮中点相对首轮中点的偏移，span_ms 为读取窗口。全程 107 轮，最长窗口 265.181 ms。轮距不固定，按中点归组，跨边界的 CPU 区间可能包含邻近阶段。采样并非瞬时峰值，也无法将资源消耗精确分摊到单批。
- 批次以 scheduled_ms 为相同坐标系下的计划时点，分别加 dispatch_ms、dispatch_ms + queue_ms、total_ms 得到入队、领取、完成时点。图中批次数按 SQL 事件变化，JSON 的 queued 和 running 取采样中点，区间含起点不含终点。额定十批同时运行时有 2 轮读数，十批运行且二十批排队时有 5 轮。
- 仅计十个沙箱，含合成客户端和同步命令。未采集宿主、虚拟机整体、管理进程、调度器或数据库的资源用量。负载以同步等待为主，不能推算整机容量或判定业务 P95、连续稳定性及 #55 整体验收通过。

## 单沙箱链路中断与恢复（独立准备）

沿用上面的专用空白引擎、镜像和依赖，仅运行下面的入口。它只建一个测试沙箱，只下发一个合成计划，不跑负载组和其他故障。

```sh
LC_ALL=C GOPROXY=off ZAGENT_IMAGE=za47:alpine python3 -B tests/scheduler/network.py
```

- 确认新容器网络为 `none`。首次领取后，在容器私有回环内启动合成 TCP 服务（18551）和转发中继（18552）。任务与验收端分别验证中继响应。只停止本次创建的中继子进程。任务实际请求失败后上报 `network`，验收端独立检查中继不可用、源服务仍可用、SQL 已重排原批次且账本尚未写入。故障注入不干预调度标准流。首轮客户端上报后退出，重试时调度器重新启动客户端。
- 在同一容器恢复中继。按 [#18](https://github.com/hansonyu183/zagent/issues/18) 从验收端首次重新收到预期响应后取数据库时间，至原批次再次进入 running 为 resume_ms，至 done 为 done_ms。另从发出恢复指令前计到完成，作为包含探测间隔的保守上界 upper_ms。三者共用临时库时钟，必须按序且上界不超过 60 秒。沿用默认网络重试，未改调度时间或补发计划。
- 2026-12-17 同上版本，独立运行。SQL 核对批次 1 依次为 queued → running → queued → running → done，网络重试一次，轮次 2 带回原中断进度，提交引用 entry-1、完成凭据 ledger-1。沙箱账本仅一行 1。恢复后 5081.362 ms 再次领取，5084.736 ms 完成，保守上界 5283.020 ms。

本次只模拟测试沙箱内的 TCP 链路中断，未断开网卡、宿主网络或真实外部服务。结果不代表真实出口恢复、整机容量或连续稳定性达标。

## 单个运行沙箱强停（独立准备）

使用上面的专用空白引擎和镜像，单独运行下列命令。仅强停本次新建且已核实正在执行的容器，按完整容器 ID 操作。管理服务和调度器持续运行，控制器不调用唤醒或续办。沿用默认租约，未更改轮询、计划时间或批次状态。

```sh
LC_ALL=C GOPROXY=off ZAGENT_IMAGE=za47:alpine python3 -B tests/scheduler/stop.py
```

- 首轮写一条准备记录，上报 prepared 后，在提交前被强停。独立查询确认同一容器重新运行且 StartedAt 改变。调度器原进程须仍存活，原管理会话应读到相同的服务启动时间。
- 每次启动的客户端按 #47 验收方式只领一批。原批次进入 checking 后，先核对检查点、空提交引用和未写入的合成账本，报告 absent。重新领取时验证原进度和核实凭据，再登记提交、写账本、完成。独立比对 SQL 状态序列、批次 ID、轮次、提交及完成引用，准备记录和账本各须只有原 ID 一行。
- 按 [#18](https://github.com/hansonyu183/zagent/issues/18) 从调用 docker kill 前开始计时。控制器与私有 PostgreSQL 使用同一宿主时钟。restart_seen_ms 是观察到容器重新运行的耗时上界。verify_ms 和 checking_ms 分别为转待核实和开始核实的耗时。以原批次重新进入 running 的 resume_ms 判定是否在 60 秒内恢复执行，另列 done_ms。超过 60 秒仍继续收集证据。原任务在观察窗口内完成且记录一致时，输出 JSON，恢复执行超时或未在原租约到期前转入 verify 均以非零退出。等待重启超过 65 秒或随后等待完成超过 75 秒则直接报错，无完整报告。

**修复前（b24985a）**

2026-12-17 在本机专用 Docker 29.5.2 引擎、Alpine 3.22.2 和私有 PostgreSQL 上单次重放，**未达到 60 秒**。强停调用耗时 0.029 秒，0.865 秒内已观察到重启。强停时租约还剩 59.870 秒，60.777 秒转待核实，60.844 秒开始核实，61.834 秒恢复执行，61.837 秒完成。即使从强停命令返回算起也用了 61.805 秒才恢复执行。主要等待来自原租约，到期后又等了约 0.907 秒才转待核实，核实领取到重新执行间隔约 0.990 秒，与调度器每秒轮询和客户端每次领取一批的行为一致。原批次的准备记录和账本各一条，进程连续性检查通过。脚本输出 within_60s=false 并退出 1。本次仅记录该合成场景，不计整机验收。

**合入 [#93](https://github.com/hansonyu183/zagent/pull/93) 后（main 968b689）**

2026-12-17 在全新专用 Docker 29.5.2 引擎、Alpine 3.22.2 和私有 PostgreSQL 上直接运行上述仓库脚本一次。默认租约 60 秒，强停时还剩 59.975 秒。0.932 秒内观察到容器重启，0.956 秒转待核实，0.957 秒开始核实，**1.921 秒恢复执行**，1.923 秒完成。SQL 显示原批次经核实后重新领取，第三轮完成。检查点和账本各一条，均为原批次 ID。管理和调度进程持续运行，脚本输出 within_60s=true 并退出 0。仅该强停场景通过，不计整机验收。

## 平台进程重启时保留调度等待（独立准备）

沿用上面的专用空白引擎和私有 PostgreSQL，单独执行下列命令。

```sh
LC_ALL=C GOPROXY=off ZAGENT_IMAGE=za47:alpine python3 -B tests/scheduler/restart.py
```

- 真实沙箱客户端领取合成任务，写检查点并通过 wait 上报进度 awaiting。控制器核对 SQL 已进入 waiting，仅终止本轮启动的管理和调度子进程，等待两者退出后按原参数重新启动。数据库、引擎与沙箱持续运行。
- 按 [#18](https://github.com/hansonyu183/zagent/issues/18) 从第一个终止信号发出前以单调时钟计时。management_ms 计至新会话通过身份验证并从 /status 读到不同的服务启动时间。随后下发独立探针，由新调度进程交给同一沙箱。客户端通过 status 核对原批次仍在等待，完成探针并再次领取，须领空。
- restored_ms 计至上述步骤和最终核对全部完成，包含控制器开销，须不超过 120000 毫秒。原批次 ID、轮次、状态、进度和空提交及结果引用保持不变。按批次 ID 核对 SQL 状态序列，原批次止于 waiting，只有探针进入 done。检查点仅含原批次，完成账本仅含探针。
- 仅验证调度等待。全程不发送 resume，没有接入真实协作审批。本项不能证明协作待批恢复、批准后仅执行一次或整机达标。

2026-12-17 本机隔离重放，初测和提取共用进程启动函数后的复测分别用时 1258.800 和 1289.046 毫秒（含调度探针和全部核对），其中管理服务重新登录并确认新启动时间分别用时 106.939 和 116.745 毫秒。批次 1 仍为第一轮 waiting，进度 awaiting。只有探针批次 2 写入完成账本。该调度基线在两分钟内完成。

## 专用虚拟服务器整机重启（#18 五分钟）

2026-12-17，主线 460ac72，沿用 [#112 的隔离虚拟机方法](recovery.md)。只在本轮独占的本地 Colima VZ 虚拟机上重放。Ubuntu 24.04 arm64，2 vCPU、3 GiB 内存、10 GiB 临时盘，Docker 29.5.2、PostgreSQL 18.7、Alpine 3.22.2。无宿主目录挂载或业务端口转发。管理服务和机内验收端读取本轮生成的口令，调度器不接收口令。数据库与沙箱均为禁网容器，数据库仅用机内私有 Unix 套接字。

1. 在空白临时目录 za55boot.XXXXXXXX 下分别设置私有 COLIMA_HOME（vm）、LIMA_HOME（vm/_lima）、DOCKER_CONFIG（docker）。只创建 za55boot，使用 `colima start -p za55boot --activate=false --mount none --ssh-config=false --port-forwarder none --cpu 2 --memory 3 --disk 10`。确认来宾普通用户已有 Docker 访问权限、用户 systemd 已开启 linger，用户管理器具有相同组身份。首次初始化若已有组信息尚未刷新，在创建测试数据前重启该专用 VM。
2. 按上文导入 za47:alpine，另预载 postgres 官方 18.7 Alpine 为 za55:pg。将 tests/scheduler、tests/freehand/quota.py、tests/tools/acceptance.py 按原路径复制到来宾 ~/za55。交叉编译 cmd/zagent 与 cmd/zagent-scheduler（linux/arm64，CGO_ENABLED=0），放入来宾 ~/za55/kit。来宾从 ~/za55 执行 `sh tests/scheduler/server.sh`，等管理、调度和空库就绪。由 Docker 重启策略与用户 systemd 管理开机自启。
3. 从本轮来宾读取 /proc/sys/kernel/random/boot_id，外部在上述私有环境执行 `python3 -B tests/scheduler/reboot.py "$BOOT_ID"`。仅在原批次第一轮 running、默认租约 60 秒、进度 prepared、检查点已落盘且尚未提交时创建每四秒计划并保存首个时点。外部单调时钟从发出 stop 前计到 start 后全部回读结束，超过 300 秒失败。回读要求 boot ID、管理启动时间和数据库启动时间均变化，两个服务活动，原容器 ID 不变。无人工唤醒、续办或填补队列。
4. 按原计划首个时点及间隔独立生成截至追平时刻的应有序列，与 SQL 每个时点逐一比对。要求至少一批在新数据库启动前到期且全部周期批次在新库进程启动后入队。队列追平后取消未来周期，检查 SQL 轨迹及沙箱实际账本。保存脱敏结果后销毁该 VM、私有盘和临时目录。

初测 17.701 秒。把机内初始化纳入脚本后，以空库和新沙箱复测，**15.036 秒内完成全部核对**。两次均满足本项五分钟目标。复测 boot ID 前缀 d993d7ad → 5d6df7be。以下为复测 UTC 时间，时长仅使用外部计时。

- PostgreSQL 从 11:27:58.094 变为 11:28:13.245，管理端重新登录回读 startedAt 从 11:27:58.517 变为 11:28:13.503。
- 批次 1 依次 queued → running → verify → checking → queued → running → done。检查点仅 1，核实尚未提交后第三轮提交 entry-1，完成凭据 ledger-1。
- 周期批次 2、3、4 分别应于 11:28:07.778149、11:28:11.778149、11:28:15.778149 到期。前两批停机遗漏，全部三批重启后各领取一次并完成。最后完成于 11:28:18.571。SQL 完成凭据逐笔匹配，原容器账本依次为 1、2、3、4，无缺失或重复。

## 专用虚拟服务器额定冷启动与周期并行

2026-12-17，主线 6eb223d。沿用上述整机重启的来宾规格、工具版本和预载镜像，另建一次性私有配置 za55rated（独立 COLIMA_HOME、LIMA_HOME、DOCKER_CONFIG）。不启用自启动服务，不注入故障。按上一节复制测试目录和两个可执行文件。在该来宾普通用户的 ~/za55 目录执行下列命令，确认本轮独占空引擎。测完保存输出并销毁专用虚拟机和临时盘。

```sh
sh tests/scheduler/guest.sh
until docker exec za55pg sh -c 'test "$(cat /proc/1/comm)" = postgres && pg_isready -U postgres' >/dev/null; do sleep 0.25; done
python3 -B tests/scheduler/rated.py > rated.json
```

[脱敏批次与时序](scheduler-vm.json) · 与上文相同的额定、单 Agent 和超额组，追加三批同一周期计划。SQL 逐批核对 46 条 done、46 个不同完成凭据，十份沙箱账本按完成顺序逐条匹配。全部仅领取一轮。

![专用虚拟服务器的 CPU、内存、磁盘和调度时序](scheduler-vm.svg)

- **定时触发偏差 P95 为 1321.196 ms，满足 #29 的 30 秒目标。** 本项限于真实调度器触发的 10 个同刻额定任务。十个容器开始均为 created，预载镜像，未启动。按 PostgreSQL 计划时点到沙箱实际领取（running）计算 dispatch_ms + queue_ms，包含轮询、入队、排队、容器及客户端启动。Docker StartedAt 逐一落在入队至领取之间，launch_ms 为计划时点至容器启动，不再加到总时长。升序第 10 项即本轮 P95。只证明沙箱调度触发，未测模型、渠道或用户首响。
- 额定十批全部 running 后才放行。计划时点至合成完成 P95 为 1723.606 ms，含同步等待。超额二十批从入队至领取 P95 为 2127.757 ms，单列且不混入额定组。
- load0 限额二，每四秒一批。44 和 45 同时 running，客户端核实两个独立等待进程均存活。46 入队时尚未领取，客户端再领为空并报告 parallel。释放后才领取 46。SQL 观察序号依次为 45 领取 133、46 入队 134、44 和 45 完成 135 与 136、46 领取 137。三批均完成，46 排队 458.120 ms。
- 208 个采样点跨 28.552 秒，采用机内同一时钟，按 SQL 观察时间对齐运行与排队数。读取整台来宾 /proc/stat 的 user、nice、system、irq、softirq、steal 累计差值，单核为 100%，首点无区间值。内存为 MemTotal 减 MemAvailable，磁盘为系统及数据文件系统已用空间之和。采样最大值分别为 193.718%、618.69 MiB、1701.10 MiB。包含引擎、数据库、平台、沙箱和验收端开销。SQL 轮询通过 docker exec 启动 psql，采样非等间隔，不外推实际业务容量。

## 七项 P95 与故障判定

按 #29 核对，额定组包含排队和启动，超额二十批另报。各项独立取十个样本中最大值。下表保留局部链路的实测，不将其计作端到端通过。

| 指标 | 目标 | 本次证据和缺口 |
|---|---:|---|
| 已接收反馈 | 2 秒 | 员工终端十笔均无独立 accepted 回执，无法计时 |
| 普通对话首响 | 5 秒 | [员工终端冷启动](#员工终端冷启动首响)本地真实推理 27862.594 ms，未达标 |
| 简单 OIT 查询完成 | 15 秒 | 真实查询至沙箱完成 1957.575 ms，缺用户请求理解及结果回送 |
| 复杂任务首次进度 | 10 秒 | 缺真实任务首次进度抵达用户的记录 |
| Agent 间任务送达 | 3 秒 | 协作任务到十个冷沙箱 P95 1843.112 ms。已核对调度收件，发起端为受信验收驱动，未覆盖框架自主发起 |
| 审批送达 | 5 秒 | 负责人可读取原请求 P95 2056.436 ms，缺实际通知送达回执 |
| 定时触发偏差 | 30 秒 | 冷启动至实际领取 1321.196 ms，达标 |

剩余取证需要 #46 的独立接收反馈、复杂任务进度、OIT 查询结果回传、#50 的通知送达记录、#51 的正式协作发起与审批链路。#126 的跨进程回读仍使用回环推理和测试传输。模型模拟、测试管道和脚本输出均不计作真实用户反馈。oit-go 重启归 #53。

| 主动故障 | 上限 | 计时结果 |
|---|---:|---|
| 专用虚拟服务器重启 | 300 秒 | 15.036 秒，含补齐遗漏和凭据核对 |
| 协作待批重启管理和调度 | 120 秒 | 1.311378 秒，含相同请求和审批范围回读 |
| 运行沙箱强停 | 60 秒 | #93 后 1.921 秒续办。原超时记录保留在上文 |
| 沙箱测试链路恢复 | 60 秒 | 5.081362 秒续办，含探测至完成上界 5.283020 秒 |

故障分别注入，均未计入连续稳定性。网络项限沙箱内专用 TCP 链路。未运行七天稳定性测试。

## 真实协作待批与冷沙箱收件

2026-12-17，候选 579b1b7，macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、Alpine 3.22.2。固定 [#125 f0be2ce](https://github.com/hansonyu183/zagent/tree/f0be2ce0de19797f5d59e1f02ebdd3dbdda62008) 与 [#52 组合适配器](recovery.md)，使用一次性归档树及独占空白引擎。准备上文镜像与环境，OIT_SRC 指向本地含 7c31386 的 oit-go 检出，回环服务使用临时端口。运行 [collaboration.sh](../tests/scheduler/collaboration.sh)，两种模式各使用独立合成 trial 账套，带竞态检测。保存[逐笔计时、状态与 SQL 回读](scheduler-collaboration.json)。

```sh
LC_ALL=C GOPROXY=off tests/scheduler/collaboration.sh delivery
LC_ALL=C GOPROXY=off tests/scheduler/collaboration.sh restart
```

- 收件组从首个建计划之前取库时钟，包含十项逐一建计划、事件入队、按批次登记 UUID 和 Ask、启动调度进程、排队及冷启动。十个容器初始均为 created。每个沙箱实际领取并检查任务文本、写入批次检查点，再上报 wait。终点为独立 SQL 观察到 waiting。十份检查点与原请求、被请求方、批次一一匹配，每批领取一轮。第二列计时从同一起点延续至原负责人 Review 读取正确范围、Approved 确认未放行。十次读取均发生在所有沙箱等待后。独立 psql 核对十条 pending。无真实通知或业务执行。
- 重启组由 buyer 请求 load0 协作，bob 是 load0 负责人。受信验收驱动使用隔离 oit-go 登录和绑定，以合成员工决定测试内部接口。按原批次登记并核实待批后开始计时。仅终止本轮管理和调度进程，数据库及沙箱保持运行。管理新实例 115.796 ms 可用，1279.777 ms 完成调度探针，断开验收端原数据库连接后按同一审批 ID、任务 UUID 和负责人核对通过，累计 1311.378 ms。报告中的 scheduler_only 标识内层探针，外层 approval_restored_ms 包含重连和审批回读。
- 批准前仅探针 2 写入完成账本。首次 Decide 批准，重复批准拒绝。Approved 复核原范围通过才发送原批次和轮次的 resume。批次 1 第二轮完成，SQL 完成凭据与账本 2、1 匹配。独立 psql 联查原审批、任务和批次为 approved、bob、done。审批响应和后续执行不计入恢复耗时。仅验证合成调度工作，不代表真实业务动作或人员渠道。

## 平台重启中的 AB 操作确认（#55 独立联验）

2026-12-17，A 候选 84a261d，基于 main 1933c98（已含 #69）。从仓库根目录运行下列脚本，需可读取 [#67 的 a930410](https://github.com/hansonyu183/zagent/commit/a930410f9c5bbf574eda5ea94466537cbf270d4a)、本地 oit-go 仓库和已缓存依赖。沿用本文的空白专用引擎与 Alpine 镜像，ZAGENT_SOCKET 指向本轮私有 Docker 套接字。脚本创建本机随机回环端口的临时 PostgreSQL，结束后删除数据库和集成目录，另行销毁专用引擎。

```sh
GOPROXY=off OIT_SRC=../oit-go ZAGENT_IMAGE=za47:alpine tests/scheduler/confirmation.sh
```

[脚本](../tests/scheduler/confirmation.sh)在临时目录展开合并树，复用 [D 的员工签发夹具](https://github.com/hansonyu183/zagent/blob/a930410/tests/management/employee_recovery.sh)和 TestABEmployeeDelivery，使用已合入的工具代码。管理服务和调度进程共用本轮平台库，重启时保留数据库、oit-go 和沙箱。仅测试代码通过管道交换重启信号和调度报告。macOS arm64、Go 1.26.6、PostgreSQL 18.4、专用 Docker 29.5.2、Alpine 3.22.2，oit-go 29df54019e8692fb668f0454d8875a0deccf6f7d，独立服务构建回读 vcs.modified=false。签发进程在同版临时源码使用员工测试入口，登录合成账号并校验 CSRF、密码和签名。

- 先登记 west/worker 的 AB-1 按号只读请求。由执行键关联原确认 ID，SQL 检查 waiting 且决定、消费时间均空。重启前尝试领取仅返回 unavailable。
- 从发送重启信号前取单调时间。内层计时从终止两个进程前开始，管理重新登录并核实启动时间变化用时 1158.938 ms，调度探针和账本核对完成用时 2303.882 ms。原调度批次 1 仍为第一轮 waiting、进度 awaiting，仅探针 2 写入账本。该批次与 AB 确认是两个独立对象。
- 重启后，受信宿主按原执行键对账，收到 confirm，再次尝试领取仍为 unavailable。SQL 回读原确认 ID 与待确认状态不变。至此外层用时 **4.522196 秒**（含内层和未确认领取反例），满足本项两分钟目标。计时不含后续员工决定。
- 员工签发同意后，相反决定冲突，原记录为 approved。宿主只收到一条匹配独立账套基线的 AB-1 结果，金额 22.50。原记录变为 consumed，重放领取仍为 unavailable。TestABEmployeeDelivery 通过。

本项验证确认前无消费、无结果披露。受信侧仍需只读查询以核对权限和业务基线。未做单据写入、Freehand 结果回送或真实员工界面交互。协作待批重启见上节，转交隔离见 [#52](recovery.md)。

## 简单 OIT 收货查询（#55 额定十并发）

2026-12-17，main 8148168，A 候选 370ff34。[重放脚本](../tests/scheduler/query.sh)在一次性代码副本中接入 [#43 的真实受限读工具](oit-tools.md)和 tests/oit/identity.sh 合成账套。使用上文空白专用引擎与已校验 Alpine 镜像，设置 ZAGENT_SOCKET 指向私有套接字，执行下列命令。依赖本地已缓存的 Go 模块、PostgreSQL 工具及可读取 7c31386 的相邻 oit-go 仓库。ZA55_TMP 可指定短路径的专用绝对临时目录。结束后销毁专用引擎。

```sh
GOPROXY=off OIT_SRC=../oit-go ZAGENT_IMAGE=za47:alpine tests/scheduler/query.sh
```

macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2（专用虚拟机 2 vCPU、3 GiB）、Alpine 3.22.2。平台、工具和 oit-go 在本机，数据库和上游服务仅监听本轮回环地址。独立构建 oit-go 7c31386c0200c1d895a436dac12e310b9c5b155e，回读 vcs.modified=false。测试使用十个不同的合成非管理员，各自在 west 登录、绑定并授权本人 Agent，通过治理入口启用。沙箱禁网，凭证留在受信侧。

- 从十批共同的计划时点计到原沙箱收到真实查询回包、写入本地账本并上报 done 的 SQL 观察时间。包含调度轮询、入队、排队、启动、等待十批同时就绪、独立工具进程启动、契约读取、令牌交换、现权核验、查询、返回和验收同步。前置登录、绑定及授权和事后独立对照不计时。Docker 从 created 启动，StartedAt 逐项位于入队和领取之间，launch_ms 与 queue_ms 有重叠，按总时长直接排序。
- 每个沙箱从本批任务取得单号。受信宿主核对容器归属和 ID，沿 ServeClient 标准流将请求交给本人 oit-tools。每张单据一次工具调用。回环计数代理只转发真实请求，核实按号读取共十次，每个单号一次。另由验收端逐人独立登录，直接访问 API 并核对账套 SQL。十个原沙箱回包均为 ok，各一条，来源、单号 AB-10 至 AB-19、金额 10.25 至 19.25 逐笔匹配。调度各领取一轮，每个账本仅有原批次 ID。
- 初测 P95 为 1951.403 ms。复用冷启动核对并沿用 #43 的工具策略后，[复测十笔明细](scheduler-oit.json)总时长 1898.619 至 1957.575 ms，入队至领取 171.343 至 282.598 ms。升序第十项 **P95 为 1957.575 ms**，本段低于 #29 的 15 秒目标。两轮分开统计。
- 本轮由调度测试客户端发起预定义 AB 按号读，终点为沙箱接收结果后的完成记录。未经过用户渠道、模型理解或对话回送，不能据此判定用户端完整业务 P95。未重复停机、审批或其他故障演练。

## 员工端计时接线（#46、#55）

受信渠道宿主用 [channel.Manage](../adapters/channel/manage.go) 适配 [#142 私有命令](management.md#oit-员工本人状态和唤醒)。在 oit-go 的 httpapi 包内按下式装配。两个绝对路径由宿主固定，OIT 服务和沙箱均不持有管理套接字。命令只继承套接字配置，证明走 stdin。ErrDenied 停止，ErrUnconfirmed 保留未确认，probe 仍由原 Dispatch 复探。

```go
c.Manage = channel.Manage(binary, socket, EntryPending, EntrySleeping, EntryReady)
```

[员工客户端计时](../adapters/channel/timing.go)每次提交在本地排队前调用一次 `s := channel.Begin(clientRequestID)`。同一员工、同一原请求跨等待、唤醒、重试和回读复用 s。在客户端串行处理已核权、匹配原请求的接收事件。渠道内部 Dispatch 返回、SQL 登记和管理响应都不能替客户端打点。

- 客户端收到已核验的原消息和会话映射时调用 `s.Receive(clientRequestID, messageID, conversationID, state, hasContent)`。未就绪时传空状态绑定两个 ID。只有首次有效打点返回 true。
- 实际收到 accepted 反馈记 Accepted。收到带可见任务进度的 running 记 Progress。收到已核实的完整查询结果 completed 记 Completed。hasContent 只表示对应的有效内容。状态标签、空包、失败或未知均不补点。
- 普通对话收到第一段可见模型文本时用同一方法传本地事件 reply 和 true，记 FirstReply。整段回复是首次可见文本时也在此刻显式打点。不可从完成状态推断首响或已接收。
- `s.Times()` 只输出四个单调时钟耗时，JSON 单位纳秒，零表示缺失。每轮按十个不同的额定 Agent 各保留一行，增加合成 slot（load0 至 load9）组成 JSON 数组。运行 `python3 -B tests/scheduler/employee.py Completed < wave.json`，其余三项传对应字段名。缺席、重复、缺点或超过上表目标时退出非零。另核同轮并发、调度记录、用户可见内容与独立业务回读。不得混合不同场景、超额组、跨进程断点或只取成功子集。

从仓库根目录设置 OIT_SRC 指向本地只读 oit-go，执行 `tests/scheduler/channel.sh`。临时归档 ae86e70、隔离 PostgreSQL、真实 Channel.Dispatch、签名和 zagent-presence 子进程。测试管理端验两份证明，首次复探仍冷，原键再次调用后由上游测试接收端回复，重读不重投。SQL 核实唯一尝试记录。此处只计到测试渠道返回，未接员工客户端、实际管理唤醒或真实推理，不进入额定报告。

## 员工终端冷启动首响

按[首次安装](freehand-install.md#定向验收)准备空白独占引擎、za40:install 和卷根属主，卷改为 load0 至 load9 各 256 MiB。设置 OIT_SRC 指向只读 oit-go，保留本机 18737 端口空闲。按 [Freehand 本地模型](freehand.md) 准备仅含 model.gguf 的目录 MODEL_DIR，构建时校验摘要。引擎需能容纳十个独立推理进程。仅供一次性测试，结束后销毁引擎及卷。

```sh
docker build -t za40:loop -f tests/runtime/host.Dockerfile .
docker build --build-context model="$MODEL_DIR" -t za55:real -f tests/scheduler/testdata/desk.Dockerfile .
export ZAGENT_IMAGE=$(docker image inspect -f '{{.Id}}' za55:real)
GOPROXY=off python3 -B -m tests.scheduler.desk wave.json
python3 -B tests/scheduler/employee.py FirstReply < wave.json
```

复用 #169 常规提交的 oit-desk c2c0a1d 和 employee 4b1957c。十个合成非管理员分别登录绑定、安装 Freehand 并停箱。十个终端都到达发送确认后放行。计时进程读取确认页请求键，在写入发送前调用 Begin，在终端首次显示整行模型文本时调用 Receive。起点偏移 start_ns 使用同机墙钟，仅核对十笔在途重叠。FirstReply 使用单调时钟，含本地存档、实际状态探测与唤醒、沙箱和模型启动、推理及回复回传。没有单独的 accepted 事件，Accepted 为零。

每箱禁网，测试 HTTPS 代理只向箱内 llama.cpp 转发推理正文。逐项核对提交映射、私库首轮、原生 assistant 文本、终端 HELLO 及独立生成计数，并核对十次状态探测和十次唤醒。仅输出完整组，耗时超标仍保留样本，由 employee.py 判定。此场景不含生产供应商、OIT 业务查询或进度通知。

2026-12-18 本机隔离实测，macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2，专用 Linux 虚拟机 4 vCPU、5 GiB。每箱 1 CPU、1024 MiB，Freehand 0.1.5、Qwen2.5-0.5B-Instruct Q4_K_M、单线程 llama.cpp，模型文件随镜像预置。合成账套绑定服务取自 oit-go 079dc89。首次镜像因运行库不匹配未能推理，修正后换新卷整组执行。

[十笔明细](scheduler-desk.json)的提交跨度为 4.480 ms，十笔均核对通过。首响为 26879.366 至 27862.594 ms，**P95 为 27862.594 ms，十笔全部超过 5 秒目标**。该结果包含同机十个独立 CPU 推理实例的竞争，不能据此推断 DeepSeek 延迟。十笔 Accepted 均缺失，无法判定 2 秒目标。
