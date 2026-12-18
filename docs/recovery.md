# #52 快照、停用归档与离线灾备

恢复的 `tool:` 计划只核对已有批次，不据此创建新的定时或事件任务。受保护的操作须由受信宿主通过 `ZAGENT_TOOL_GATE_SOCKET` 核对当前授权和执行状态。缺少核验服务时保持阻塞，不重放历史操作。


依据 [#21 决策](https://github.com/hansonyu183/zagent/issues/21#issuecomment-7793661931)。只在受信宿主启用。管理服务、pg_dump 和恢复工具使用相同的标准 PG 环境变量。准备 Docker CLI、匹配服务器的 PostgreSQL 客户端、restic 与私有、空间充足的加密临时盘。临时目录含明文，限制宿主访问，进程意外中断后检查并清理遗留暂存目录。

## 部署

给每个目标分别生成独立随机口令，文件权限 0600，至少 32 字节。与备份数据分开保管，另存离线恢复材料。每个仓库独占，分别用 `restic -r "$REPO" -p "$KEY_FILE" init` 初始化。恢复时不再次初始化。NAS 使用已挂载的专用目录，核实挂载源。S3 兼容端使用 s3:https:// 地址和宿主专用的受限凭证。禁止在仓库地址内拼入凭证。

设置 ZAGENT_BACKUP_CONFIG 指向受控 JSON 文件，并设置 [沙箱环境](runtime.md)。以下为示例路径。

```json
{
  "targets": [
    {"repo":"/backup/primary","passwordFile":"/secure/primary"},
    {"repo":"/mnt/secondary/zagent","passwordFile":"/secure/secondary"}
  ],
  "assets":"/srv/zagent/portable",
  "before":{"rebuild":true,"upgrade":true,"restore":true,"destroy":true,"framework":true},
  "schedule":{
    "daily":{"every":"1 day","keep":"30d"},
    "weekly":{"every":"1 week","keep":"84d"},
    "monthly":{"every":"1 month","keep":"12m"}
  }
}
```

- assets 只放经过审查的可移植配置与工具库文件，禁止放入凭证、原始登录态、真实连接串、链接、挂载点和备份仓库。基础镜像必须无密钥，包括历史层。不要把令牌混在普通文件或任务说明里。系统按路径隔离，不能自动识别任意正文里的秘密。
- 在 /workspace 持久化工作、记忆、历史对话、软件、依赖、Skills、脚本及工具配置。原生对话应先导出为去登录态的持久记录。登录、浏览器缓存、临时文件和密钥目录等排除规则见 internal/recovery/environment.go。拒绝非常规条目和链接，旧版容器有未跟踪的系统层改动时阻止备份与释放。优先使用只读根和独立配额卷。
- 省略 schedule 使用示例周期和期限。every 使用 PostgreSQL 间隔，keep 使用 restic keep-within。显式 null 停止周期任务，保留停用归档。后台每两秒检查，到期执行一次，首次会创建三类基线。每日按内容增量去重，周、月和手动备份强制重读，均可独立恢复。按目标、类型对最近一次快照计算保留窗口。手动快照由管理员删除，交接与停用归档永久保留。
- 每个目标写入后恢复到临时目录，校验文件内容并独立比对清单摘要。停用和交接还要求所有目标整仓数据校验通过。任一失败不释放原容器。失败尝试在个别仓库可有残留快照，以 recovery_log 成功记录为准。管理 API 使用管理会话和审计，定时任务由宿主执行。备份串行，遇到 409 先核对操作和状态。
- 未配置不注册备份服务。启用后停用事件由数据库触发器持久入队，管理服务中断时保护仍在，恢复服务后继续。不得靠移除配置取消保护。

## 管理与恢复

[OpenAPI](../contracts/recovery.yaml) 对应 `zagentctl recovery ACTION`。本机管理员设置 ZAGENT_OPERATOR=admin，使用 [管理服务](management.md) 的登录规则。标准输入首行为管理员密码，第二行为 JSON。失联先查操作编号和状态，勿盲目重试。

| 动作 | 输入和行为 |
| --- | --- |
| manual、daily、weekly、monthly | 空对象备份平台库、assets、受管容器的工作区与基础镜像。manual 可指定 agent 做单体备份。回执按目标顺序给出 snapshot_id 与新增数据量 |
| list、forget | target 从 0 起算。forget 另传完整 snapshot，只删除该目标手动快照 |
| handover、before | 整体转交须先用 handover 指定 agent，成功后才可继续。框架切换由上层调用 before 并传 reason=framework、agent。管理端重建、升级、历史恢复与销毁按配置自动快照。跨线调用方须各自联验 |
| tick、status、archive | tick 对账。status 传 agent。停用提交后禁止唤醒，pending 进入归档，失败转 failed 并保留环境，修复后用 archive 传 agent 重试。正常空闲停止不触发 |
| restore | 指定 agent、target、snapshot。仅允许未运行、无现有容器且有归档或灾备保护的停用对象。使用当前受信镜像、原资源参数、空白卷和历史工作区创建停止的容器。恢复只写工作区，身份、凭证、任务、审批与授权不回写。管理员核验当前绑定及权限后通过原治理入口启用 |
| destroy | 指定 agent，移除停止的运行环境和匿名卷，不删除 Agent 与平台数据。配额卷由独立宿主管理，须安全隔离旧盘并提供同规格全新空卷，禁止覆盖或混合数据 |
| impact、delete | 已停用归档且无容器时先 impact 查看影响。十分钟内用相同 agent 和返回的 Confirm 作为 confirm 二次确认。影响变化、仍有身份预留、被负责对象或计费引用时拒绝。保留永久归档、业务及管理审计，禁止复用已删除编号 |

## 整机恢复

先隔离目标，停止接入与任务执行。准备独立的 PostgreSQL 实例、仓库配置和分开保管的目标口令。选择已验证的整机快照。命令只接受新目录和新库，失败保持离线，保留现场，下一次使用其他新名称。

```sh
go run ./cmd/zagent-recovery -target 0 -snapshot "$SNAPSHOT" -dir "$NEW_DIR" -db za_restore_trial
```

平台恢复会隔离全部 Agent，保留原属主和渠道身份用于比对。旧权限、密钥和确认不能直接复用。重新放行前应冻结旧执行端，逐项比对当前平台身份与权限。工具凭证由各工具独立恢复。

### 逐项解除隔离

恢复库使用原始快照 ID 作为核对依据。必须先隔离旧执行端，确保任务不会双跑。另备一份同一 PostgreSQL 实例上的权威当前状态库，使用只读事务核对，不能拿旧快照自证当前授权。缺少可信当前状态时继续隔离，不执行以下命令。恢复操作由受信宿主管理员完成。

```sh
go run ./cmd/zagent-recovery -db za_restore_trial -snapshot "$SNAPSHOT" -current "$CURRENT_DB" -agent alpha
# 通过管理接口恢复工作区，核对当前绑定，重新授予权限并明确启用后，再逐计划执行
go run ./cmd/zagent-recovery -db za_restore_trial -snapshot "$SNAPSHOT" -current "$CURRENT_DB" -agent alpha -plan watch
```

逐项核对工具版本、审计、任务结果与 assets。核对镜像来源和摘要后可用 docker image load 导入独立引擎，重新配置 ZAGENT_IMAGE 和密钥。先按当前权威目录重建身份、负责人及组织关系，复核撤权、旧审批与已转出任务，再按 Agent 从目标仓库 restore。原工具按现行权限重新部署。禁止将原始配置、旧凭证或旧权限直接投入服务。PostgreSQL 与各工作区按顺序采集，整机一致性演练需先停止业务写入，核对在途结果。

恢复后的 tool: 计划须由可信工具通过 ZAGENT_TOOL_GATE_SOCKET 验证快照、实例、批次和尝试号。缺少核验端时保持隔离，不放行。独立操作不恢复旧批准。

## #29 自动化验收

仅在独占空闲引擎和空白测试 PG 集群，使用合成数据、随机测试口令、私有 TMPDIR 和空闲端口 18852、18853。用 [A1](sandbox.md) 的 Alpine minirootfs 导入测试镜像。

```sh
docker -H "unix://$ZAGENT_SOCKET" import --change 'CMD ["sleep","infinity"]' "$ROOTFS" za52:alpine
ZAGENT_RESTIC_TEST=1 go test -count=1 -race ./internal/recovery
ZAGENT_IMAGE=za52:alpine python3 -B tests/recovery/acceptance.py
```

2026-12-17 在 macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、Alpine 3.22.2、restic 0.20.0 验证。两套独立本地仓库，错钥失败，全量后增量新增数据减少。回填 45 天前的测试快照，清理过期日备，保留手动和永久归档。破坏第二仓库数据包后独立读取原容器文件、停用标记与唤醒拒绝。修复后校验通过才释放。历史恢复后治理复核返回 403，登录态与临时文件未恢复。独立 SQL 核对新库、历史任务和工具库。九个原批次全部留在历史区，启用后在线队列仍为空。选定计划核权后放回一个排队、一个待批及三个待核实批次，并保留两条终态去重记录。旧回复、重复事件均返回 409，已处理的历史待批不回退。另核对销毁、影响预览与二次确认。

### #52 本地仓库与 HTTPS S3 兼容仓库

在仓库根目录使用一次性空白 Docker 引擎，将 ZAGENT_SOCKET 指向该引擎的专用 Unix 套接字。准备私有临时目录 TMPDIR、已缓存的 Go 依赖、Python 3、PostgreSQL 服务端与客户端、OpenSSL 3、restic 和 VersityGW。临时目录所在文件系统须支持扩展属性。仅用普通用户运行。

```sh
GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" python3 -B tests/recovery/s3.py
```

脚本创建私有 PostgreSQL 集群（仅 Unix 套接字）、本机回环随机端口的管理服务和 VersityGW 单账户实例。服务使用临时证书、随机 S3 签名凭证和两个独立仓库口令。restic 通过 RESTIC_CACERT 校验证书，端点固定在回环地址。脚本结束时停止进程并删除临时数据。

2026-12-17 使用 macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、VersityGW 1.12.0 和 restic 0.20.0 实测。管理接口手动备份后，独立 restic 查询核对两个快照 ID，互换解密口令均被拒绝。修改合成文件后以错误 S3 签名密钥再次备份，本地有两份快照，对象端仅一份，接口与审计返回 503，recovery_log 只保留第一次成功回执。移走本地仓库、删除本地口令、源文件与源库后，zagent-recovery 从目标 1 恢复到新目录和新库，64 KiB 文件 SHA-256 匹配，SQL 核对快照来源及停用隔离状态。此轮仅覆盖平台库和 assets 的本机 S3 协议路径，未验证容器工作区、独立故障域、异机、NAS 或真实云存储。

### 历史快照与 Freehand 生效登记（#52）

历史归档保留原生派生文件供离线核对。恢复到容器时跳过由适配器生成的 `.freehand/config.json` 和 `.freehand/AGENTS.md`，避免原生框架在发布前读到旧模型、设置和指令。工作区根目录的 AGENTS.md 等普通工作文件仍恢复。平台库白名单不导入模型密钥、模型选择、指令、框架配置、安装与加载登记。清单中的容器 ID 仅供历史核对。

恢复期间保持渠道、任务和模型调用隔离。重新核实身份、绑定和启用后，唤醒仅用于维护。按当前授权配置模型、指令和框架，执行[受信发布](freehand-install.md)，核对新容器、摘要和加载回执，等待治理事务提交并回读当前生效版本后再开放业务。仅凭启用、模型预留或相同版本号均不能判定已生效。

### 可写根的 Docker init 挂载点（#52）

托管沙箱启用 `--init`。可写根备份在排除工作区挂载点后，只接受空差异或完整的 Docker init 差异。传统布局为 `C /sbin` 和 `A /sbin/docker-init`。合并 /usr 的布局为 `C /usr`、`C /usr/sbin` 和 `A /usr/sbin/docker-init`。仅有父目录变化、替换文件或额外系统层改动均拒绝备份。

在一次性空白引擎设置 ZAGENT_SOCKET 和 DOCKER_HOST，准备本地 Go 依赖、Python 3、PostgreSQL、restic 和私有 TMPDIR。直接构建原镜像，不预置挂载点。

```sh
docker build -t za52init:base adapters/freehand
LC_ALL=C GOPROXY=off ZAGENT_IMAGE=za52init:base python3 -B -m tests.recovery.docker_init
```

2026-12-17，Docker 29.5.2、Freehand 0.1.5、PostgreSQL 18.4、restic 0.20.0。原镜像复现手动备份 409。修复后同镜像备份成功，独立恢复快照并从工作区归档读回合成文件。沙箱用户另写 /opt/zagent/untracked 后返回 409，原文件仍可读，仓库未新增快照。

### 独立 Agent 历史归属核对（#52）

使用空白专用 Docker 引擎，设置 ZAGENT_SOCKET 指向该引擎。准备本机缓存的 Go 依赖、PostgreSQL、Python 3、restic 和私有 TMPDIR。脚本创建仅监听临时 Unix 套接字的数据库、回环管理服务、随机密钥和本地仓库。只验证平台数据，不创建工作容器。

```sh
GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" python3 -B tests/recovery/owner.py
```

通过治理 API 创建同属一人的三个独立 Agent，分别通过调度入口生成一个未取消的排队批次。手动加密备份后停止源管理服务。当前没有负责人变更 API，仅在测试权威库通过 SQL 改变 owner_id，保持启用状态和调度策略不变。每次核对期间冻结源库，不启动执行端。用 zagent-recovery 恢复到新库，分开核对身份、启用、计划放行和实际领取。

本项只验证 [#21](https://github.com/hansonyu183/zagent/issues/21) 的恢复端隔离。核对与调度控制命令由受信宿主执行，不代表原负责人登录。未覆盖 [#57](https://github.com/hansonyu183/zagent/issues/57) 的人员转交、旧用户会话授权、任务接收确认、审批权迁移、工作区移交或异机恢复。

2026-12-17 本机 PostgreSQL 18.4、restic 0.20.0、Docker 29.5.2 实测。三批历史记录均为 queued。备份后换负责人，身份核对拒绝，启用返回 409，仍停用且隔离，领取返回 403。另一组先核实身份、启用并重新分配调度权限，再变更权威库负责人，计划放行拒绝，领取为空。两次拒绝后所有放行时间仍为空，在线计划和批次均为零。归属不变的对照经核权放行，只有原批次 3 进入第 2 轮 running。

### #52 新虚拟服务器从唯一 S3 目标恢复

在新机准备仅当前用户可访问的 /tmp/za52-target。按仓库相对路径复制 tests/recovery 下的 new_server.sh、new_server.py、isolated.py、acceptance.py 及 tests/tools/acceptance.py。bin/ 下放置 Linux arm64 restic、zagent 与 zagent-recovery。仅传程序与测试代码。源端在仓库根目录运行以下命令，ZA52_SSH_CONFIG 指向专用虚拟机生成的 SSH 配置，ZAGENT_SOCKET 和 ZAGENT_IMAGE 分别为源端专用引擎套接字和受信镜像完整 ID。

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$KIT/" ./cmd/zagent ./cmd/zagent-recovery
# 将上述二进制与 restic 放入新机 bin/ 后执行
GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" python3 -B tests/recovery/s3_workspace.py
```

[新机](../tests/recovery/new_server.sh)在无网络 PostgreSQL 容器内初始化独立库。原生客户端经 docker exec 运行，管理及恢复进程在新机上使用私有 Unix 套接字。[验收程序](../tests/recovery/new_server.py)先检查默认隔离，再导入当前身份到独立核对库。核对本人后删除第一次解出的 alice.tar，再由管理恢复接口从 S3 填充全新容器。配置指可移植的无密钥 settings.json；历史身份、模型与框架生效登记仍按上文隔离。

此项覆盖新虚拟服务器，未验证异地物理机、NAS、真实云或生产恢复时间。现有调度验收核对旧轮次拒绝、已取消及已完成任务不再执行，归属验收核对负责人变更后拒绝放行。
