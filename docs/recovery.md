# #52 快照、停用归档与离线灾备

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

在同一事务导入和隔离。平台库仅导出已核定的持久表数据，其他表只保留结构。历史治理授权、OIT 绑定、平台密钥和旧审批不导入。停用所有 Agent，清空旧账套、操作员与工具安装绑定，保留负责人编号供身份比对，关闭常驻。原计划和所有批次原样存入 recovery_plans 与 recovery_batches，清空调度器的在线表。保持独立 Agent 类型并隔离身份。历史删除标记禁止编号复用。历史文件和单体 history.json 仅供受控核查。恢复出的 platform.dump 不得直接导入在线库。

### 逐项解除隔离

恢复库使用原始快照 ID 作为核对依据。必须先隔离旧执行端，确保任务不会双跑。另备一份同一 PostgreSQL 实例上的权威当前状态库，使用只读事务核对，不能拿旧快照自证当前授权。缺少可信当前状态时继续隔离，不执行以下命令。恢复操作由受信宿主管理员完成。

**OIT 计划放行前**，先部署下述[离线 AB 门禁](#恢复后的离线-ab-门禁)，由[受信工具服务](oit-identity.md)核对当前账套、操作员及所需授权。冻结当前库前先核对已有离线授权，确认上游 revoked 时通过 Stop 清理失效绑定。仅在线绑定不代表可离线执行。即使 GrantStatus 返回 active，仍需针对具体业务操作核实当前权限。拒绝、缺失、状态不一致或无法核实时，相关步骤保持暂停，不执行对应放行命令。不得以重放业务写入核实权限，不向恢复命令交付工具密钥。

```sh
go run ./cmd/zagent-recovery -db za_restore_trial -snapshot "$SNAPSHOT" -current "$CURRENT_DB" -agent alpha
# 通过管理接口恢复工作区，核对当前绑定，重新授予权限并明确启用后，再逐计划执行
go run ./cmd/zagent-recovery -db za_restore_trial -snapshot "$SNAPSHOT" -current "$CURRENT_DB" -agent alpha -plan watch
```

第一步要求当前对象启用、原归属和身份一致，涉及 OIT 时还要求当前平台库主绑定标记为 active。按当前部门恢复，之后重新关联和绑定。负责人、操作员或账套变化时保持隔离。启用本身不会派发任务。第二步逐计划检查身份、双方调度和资源许可，拒绝已取消、缺少、变更和重复放行的计划。核对期间冻结两端管理变更，避免基线漂移。只恢复历史与当前都存在且未结束的批次，使用当前计划游标。原批次号不变，增加领取轮次，旧回复失效。终态事件保留去重记录，当前仍待批的保持等待，结果未知优先走 [#47 的核实流程](scheduler.md)，无法确认继续搁置。已转出计划必须在权威库标记取消或移除。未纳入此快照的新任务另行核对。事件和条件计划的批次去重集合若已变化，整项继续隔离。

逐项核对工具版本、审计、任务结果与 assets。核对镜像来源和摘要后可用 docker image load 导入独立引擎，重新配置 ZAGENT_IMAGE 和密钥。先按当前权威目录重建身份、负责人及组织关系，复核撤权、旧审批与已转出任务，再按 Agent 从目标仓库 restore。原工具按现行权限重新部署。禁止将原始配置、旧凭证或旧权限直接投入服务。PostgreSQL 与各工作区按顺序采集，整机一致性演练需先停止业务写入，核对在途结果。

## #29 自动化验收

仅在独占空闲引擎和空白测试 PG 集群，使用合成数据、随机测试口令、私有 TMPDIR 和空闲端口 18852、18853。用 [A1](sandbox.md) 的 Alpine minirootfs 导入测试镜像。

```sh
docker -H "unix://$ZAGENT_SOCKET" import --change 'CMD ["sleep","infinity"]' "$ROOTFS" za52:alpine
ZAGENT_RESTIC_TEST=1 go test -count=1 -race ./internal/recovery
ZAGENT_IMAGE=za52:alpine python3 -B tests/recovery/acceptance.py
```

2026-12-17 在 macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、Alpine 3.22.2、restic 0.20.0 验证。两套独立本地仓库，错钥失败，全量后增量新增数据减少。回填 45 天前的测试快照，清理过期日备，保留手动和永久归档。破坏第二仓库数据包后独立读取原容器文件、停用标记与唤醒拒绝。修复后校验通过才释放。历史恢复后治理复核返回 403，登录态与临时文件未恢复。独立 SQL 核对新库、历史任务和工具库。九个原批次全部留在历史区，启用后在线队列仍为空。选定计划核权后放回一个排队、一个待批及三个待核实批次，并保留两条终态去重记录。旧回复、重复事件均返回 409，已处理的历史待批不回退。另核对销毁、影响预览与二次确认。

同机新库、目录与容器演练不覆盖真实新服务器、独立磁盘故障域、NAS、云存储、生产容量和恢复时限。该轮未联验 OIT、跨人移交、真实审批、框架切换及业务系统撤权，合成待批和取消记录仅验证调度隔离。

### #52 本地仓库与 HTTPS S3 兼容仓库

在仓库根目录使用一次性空白 Docker 引擎，将 ZAGENT_SOCKET 指向该引擎的专用 Unix 套接字。准备私有临时目录 TMPDIR、已缓存的 Go 依赖、Python 3、PostgreSQL 服务端与客户端、OpenSSL 3、restic 和 VersityGW。临时目录所在文件系统须支持扩展属性。仅用普通用户运行。

```sh
GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" python3 -B tests/recovery/s3.py
```

脚本创建私有 PostgreSQL 集群（仅 Unix 套接字）、本机回环随机端口的管理服务和 VersityGW 单账户实例。服务使用临时证书、随机 S3 签名凭证和两个独立仓库口令。restic 通过 RESTIC_CACERT 校验证书，端点固定在回环地址。脚本结束时停止进程并删除临时数据。

2026-12-17 使用 macOS arm64、Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、VersityGW 1.12.0 和 restic 0.20.0 实测。管理接口手动备份后，独立 restic 查询核对两个快照 ID，互换解密口令均被拒绝。修改合成文件后以错误 S3 签名密钥再次备份，本地有两份快照，对象端仅一份，接口与审计返回 503，recovery_log 只保留第一次成功回执。移走本地仓库、删除本地口令、源文件与源库后，zagent-recovery 从目标 1 恢复到新目录和新库，64 KiB 文件 SHA-256 匹配，SQL 核对快照来源及停用隔离状态。此轮仅覆盖平台库和 assets 的本机 S3 协议路径，未验证容器工作区、独立故障域、异机、NAS 或真实云存储。

### #52 隔离 OIT 绑定撤销后恢复

在专用空白 PostgreSQL 集群上设置 PGHOST 为私有套接字目录，指定 PGPORT、私有 TMPDIR，确认回环端口 39552 空闲。本机 OIT_SRC 指向已有 oit-go 源码，默认 ../oit-go。执行 `GOPROXY=off tests/oit/identity.sh recovery`。脚本复用 [#66 合成账套](oit-identity.md)，生成临时调用密钥，源库和恢复库分别使用随机密封密钥。只运行平台库快照与恢复隔离段，直接使用 pg_dump 文件的 SHA-256 标识本次导入，未经过 restic 仓库。

2026-12-17 在 macOS arm64、Go 1.26.6、PostgreSQL 18.4、oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20 实测。快照时四个主绑定均有有效离线授权，各有一个排队批次。随后通过 OIT 绑定服务分别撤权、停用、解绑，保留一个合法对照。恢复至新库后独立回读如下。

- 当前库三条失效绑定密文已清空，oit-go 状态 API 均返回 revoked，授权库三条已撤销、一条仍有效。新库无绑定及策略分配，四个批次保留在隔离区。三者身份核对、启用、计划放行及指定账套读取均被拒绝。
- 合法对照核对身份后仅重新关联仍不能启用。本人重新登录后完成绑定和显式授权，随后启用成功，缺少当前策略时放行失败。重新配置与原来相同的测试权限后，在线计划和批次仍为零，领取为空。独立登录 API、west 账套 SQL 和工具离线查询的 AB-1 金额一致。逐计划核对放行后仅领取一个原批次，轮次为 2，其余三者仍隔离。
- 单独收回 east 的 AB 读权，GrantStatus 仍为 active，工具返回 ErrDenied 且无数据。另对合法对照直接调用 oit-go 撤销，状态 API 和授权库均确认撤销，源库和首次恢复库仍为 active 且有密文，两端离线读取均返回 ErrOffline。再次导入同一历史库，身份核对能通过，本人仅在线绑定并启用后仍不能离线读取。由受信工具执行 Stop 再核对，计划放行被拒，放行时间为空，在线批次为零。

**#79 当时未通过的反例**。在隔离副本上跳过上述工具核对，直接执行计划放行，实际返回成功，SQL 回读原批次为 queued。未启动执行端，未发生业务写入。当时 Reconcile 仅读取冻结的当前平台库，无法独立证明上游授权和业务权限。受信工具核对后的拒绝不计为自动拦截通过。未覆盖真实异机、跨人移交、真实审批或业务写入，#52 保持开放。

### 恢复后的离线 AB 门禁

仅覆盖恢复的 `tool:oit` 计划，操作固定为 [#80 的 identity-ab-v1 离线 AB 按号只读](oit-offline-ab.md)。授权单位是本次恢复、计划、批次、发生标识和下一领取轮次。OIT 身份下未声明资源或仅声明调度权限的历史计划、未支持的 `operation:oit:*` 均不放行。不可改写资源名来绕过核验。其他资源仍走原平台策略。工具、数据库及宿主账号仅供受信运维使用，不能授予渠道、沙箱或任务作者。

1. 隔离恢复并核实身份，在恢复库重新绑定和显式授权。为每个恢复库使用一个独立的宿主私有目录（同一受信系统账号所有、0700，受信父目录）。恢复、调度和工具进程分别配置同一个绝对 Unix 套接字路径 `ZAGENT_AB_SOCKET`。三个进程不要共享密钥环境。只在独立工具进程中按原绑定服务配置 `OIT_URL`（受信本机 oit-go）、`OIT_DELEGATION_KEY` 和 `ZAGENT_OIT_SEAL_KEY`（恢复库当前 32 字节密封密钥的十六进制表示）。工具进程的 PGDATABASE 指向恢复库，启动 `go run ./cmd/zagent-ab-check`。不向恢复或调度进程传入工具密钥、会话或单据内容。
2. 仅受信管理员根据当前权威业务记录逐项核实操作、账套、操作员及单号。在恢复库登记下面的目标。禁止从任务正文、主账套、旧快照或在线会话推断。每次导入会生成独立的 recovery_source.instance，旧登记不随备份导入。核对快照、计划、批次 ID 与 occurrence，确认未取消、转出或完成。第一次可领取轮次为历史和当前 attempt 较大值加 2（恢复隔离加 1，领取再加 1）。后续重试按当时的 attempt 加 1 独立核实登记。不能复用旧轮次或更换原业务目标。冻结登记和管理变更，撤销及状态变化仍以工具实时校验为准。

```sql
-- 在专用恢复库使用 psql 绑定经独立核对的参数，核实恰好插入一行。
INSERT INTO recovery_ab_targets(instance,agent,plan,id,occurrence,attempt,ledger,operator,number)
SELECT s.instance,h.agent,h.plan,h.id,h.original->>'occurrence',
       :'next_attempt'::integer,:'ledger',:'operator',:'number'
FROM recovery_source s JOIN recovery_batches h USING(snapshot)
WHERE s.instance=:'instance'::uuid AND s.snapshot=:'snapshot'
  AND h.agent=:'agent' AND h.plan=:'plan' AND h.id=:'batch'::bigint
  AND h.original->>'occurrence'=:'occurrence';
```

3. 用上文逐计划命令放行。每个未终结的对应批次均须核实，缺少目标、服务异常、状态不明或任一非 allow 结果都会回滚整次放行。计划未放行时没有在线批次。已放行后，调度器在候选唤醒和领取时分别发起新请求。只有私有通道返回与本次随机挑战、阶段和全部标识一致的明确 allow 才可继续。没有可转交的许可，领取不会复用放行结论。撤权后未领取的批次保持原状态，不发给客户端。新周期和新事件缺少本次历史核对依据，保持暂停。已交付的工作无法通过领取检查追回，实际执行仍须实时核权。

**#79 复验**。同一隔离命令 `GOPROXY=off tests/oit/identity.sh recovery` 增加独立工具进程。2026-12-17 使用本机未修改的 oit-go d323679、PostgreSQL 18.4、Go 1.26.6。仅上游撤销时授权库记录已撤销，本地仍 active 且保留密文，放行被拒，released_at 为空且在线计划和批次均为零。另一副本先放行再撤权，领取为空，SQL 仍为 queued、attempt 1、无租约。合法对照独立 API、SQL 和工具金额一致，原批次领取为第 2 轮。重试缺少第 3 轮登记时未交付。错恢复实例、轮次、操作员、账套、单号、服务缺失、业务撤权和仅在线绑定均拒绝。另用 `go test -race ./internal/abgate` 验证旧响应及标识错配被拒，仅作传输层测试。未验证其他单据、写入、真实异机或跨人移交，#52 保持开放。

### 历史快照与 Freehand 生效登记（#52）

历史归档保留原生派生文件供离线核对。恢复到容器时跳过由适配器生成的 `.freehand/config.json` 和 `.freehand/AGENTS.md`，避免原生框架在发布前读到旧模型、设置和指令。工作区根目录的 AGENTS.md 等普通工作文件仍恢复。平台库白名单不导入模型密钥、模型选择、指令、框架配置、安装与加载登记。清单中的容器 ID 仅供历史核对。

恢复期间保持渠道、任务和模型调用隔离。重新核实身份、绑定和启用后，唤醒仅用于维护。按当前授权配置模型、指令和框架，执行[受信发布](freehand-install.md)，核对新容器、摘要和加载回执，等待治理事务提交并回读当前生效版本后再开放业务。仅凭启用、模型预留或相同版本号均不能判定已生效。

在一次性空白引擎上按[安装验收](freehand-install.md#定向验收)准备镜像和专用 PostgreSQL，卷改用 `tests/runtime/volume.sh a52cfg 256`，同样初始化卷根属主。另需 restic、本机只读 oit-go 源码和空闲的本机 39526 端口。执行 `ZAGENT_IMAGE=$(docker image inspect -f '{{.Id}}' za40:install) tests/oit/identity.sh configuration`。用例创建临时密钥、仓库和合成账套，清空本次生成的源文件后复用专用卷。结束后丢弃测试卷。

2026-12-17 本机隔离实测使用 PostgreSQL 18.4、restic 0.20.0、Docker 29.5.2、Freehand 0.1.5 和 oit-go d323679。整机快照后撤销旧模型密钥，导入新库并恢复工作区。重新绑定和启用仍无法沿用旧授权预留模型或加载旧配置。新旧期望版本均为 1，旧容器发布被拒绝，当前发布前未确认，成功后核对原生文件与两张回执表。未接入在线流量、付费模型或异机。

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

沿用上面的 HTTPS S3 夹具。源端使用独占空引擎、原版 adapters/freehand 镜像、本机只读 OIT_SRC 和空闲的 127.0.0.1:18737。PATH 中的本地 Go 须满足两个项目的版本。另建名为 za52dr 的一次性 Colima Linux arm64 虚拟机，不挂载宿主目录、不自动转发端口。使用自己的空盘、内核和 Docker 引擎，只预装受信 PostgreSQL 18 Alpine 镜像并标记为 za52:pg。不要预装业务镜像。测试后销毁两套引擎和临时盘。

在新机准备仅当前用户可访问的 /tmp/za52-target。按仓库相对路径复制 tests/recovery 下的 new_server.sh、new_server.py、isolated.py、acceptance.py 及 tests/tools/acceptance.py。bin/ 下放置 Linux arm64 restic、zagent 与 zagent-recovery。仅传程序与测试代码。源端在仓库根目录运行以下命令，ZA52_SSH_CONFIG 指向专用虚拟机生成的 SSH 配置，ZAGENT_SOCKET 和 ZAGENT_IMAGE 分别为源端专用引擎套接字和受信镜像完整 ID。

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o "$KIT/" ./cmd/zagent ./cmd/zagent-recovery
# 将上述二进制与 restic 放入新机 bin/ 后执行
GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)" python3 -B tests/recovery/s3_workspace.py
```

[源端](../tests/recovery/s3_workspace.py)通过真实 oit-go 登录及绑定合成用户，登记 receipt 工具和测试策略，核对调用策略允许。手动备份只配置 VersityGW 仓库。删除源容器及匿名卷，独立查询对象快照。SSH 仅在回环转发 HTTPS。合成恢复口令、临时证书、S3 访问材料及冻结当前身份数据通过 SSH 标准输入单独交付。身份数据仅含当前治理对象、OIT 对象和无密文绑定，从停写后的当前库导出，不从历史快照复制。

[新机](../tests/recovery/new_server.sh)在无网络 PostgreSQL 容器内初始化独立库。原生客户端经 docker exec 运行，管理及恢复进程在新机上使用私有 Unix 套接字。[验收程序](../tests/recovery/new_server.py)先检查默认隔离，再导入当前身份到独立核对库。核对本人后删除第一次解出的 alice.tar，再由管理恢复接口从 S3 填充全新容器。配置指可移植的无密钥 settings.json；历史身份、模型与框架生效登记仍按上文隔离。

2026-12-17 在同一物理 Mac 上的两个独立 Linux 虚拟机引擎实测。源平台 PostgreSQL 18.4，目标 Ubuntu 24.04、PostgreSQL 18.7，Docker 29.5.2、Freehand 0.1.5、VersityGW 1.12.0、restic 0.20.0、oit-go ea08acb。快照 c5569a1e6d64。新库来源一致，用户停用、未核权、调度非活动且非常驻，绑定和旧策略分配均为空。工具版本摘要、工具包文件、可移植配置及原镜像 ID 一致，断网独立运行 Freehand 版本检查通过。原策略检查由成功变为 403。核对后仍未启用，新容器保持 created，唤醒返回 409。独立复制 64 KiB 文件，SHA-256 为 ab3e339592009a231470c6986f1f619fd5daedebe934104c640b88201ad466e0，与源容器一致。

此项覆盖新虚拟服务器，未验证异地物理机、NAS、真实云或生产恢复时间。现有调度验收核对旧轮次拒绝、已取消及已完成任务不再执行，归属验收核对负责人变更后拒绝放行。协作审批和转交记录的联验见下文。

## AB 操作确认消费后的历史恢复（#52，依赖 #67 草稿）

2026-12-17，主线 7227bb3，macOS arm64、Go 1.26.6、PostgreSQL 18.4。查重范围包括 [#90 的平台重启](https://github.com/hansonyu183/zagent/pull/90)、[#67 的等待对账](https://github.com/hansonyu183/zagent/blob/a256123/docs/oit-entry.md)和本页离线 AB 门禁。本次只验消费完成后导入旧平台库。沿用 #90 的合成账套、真实 TestABEmployeeDelivery 和员工签发入口。临时合并树使用 [#67 a256123](https://github.com/hansonyu183/zagent/commit/a25612394440bf631de9cebcdcdf8471ac41049c)，oit-go 29df54019e8692fb668f0454d8875a0deccf6f7d 构建回读 vcs.modified=false。

在空白专用 PostgreSQL 集群设置 PGHOST=127.0.0.1、PGPORT、PGUSER、PGPASSWORD，ZA52_PORT 设为另一个空闲回环端口。TMPDIR 指向本轮短路径私有目录，OIT_SRC 指向本地已有的 oit-go 仓库。运行 `GOPROXY=off tests/recovery/operation.sh`，结束后销毁专用集群和临时目录。脚本从已提交的 HEAD 及上述 D 提交构建一次性副本，原检出不变。

- 同一 west/worker 的 AB-1 只读请求，按原执行键、确认 ID 先核对 waiting，再经员工测试入口签发同意并核对 approved。两处各调用一次 Service.dump。随后原库发放一笔结果，金额 22.50 与独立本人 API、账套 SQL 相符。确认状态 consumed，重放无数据。
- 原管理实例退出后，两份历史库分别以平台库导出文件的 SHA-256 标记快照，调用 restoreDatabase 导入不同的新库。恢复子进程没有工具密钥。两库 buyer 均停用并隔离，未保留身份、策略分配、执行记录或确认行。备份白名单只保留这两张操作表的结构。
- 分别对照当前库执行 Reconcile，使用新密封密钥、同一操作员重新登录、授权、关联、启用并重新配置确认策略。管理实例可用时，原确认 ID 和执行键调用 Consume 均返回 Conflict。按原键执行 -resume 和 -deliver 均返回 unavailable，未披露数据，也未补建记录。同参数重新发起请求，得到新执行键、新确认 ID 和未消费的 waiting。当前库仍为 consumed。waiting、approved 两个子测试均通过。

本项只核实数据库快照恢复后的只读操作确认隔离。未重复 restic、整机、性能或故障矩阵。未验证 [#51](https://github.com/hansonyu183/zagent/issues/51) 协作审批或 [#57](https://github.com/hansonyu183/zagent/issues/57) 实际转交。

### 协作审批快照隔离（#52 与 #122 草稿联验）

在专用回环 PostgreSQL 18.4 设置 PGHOST、PGPORT、PGUSER、PGPASSWORD 和空闲的 ZA52_PORT，运行 `tests/recovery/collaboration.sh`。脚本在临时目录合成当前提交与 [#122](https://github.com/hansonyu183/zagent/pull/122) 已审候选 `f47fd6e`，复用其合成 trial 账套、oit-go `505ba02` 登录和协作接口夹具。只运行带竞态检测的 TestCollaborationRollback。

- buyer 向 bob 的一条请求待批、一条已批准，向独立 Agent audit 的一条请求由当时负责人 bob 待审。分别通过 Review 和 Approved 核实范围后导出同一份平台库快照。
- 当前库拒绝第一条、撤销第二条。按 #122 夹具将 audit 负责人改为 alice，原待批 ID 仍在，bob 无法查看或批准，alice 可查看。恢复后按原 ID 查当前库并由独立 psql 回读，三条分别为 rejected、revoked、pending。前两条由 bob 决定并记录决定时间，只有 revoked 记录停止时间，待批无决定人或时间。
- 恢复库仅保留审批表结构，身份绑定为空且全部停用。对照当前库核实 alice、bob 和 buyer，用户重新登录绑定并启用，buyer 启用。audit 核对返回 Conflict，启用被隔离触发器拒绝。相同范围新申请可查看、仍待批，三个旧 ID 均不能查看或批准，原批准无法读取范围或再次撤销。

仅验证内部协作接口和平台库恢复，未验证人员渠道、业务执行或实际任务转交。负责人变化只用于核对审批权。实际转交见下文独立验收。

### 协作任务的调度和恢复门禁（#52 隔离组合）

本节固定 [#122 的 7c2cafc](https://github.com/hansonyu183/zagent/tree/7c2cafc5118fc98b41baf72e9e564dc3877b44ce)，上节的旧审批回放继续使用 f47fd6e。只在临时树组合 A 和 7c2cafc。主线未引入 D 包，在组合树执行 `cp tests/recovery/testdata/task.go internal/scheduler/` 和 `cp tests/recovery/testdata/task_test.go internal/recovery/`，用 `-tags collaboration` 构建。C/D 在新隔离库准备治理和 OIT 身份表后，依次执行 `scheduler.Schema`、`collaboration.Schema`、`scheduler.TaskSchema`。须在首次登记前完成。沿用 D 的 [RegisterTask](https://github.com/hansonyu183/zagent/blob/7c2cafc5118fc98b41baf72e9e564dc3877b44ce/docs/collaboration.md)，同一事务由触发器按原 agent、plan、occurrence 及本库批次号固定 UUID 到 scheduler_batches.collaboration_id。普通批次留空。未带标签的二进制拒绝带标记的批次。

- tick 和 claim 的事务对已登记批次分别调用 LockTask，核对 UUID、归属和暂停。领取写入时核对预期轮次和 UUID。等待、租约、权限、操作确认和业务核实仍遵循原规则。
- 历史恢复先隔离旧执行端并保持权威库静止。Reconcile 对照原批次、UUID 和轮次，在权威库只读事务用 CurrentTask 核对未完任务。缺失、错配、暂停或轮次倒退会阻止整份计划放行。恢复库不补登记。即使恢复计划通过核对，带 recovery_source 的库仍不能为已登记批次提供在线领取授权。跨库核对没有原子切换保证。
- 专用回环 PostgreSQL 18.4，合成治理与调度记录。在组合树的两个独立空库分别设置 PGDATABASE，执行 `ZA52_TASK_TEST=1 go test -tags collaboration -race -count=1 -run '^TestTaskGate$' ./internal/recovery` 和 `ZAGENT_QUEUE_TEST=1 go test -tags collaboration -race -count=1 -run '^TestQueue$' ./internal/scheduler`。同计划第一批暂停，第二批可领。暂停中的活动批次、登记丢失及唤醒后 UUID 错配均无法继续唤醒或领取。恢复拒绝暂停及缺登记的计划。合法对照保留 waiting 和 queued，轮次分别从 1、0 推进至 2、1，旧轮次回复返回 409。恢复库登记数为零，调度不放行。普通队列回归通过。

本项只验证调度决策和平台库恢复，未启动业务沙箱或执行审批。转交后原端隔离见下文。

### 转交生效和接收确认前后的历史恢复（#52 与 #125）

在专用空白回环 PostgreSQL 集群设置 PGHOST、PGPORT、PGUSER、PGPASSWORD 和空闲的 ZA52_PORT，OIT_SRC 指向本地 oit-go 检出，执行 [tests/recovery/transfer.sh](../tests/recovery/transfer.sh)。脚本仅在临时归档树组合 [#125 固定版本](https://github.com/hansonyu183/zagent/tree/f0be2ce0de19797f5d59e1f02ebdd3dbdda62008)（含 #122）及上节的 A 适配器，使用合成 trial 账套。主线不引入 D 的实现或外部路由。

2026-12-17，macOS arm64、PostgreSQL 18.4、oit-go 7c31386。A 基准 f4bc87c 上复现交接生效后旧端凭正确轮次仍能 resume，返回 200 并破坏接收所需的等待点。修复后调度在处理等待回复和重新核实时锁定原批次，复核已登记任务的归属和暂停。TestTransferHistory 带竞态检测通过。

- 在 bob 的两条待批和两条排队记录上导出同一份平台库快照。管理登录后经受保护的 Transfer 选中第一条待批及 move 排队任务，原用户提交返回 403，管理员提交成功。alice 批准第一条后，再以本人在线会话明确接收该等待任务。SQL 按交接、任务和审批原 ID 核对，确认前后负责人均为 alice，交接暂停由真转假。独立 psql 回读第一条由 alice 批准，第二条仍由 bob 待审，两批均保持 waiting。
- 原端能实际领取未选中的 keep，随后将其置为等待。确认前后原端回复已转出的同一等待批次均为 403，tick 和 claim 均无结果。另一个已转出的 move 在原库保持 queued、轮次 0，未接收。它与 keep 使用相同的已授权 tool:scheduler 资源，用于验证真实排队候选和恢复归属核对。仅调度权限的本人 review 计划还受既有 OIT 范围限制。
- 两个时点分别从转交前快照恢复到独立新库。按当前权威库核对 bob，重新登录、绑定、启用并重授相同调度权限。review 和 move 放行冲突，旧回复返回 409，唤醒及领取均为空。SQL 读到两项原 UUID 仍在历史区，任务、审批和交接权威表均空，唯一在线批次为 keep，保持 waiting、轮次 2。

本项覆盖 #52 的原端防复活。未验接收端业务续办、文件记忆迁移或原用户归档，仍由 #57 跟进。未将隔离组合视作 D 功能上线。
