# Freehand 沙箱安装 · #40 A

沿用 [C 的发布对象、摘要和加载判定](freehand.md#受信宿主校验与原生加载回执40)。[安装器](../internal/sandbox/install.go)由受信宿主调用，不注册管理路由，不持有模型凭证。

## 新建 Agent 的首次安装

仅用于已启用、尚未接入业务、无调度记录和容器的用户 Agent 或独立 Agent。用户 Agent 必须有与治理登记一致的本人有效主绑定。独立 Agent 仍需启用中的负责人，已关联 OIT 时须核实专属绑定。首次绑定和启用不会预建调度行，停用归档留下的调度行不可用于首次安装。先按下方准备空白配额卷与派生镜像，设定管理库 PG 环境、ZAGENT_SOCKET、ZAGENT_IMAGE（镜像 ID）及 ZAGENT_FREEHAND_GATEWAY。在仓库根目录运行 `go run ./cmd/zagent-first-install -agent bot -disk 256 -version 1`，按实际卷大小（MiB）和治理 configuration 的 desiredVersion 填写。默认 1 CPU、512 MiB，可用 -cpus 和 -memory 指定。

所有沙箱创建共用暂存名 `za-stage-<Agent>`，普通创建即刻改为正式名。首次安装命令独占新调度行，拒绝已有目标和非空工作区。仅安装事务按新容器 ID 访问，InstallPaused 提交后才改名为 `zagent-<Agent>`。收到含 appliedVersion 的回读回执后再接入业务。失败须核查暂存名、正式名、工作区与登记，禁止直接改名放行。在线更新仍需下述排空条件。

隔离回放使用独占空引擎、256 MiB 的 za-data-bot 新卷、上述镜像设置及 OIT_SRC 指向本地 oit-go，预留 127.0.0.1:18737 后运行 `python3 -B -m tests.runtime.first_install`。用户路径改用空白 256 MiB 的 za-data-alice 卷，执行 `python3 -B -m tests.runtime.user_install`。先核实解绑后的用户无法安装，再在新隔离库用同一命令安装用户 Agent（`-agent alice`），回读生效版本。

## 已停机的专用沙箱更新

沿用首次安装环境。先由管理端正常停止目标，确认独占且没有其他业务入口，使用当前 desiredVersion 运行 `go run ./cmd/zagent-first-install -update-stopped -agent bot -version 2`。不传资源参数。命令要求原安装和治理登记一致、版本递增、调度非活动且未隔离、原容器已退出且镜像不变。不会停止运行中的业务，也不处理在线排空。

调度锁内将原容器改为暂存名后启动。停机前已取得的消息命令会核对内核启动标识与容器 init 启动时刻，拒绝跨次执行。InstallPaused 重新核权、加载并登记，提交后另开事务回读 appliedVersion，复核目标授权并在调度锁内核对隔离状态、暂存名、原 ID 及本次启动时间，持锁恢复正式名称。工作区和容器 ID 保留。加载失败时仅停止本次暂存启动，确认退出后恢复名称，旧登记保留。若启动、停机、提交、回读或改名结果不明，暂停接入并按首次安装的核查要求处理。

## Freehand 升级中断后续办

仅供受信宿主在确认目标独占、业务仍暂停后使用。先核查正式名不存在，暂存名对应原安装容器、镜像及工作区，且容器已退出。若仍在运行，保持隔离，先由有权运维核实并停机。沿用首次安装环境和当前 desiredVersion，运行 `go run ./cmd/zagent-first-install -resume-staged -agent bot -version 2`。不得同时指定 -update-stopped 或资源参数。

命令要求原治理和安装登记的容器、版本及摘要一致，调度行存在且未隔离。中断可能发生在提交前或提交后，因而允许登记版本低于目标或与目标相同，调度 active 也可能仍为真。即使版本相同也须在新启动周期重新核权、加载、提交及回读。加载失败时保持暂存，结果不明时重新核查。已经恢复正式名的目标不再续办。命令不接管正在运行的实例，不证明[在线排空](runtime-drain.md)，不重投消息或任务。任务仍按[原批次核实](scheduler.md)。

在首次安装的独占隔离环境运行 `python3 -B -m tests.runtime.resume_stage`。测试在版本 2 提交后阻塞回读并终止安装进程，核实拒绝运行中目标，停机后原 ID 和工作区保留，取得新的加载登记并恢复正式名，拒绝重复续办。

## 首次安装后的私有消息

受信宿主在仓库根目录沿用首次安装的环境，设置 `inbox.Command = freehandhost.Command(platform)`（[实现](../internal/freehandhost/command.go)）。platform 是平台连接池，Inbox.DB 另用私有库。[Current](freehand.md) 每次负责身份、启用、绑定和来源授权。宿主在治理事务核实 appliedVersion，在调度锁内核对归属、镜像、容器 ID、安装版本及摘要，再唤醒并按 ID 执行。正文直接走子进程标准输入。唤醒不代表业务完成，只有 Inbox 提交回复后才有 completed。登记后未就绪或执行失败保留未决，按原消息核实。

定向回放沿用首次安装的隔离条件。仅在一次性引擎内，以 za40:install 为基础，用仓库根目录下的 tests/runtime/host.Dockerfile 构建测试镜像，将 ZAGENT_IMAGE 设为其 ID 后运行 `python3 -B -m tests.runtime.host`。测试镜像内临时自签证书只用于断网回环模拟推理，结束销毁。Current 使用合成范围，不覆盖渠道鉴权或真实推理。

## 本人沙箱状态与唤醒

D 每次核实在线员工证明、受众及对应动作后，以已认证的 `oit.Identity` 调用 `freehandhost.Status(ctx, platform, id)` 或 `freehandhost.Wake(ctx, platform, id)`。两者复用本人解析和已生效安装核验，不接收目标、正文或消息 ID。Status 不启动或续期，Wake 按调度策略启动或续期。错误时不使用返回状态。

`Running` 只表示当前容器运行。另有 `AdapterReady` 表示本次在容器内找到 Freehand 命令，适配器只读校验挂载快照的模型、网关、摘要成功且运行锁可用。未获得就绪时等待。探测不预留轮次，不证明渠道可达、来源有权或推理成功。渠道仍须单独核验入口并直接交付。

在首次安装的隔离条件下改用空白 256 MiB 的 za-data-alice 卷，执行 `python3 -B -m tests.runtime.wake`。唤醒验收夹具独占新建用户沙箱并调用 InstallPaused。

## 受信宿主的本地入口探测

[local.Host](../internal/freehandhost/local/probe.go) 由宿主配置 C 的 firstsend.Receiver 和入口现权检查 CheckEntry。Receiver 使用独立的 Inbox 库、同一平台池的 freehandhost.Command、消息公钥及 CheckSource。对每次已认证身份调用 `entry, err := host.Probe(ctx, id)`。与 [oit-go Channel.Probe](https://github.com/hansonyu183/oit-go/blob/a3693f011fc3feaf6fbbdce72f756dbafdf294d8/docs/channel-dispatch.md) 对接时保留以下区别。

- 错误时不可用或拒绝，不能推断冷态。仅核实本人、入口策略和安装后，已停止容器返回两个 nil。由渠道按原规则处理唤醒，之后重新探测。
- 返回接收器时仅证明本地检查通过。探测复用 Status 的安装与运行检查，并在私有库核对收件表访问、写权限及去重索引。宿主可立即使用返回副本上的 DeliverPrepared 或 Read，各自仍须相应证明、同一身份与目标、入口现权和来源复核。不得缓存或将接收器及连接池交给渠道。
- 签名投递绑定本次探测的安装版本、容器 ID 和启动时间。通过入口及来源核验后，登记前再探测本人和原启动周期。收件登记提交后，宿主在调度锁内、唤醒和生成命令前再次匹配。包装 Inbox.Command 时必须透传原上下文。跨启动或版本变化须重新探测，不用旧入口启动新实例。
- 私库登记和平台准入不在一个事务。登记后若原启动已结束，保留未决及原消息 ID，返回 ErrUnknown。仍可对已取得的入口另签 Read，沿用原身份、入口和来源现权读取原回执，不唤醒、不补投。没有终态时仍为未知。此处不提供外部纯查询接口，也不证明[全渠道已排空](runtime-drain.md)。
- 管理进程可停机，平台库、私有库和沙箱引擎仍须可用。此处未接跨进程传输，不能据此宣称渠道可达或推理成功。

按 [Inbox 升级流程](freehand.md)停旧进程，在独立私有库执行完整的 `freehand.Schema`。普通收件也读取会话固定版本，关闭个人记忆仍须升级。热态在同一连接检查可读列、可写事务及表级 INSERT、UPDATE，核对 `memory_version` 为非空 bigint 且默认 0、`preferences` 为可空无默认值的 jsonb，以及有效的 `freehand_revisions` 唯一索引的键和非空偏好条件。缺失或不符时入口不可用，不触发唤醒。探测不读取消息行、不执行升级或授权，也不改变 `Receiver.Inbox.PersonalMemory`（默认关闭）。

运行 `python3 -B -m tests.runtime.inbox_probe`，复用纯文本库升级夹具，在临时 PostgreSQL 验证升级前后就绪、缺列、索引不符、只读和收件权限，独立比对五条合成记录。无需沙箱或模型。

沿用用户首次安装隔离条件，在新卷运行 `python3 -B -m tests.runtime.probe`。验收使用合成入口策略和临时读证明，仅在探测后独立回读不存在的消息 ID。

定向复验用新的 za-data-alice 卷和上文 tests/runtime/host.Dockerfile 的断网回环镜像，运行 `python3 -B -m tests.runtime.channel_boot`。签名消息完成后，在下一条消息登记与命令之间停机。分别核对完成回执与未决记录、容器保持停止、同 ID 重启后旧入口拒绝新登记及重新探测后的新消息。使用合成签名和策略，不覆盖渠道映射与用户界面。

## 给 D 的调用顺序

1. 先完成唤醒，暂停该目标的新消息并等在途轮次退出。发布事务锁定目标、当前 desiredVersion 和授权，核实本人或负责人、启用状态、框架、#41 有效模型和未撤销的密钥。独立取得部署配置中的 HTTPS 网关、同版受信适配器路径、允许的框架版本和不可变本地镜像 ID。不得从发布对象反推这些值。发布方须审查指令、命令与参数中的秘密，结构校验无法识别自由文本中的密钥。
2. 调用以下入口。版本为正整数，按 Agent 单调递增。A 使用同一事务锁定调度行，拒绝隔离、停机、错误归属、非只读根、错误镜像和旧版本。同版本仅允许相同摘要重试。失败返回空回执和错误，调用方回滚事务，保持目标暂停。
3. D 根据 [C 的判定条件](freehand.md#受信宿主校验与原生加载回执40) 复核当前目标、版本和加载回执，决定是否登记 appliedVersion。A 的 sandbox_installations 只记录最近安装的 agent、container_id、version 和 digest。旧容器记录不适用于新容器。事务提交后才允许恢复业务入口。

```go
installer := sandbox.FreehandInstaller{
    Socket: socket, Image: imageID, Adapter: adapterPath,
    Gateway: gateway, FrameworkVersion: "0.1.5",
}
receipt, err := installer.Install(ctx, tx, sandbox.Publication{
    AgentID: agentID, Framework: "freehand", Version: desiredVersion,
    Digest: digest, Snapshot: rawSnapshot,
}, currentModel)
```

返回 sandbox.Installation，JSON 字段为 agentId、containerId、image、framework、installedVersion、digest、model、frameworkVersion、valid、loaded。主机运行 python3 -I，Docker CLI 仅使用指定的 Unix socket。命令失败或异常回执不作成功确认。

## 存储与失败处理

在 [#42 配额沙箱](runtime.md) 使用下方派生镜像，宿主固定其 ID。镜像保留 C 的 /etc/zagent-freehand.json 入口，链接到 /run/zagent/freehand.json。沙箱以 agent 用户运行，根只读，网络 none。引擎给每个新容器分配独立只读匿名卷，按 Agent 标记归属。只读挂载不涉及宿主目录、Docker socket 或其他 Agent。普通镜像仍只挂载工作区。

一次性写入容器使用同一受信镜像，仅挂载配置卷，不接触目标工作区。以 UID 0 写 root 所有、0444 的普通文件，移除全部 capabilities，禁提权、禁网、根只读。只传 snapshot。卷内加锁、同目录原子替换，内容一致时不改文件。执行目标容器内 --load 并复核容器 ID 和启动时间。确认前拒绝或断开时写入端恢复原文件，首次失败移除候选。原生生成文件属于工作区派生内容，不能作为回执。验证失败须排障并重新加载后才能放行业务。

数据库提交和 Docker 文件替换无法组成同一事务。主机崩溃、提交失败、连接异常时不得推定已安装或已回退，先核实容器与当前授权，再按当前发布重试并取得新回执。重建保留 /workspace，移除旧配置卷，新卷为空。恢复清单及历史工作区均不能授权重发。启停、重建和发布须走同一托管调度锁。

## 定向验收

使用空白独占 Linux Docker 引擎和专用临时 PostgreSQL 集群。设置 ZAGENT_SOCKET、DOCKER_HOST、PGHOST、PGPORT。预先在引擎主机按 [#42](runtime.md) 运行 `tests/runtime/volume.sh a40probe 256`，将该空白 ext4 卷根属主初始化为镜像中的 10001:10001。不要复用已有业务卷。

```sh
docker build -t za40:base adapters/freehand
docker build -t za40:install - < internal/sandbox/freehand.Dockerfile
docker image inspect -f '{{.Id}}' za40:install
createdb za40test
PGDATABASE=za40test ZAGENT_INSTALL_TEST=1 go test -count=1 -race -v ./internal/sandbox -run '^TestFreehandInstall$'
dropdb za40test
```

2026-12-17，Go 1.26.6、PostgreSQL 18.4、Colima Linux arm64、Docker 29.5.2、Freehand 0.1.5 实测。独立 inspect、文件和 SQL 回读核对只读挂载、属主、模型、摘要和版本。错归属、错镜像、错模型、错摘要、错误框架版本、并发调度锁、隔离标记和旧版本均拒绝。原生 AGENTS.md 被替换为指向 /dev/null 的链接后加载失败，旧快照与安装版本保留。相同内容重排键后 inode 不变。重建后旧卷消失，旧模型不匹配时仍为空，重新提供匹配当前模型的发布后加载成功。

使用合成配置，模型参数由验收端独立提供。未接 D 的管理发布、真实 #41 选模和撤权链、渠道并发准入或 appliedVersion 登记。未发送模型请求，未验证生产、计费或主机断电。#40 保持开放。
