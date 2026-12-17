# Freehand 会话增量读取与恢复验收草稿（#44）

## 私有宿主周期同步

Freehand 0.1.5 镜像内置[增量读取](../adapters/freehand/history.py)。重建镜像，在私有 Inbox 库安装 `freehand.Schema` 后执行独立的 `freehand.HistorySchema`。现有收件表、热态探测及平台库不增加字段。以下是部署接线，未默认启用。

1. 由受信宿主为已获准的本人 Agent 通过[现有调度](scheduler.md)登记周期计划，例如 `{"action":"plan","plan":"history","task":"sync","period":300}`。计划名及任务文本均不能授权。部署方须在受信宿主上保证采集期间原生会话与收件快照静止，运行锁只覆盖导出。将该计划已领取的运行批次交给 [channel.Freehand.SyncHistory](../adapters/channel/freehand.go)，传入受信计划所有者的已认证身份、批次 ID、attempt 和正文许可。入口复用本人探测、安装命令、当前绑定、入口和消息来源复核，睡眠未就绪时返回错误。外部消息仍由原签名入口处理。
2. [HistoryIndex.RunBatch](../adapters/freehand/sync.go) 经调度状态和进度核对运行轮次、权限和租约，不主动领取、不执行对账批次。按 #155 排除无原生会话的控制回执和旧偏好。对有新增轮次的会话，`HistoryPermit` 由可信内容策略按本人和原消息提供完整原生问题、回复的 SHA-256（包括附带上下文）。无法确认无凭证的内容不得签发许可。禁止由沙箱、请求参数或模型自行批准。运行入口持原生锁检查前缀，宿主写入前再次核权并比对两段正文。无推理调用。
3. 每个会话单独追加，问题、用量、原消息关联、全文索引和本段末轮游标同事务提交。回复沿用原收件记录。无新增时不导出。枚举成功后单个会话追加失败不会覆盖已提交记录，租约和上下文仍有效时继续其余会话。成功才报告 done。两库之间无原子提交，失败或回执不明时宿主须按原批次对账，不能认定已完成。队列不保存正文或原生 ID。
4. `HistoryIndex.Search` 按受信本人范围检索问题和回复，使用 PostgreSQL simple + GIN。命中再检查原消息、现权、偏好版本及正文许可，仅返回定位。后续引用须通过原有受信消费入口复核。保留失权历史，不向管理端开放直连。

定向验收用可导入 freehand-ai 0.1.5 的 Python 运行 `python3 -B -m tests.freehand.history_sync`。真实调度队列在临时 PostgreSQL 补出周期批次，合成会话文件经实际 Freehand 导出模块读取。核对首次、重复、增量、未许可正文拒绝、撤回许可后的检索和独立 SQL。身份和许可为合成输入。尚需部署方接入受信批次分发和内容许可，未验已安装宿主自动轮询、真实员工、备份恢复新表、管理端、中文分词和向量检索。下文记录早期分段验收，临时表和消费者只用于当时的样本。

## 持久来源与读取边界

| 位于 `.freehand/sessions/<完整 ID>/` | 已核实用途 |
|---|---|
| session.json、.state/meta.json | `session.info` 回读身份标识、轮数和状态。只取 done 或 idle |
| task.md | 无交互首条指令含环境及框架指令，用 `export.user_text` 剥离上下文。原生 Markdown 导出的标题未保留本例第二行 |
| log/journal.jsonl | `export.timeline` 处理原生事件与回退语义。首轮从模型调用开始，后续有用户事件 |
| transcript.json | 框架续聊使用的模型上下文，包含附加提示。不能整份送入同步记录 |
| revision、config.json | 现有运行入口的续接检查，配置或会话标识不作为授权依据 |

`read_delta` 每次重读可见历史，仅处理一轮一条用户指令、一次模型调用和一条完整回复的样本。进度由已读轮数与会话 ID、已读内容和用量的前缀摘要组成。重读同一进度无新增，前缀不匹配、历史缩短或文本未获准时拒绝本批。进度由调用方在成功消费后保存。这里只验证增量返回，读取成本仍随历史增长。原生导出可能省略异常事件，不用于原始日志完整性证明。工具、多模态、编辑、压缩和在途一致性未验。

正文在返回前须逐条通过调用方的 `allow_text`，包括已读前缀。本例只允许已知的合成文本，不具备任意正文凭证检测能力。无登录材料、配置、工具参数、轨迹或原生日志进入返回值。原生导出会保留正文中的合成凭证，禁止将原始导出直接归档。拒绝新读取也不会自动清除既有副本。

## 隔离复验

使用专用 Docker 引擎。两个无外网容器各自只用容器内回环端口 8080，无宿主端口映射。运行[定向验收](../tests/freehand/history.py)。

```sh
docker build -t za44:native adapters/freehand
python3 -B -m tests.freehand.history
docker image rm za44:native
```

2026-12-17，Linux arm64，Docker 29.5.2。真实框架与文件系统，回环模拟回复及用量，未调用供应商。

- **本人沙箱续接**。重启后原文件、首轮和进度一致。同一会话继续两轮，只返回新增两轮。前三轮累计输入 33、输出 9，与适配器回读一致。另一空沙箱无法读取或续接同一 ID。未验证渠道本人身份或管理员、上级访问策略。
- **新工作保护**。首轮后工作文件为 pending，续接后改为 completed。旧进度追读、重复读取、错误进度与收紧文本许可前后，比对工作文件、首条指令、转录、日志及用量文件的 SHA-256，均未改变。另测认证文件和对话正文中的合成标记，前者未随历史返回，后者使整批拒绝。
- **原生分叉与删除**。首轮后 `session.fork` 创建新 ID，未复制 task.md 和适配器 revision，读取器与运行入口均拒绝直接接续。用 `freehand sessions rm` 删除合成原会话后无法再读或续接，分叉仍能导出首轮标题，未包含后续改动。分叉与原会话共用工作目录，不能用作独立备份。
- **独立记忆未验通过**。检查 CLI、原生斜杠命令及会话实现，未找到独立长期记忆的增改删入口。发送记住偏好后，新会话首个请求没有该偏好。原会话中发送修改、忘记后，下一轮请求仍包含三条指令。模拟回复不证明语义记忆或遗忘。没有将对话、分叉或管理指令当作独立记忆。

## PostgreSQL 会话同步及索引验收（#29、#44）

[独立用例](../tests/freehand/history_pg.py)复用上面的专用引擎及 za44:native 镜像。在移除镜像前运行 `python3 -B -m tests.freehand.history_pg`。需要本机 initdb、pg_ctl、psql，使用非 root 账号。用例创建只监听私有 Unix socket 的临时集群，结束时停库并移除目录。表和索引只存在于验收库。

2026-12-17，PostgreSQL 18.4、Docker 29.5.2、Freehand 0.1.5。实际执行数据库重启、索引查询和原生会话读写。推理与用量使用容器内回环模拟。

- 验收端固定 alice、bob 各自的沙箱。两名合成 Agent、三个原生会话都含同一检索词。以 Agent、完整会话 ID、轮次为主键，游标读取和正文检索同时限定 Agent 和会话。跨 Agent 查询为空，错误沙箱不能同步该会话，同一 Agent 的另一会话单独命中。这里验证数据分隔，未接入渠道鉴权或管理员权限。
- 每次取最后一轮的轮号与摘要交给 read_delta。单条 INSERT 追加获准轮次，在批次末轮保存返回的摘要。首轮提交后回滚两轮增量，仍只有首轮及原游标。重试后重启 PostgreSQL，逐轮核对正文、回复、用量和末次游标。再次同步返回零新增，更新后的工作文件保持 completed。
- 用户指令和回复共用 simple 全文配置及 GIN 索引。重启后以回复词和指令加回复组合检索。只对小样本的计划检查设置 enable_seqscan=off，用 EXPLAIN ANALYZE 确认索引实际执行。未验证默认选路、性能、中文分词或 pgvector。
- 两个会话分别追加未许可正文和合成令牌，均在写入前拒绝。核对表中仅五轮，未发现拒绝文本或合成凭证标记。仅验证受信验收端的精确许可清单与串行同步。未验证并发采集、撤权清理或长期记忆。

### 周期增量采集（#44、#47）

用空闲专用引擎、私有 PostgreSQL 集群和已缓存依赖的 Go 工具链运行。只需源端，按上文构建 za44:native。确认 ZAGENT_SOCKET 指向同一专用引擎的 Unix socket。

```sh
export GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)"
python3 -B -m tests.freehand.history_pg --periodic
```

[限次验收客户端](../tests/freehand/periodic.py)通过隔离管理服务为合成 Agent alice 创建专属沙箱并配置测试所需的 tool:scheduler 许可。[平台调度器](scheduler.md)按一次登记的三秒计划生成批次。仅受信宿主夹具通过 -control 领取，沙箱客户端命令 true 不领取任务。夹具只处理已绑定的合成会话，在轮次间用原同步函数读取数据库游标、调用 read_delta、提交新增轮次，再凭批次 ID 和尝试号完成反馈。调度消息不携带会话 ID、正文或凭证。没有新增时钟、常驻采集服务或共享表。

2026-12-17，真实 Freehand 0.1.5、PostgreSQL 18.4 和 zagent-scheduler，容器内回环模拟回复和用量。独立 SQL 回读四个已完成批次，计划时点相对首批为 0、3、6、9 秒，均领取一次。

| 批次 | 触发时的状态 | 新增轮次 |
|---|---|---|
| 1 | 首轮完成 | 1 |
| 2 | 首批入库后在原会话续聊 | 1 |
| 3 | 会话没有变化 | 0 |
| 4 | 停调度、重启数据库，新增第三轮，计划到期后重启调度 | 1 |

重启前后第二轮游标一致。补采后核对三轮正文、回复、用量和最终游标，与原生读取一致。仅验证专用单计划队列、预先许可的已结束轮次和批次间重启。未验证多计划路由、执行中断回执丢失、线上持续采集或平台会话授权。调度许可不授予会话读取权限。

### 主线身份前置核查（#37、#41、#44）

按 [#29 引用的权限决策](https://github.com/hansonyu183/zagent/issues/14#issuecomment-7793061788)，本人查询限本人，系统管理员查看全部历史无需另行审批，其他 Agent 含上级不能凭关系直接读取或引用。以下为 #94 之前的主线核查，草稿联验见下一节。

2026-12-17，main 63ae713、oit-go f537c7f、PostgreSQL 18.4。用 [management](../tests/freehand/quota.py) 在私有集群、动态回环端口启动实际平台服务，传入 [bind](../tests/freehand/linked.py) 使用的本机 OIT 地址。仅用合成账套 trial，不设置 OIT_ADMIN。复用 [TestConnect](../tests/management/binding_test.go) 核验首次本人绑定，SQL 确认用户 alice 和独立 Agent bot 均启用且绑定 active。分别 POST /sessions，持各自令牌调用以下两个管理入口。

| 合成登录身份 | 登录 | GET /status | POST /governance/agents |
|---|---|---|---|
| worker，绑定 alice | 200 | 403 | 403 |
| manager，绑定 bot 的专属操作员 | 200 | 403 | 403 |
| 本地系统管理员 | 200 | 200 | 200 |

三次登录响应均只有 token。worker 登录额外提交 agent 字段返回 400，管理审计独立回读四条 403 和一条 400。manager 只是账号名，未构造 OIT 上级关系。

[管理服务](../internal/management/service.go)内部保存会话，受保护的管理请求复核 OIT 身份后仍要求管理员权限。[已发布契约](../contracts/openapi.yaml)没有从管理令牌取得普通用户本人身份的入口。[Lookup](../internal/oit/registry.go)需要可信账套与操作员，返回结果还包含未激活的预留绑定。调用方填写的 Agent、操作员、审计摘要或管理请求状态码均不能作为本人证明。

### 草稿 #94 同实例人员联验

本轮固定 #89 的 d742002 和 [#94 的 5bf512e](https://github.com/hansonyu183/zagent/pull/94)。D 的身份入口仍在草稿中。在 #89 增量验收分支准备上文的专用引擎、za44:native 镜像和干净的相邻 oit-go 检出（或设置 OIT_SRC）。使用独立临时工作树检出 D 候选。Go 依赖须已缓存。

```sh
git fetch origin refs/pull/94/head
tmp=$(mktemp -d)
git worktree add --detach "$tmp/identity" 5bf512ee6fbab840d7da029ebf2a4473e57a43e2
python3 -B -m tests.freehand.history_pg --person "$tmp/identity"
git worktree remove "$tmp/identity"
rmdir "$tmp"
```

[验收入口](../tests/freehand/person.py)只在 go test -race 编译时用 overlay 把[测试文件](../tests/freehand/testdata/history_person_test.go)接进管理包。登录和治理调用同一个真实管理 mux，每次检索、引用都在该服务实例上调用 s.person。失败立即返回。查询只接收本次 admin、agent 范围和待查目标、会话、轮次，凭证留在管理侧。未注册内容路由。

2026-12-17，真实 Freehand 0.1.5、PostgreSQL 18.4、oit-go 03f20a6。两套隔离沙箱通过 read_delta 同步三轮。回环模拟推理及用量，合成账套 trial 的 worker 和 manager 分别绑定启用的用户 Agent alice 和 bob。以下比对完整轮次与同步底表。

- 本人按共同词检索和按旧轮次引用均成功。本地系统管理员无需额外审批可查两人的记录。互换目标、完整会话 ID 和引用后，双方跨人请求均无内容，查询参数自报管理员也无效。
- 单独撤回 alice 来源 A 的合成读取许可。两种入口均经 readable 视图核对目标会话的当前来源许可。本人及管理员均不再取得第一轮，第二轮仍可检索和引用。bob 的同名来源仍可引用。
- 再通过治理入口停用 alice。本人原令牌检索和引用仍有来源许可的第二轮均被拒绝（403），管理员仍可引用该轮。SQL 独立核对两份绑定仍 active，仅 alice 停用，底表三轮，来源视图两轮。

本轮未验证真实 OIT 上下级关系。manager 只是另一名操作员。未接真实资料来源授权、混合来源或已发出的副本。人员范围和来源许可均逐请求检查，并发边界见下一节。

### 来源撤权与读取并发（#44）

沿用上节 #94 临时工作树和入口。用 `python3 -B -m tests.freehand.history_pg --concurrent "$tmp/identity"` 单独运行 TestHistoryConcurrent。基线 #89 6abe442，D 5bf512e。2026-12-17，PostgreSQL 18.4、Freehand 0.1.5、oit-go 03f20a6。真实登录、本人绑定、数据库事务和同步轮次，来源映射与读取许可为合成数据，推理和用量由回环模拟。

撤权事务删除 alice 的 A 许可，暂不提交。本人检索和 A 的旧引用分别在原查询聚合后等待同一个事务锁。验收端从 pg_locks 和 pg_blocking_pids 确认两条读取均被该事务阻塞。第三个请求只完成 s.person 身份复核。此时提交撤权并释放锁，核对各请求与同步底表的完整轮次。

| 读取时序 | 实测结果 |
|---|---|
| 提交前已有内容查询快照，提交后返回 | 在途检索仍返回 A、B，旧引用仍返回 A |
| 提交前已核实身份，提交后才开始内容检索 | 只返回 B |
| 提交后持原令牌发起新请求 | 检索只返回 B，A 旧引用为空，B 旧引用完整 |

独立 SQL 回读底表两轮，来源视图只剩第二轮。测试锁仅控制先后顺序。**当前读取不能保证撤权提交后所有在途结果都不再披露 A**。实测止于管理包内查询返回，未验证网络交付、外部真实来源或人员身份并发撤销。若要求截断已读结果，需另行协调撤权与最终交付的时序语义。

### 在途检索结果的后续使用（b373afe 基准）

按 [#14 第 12 条](https://github.com/hansonyu183/zagent/issues/14#issuecomment-7793061788) 和 [#29 第 7 节](https://github.com/hansonyu183/zagent/issues/29)，后续使用历史副本也须复核现权。以下为 #89 e58c797、#94 5bf512e 和 main 968b689 的调用点核对，沿用上节合成来源实测，未重跑查询矩阵。

- [并发测试](../tests/freehand/testdata/history_person_test.go)中，撤权提交后收到的 `res.hits` 仅与底表样本比对，随后没有消费者。检索命中 A、B 两条独立记录，旧引用命中 A。后续 `afterRevocation(alice)` 重新查库，能读 B 只能证明新读取仍可用。没有把已持有的 B 再交给下游，也没有生成混合摘要。
- [来源视图](../tests/freehand/history_pg.py)按轮次映射单一合成来源，查询仅聚合正文。结果没有携带可供后续核实的可信来源映射。#94 的 `s.person` 只解析本次人员范围。[原生续聊](../adapters/freehand/runtime.py)接收消息和可选会话 ID，按 `--resume` 加载原生会话。没有调用点把这些检索结果交给它。[恢复样本](../tests/freehand/restore.py)只核对归档内容。

没有可信映射的旧检索结果仍不可用于后续归纳。不能把正文、相同措辞或模型给出的单号当成来源。

### 原消息副本和混合摘要再使用（f6764b2 基准）

[宿主适配器](../adapters/freehand/history.go)仅供已准入的本地任务调用。CopyAB 按当前身份、消息与会话读取已完成的回复，复用 Inbox 的来源查询和现权检查，保留此前轮次的来源。没有 AB 引用的记录不能进入该路径。副本仅在宿主进程内传递，不能从正文或外部字段创建。SummarizeAB 逐项按原消息和会话复核本人及所有来源，任一失权则整组拒绝。通过后才用 RunTask 在新会话归纳，产物继承所有输入来源，不依赖模型声明。

2026-12-17，主线 84c2a25、oit-go afb98ec、PostgreSQL 18.4、Freehand 0.1.5。专用空 Docker 引擎、独占回环端口 39495、私有 PostgreSQL socket。OIT_SRC 指向上述干净只读检出，DOCKER_HOST 指向专用引擎。构建 `docker build -t za40:local adapters/freehand` 后执行 `python3 -B -m tests.freehand.ab --history`。沿用 [#43 来源夹具](../tests/freehand/ab.py)，结束后移除专用镜像。

- [独立宿主进程](../tests/freehand/testdata/history_ab_test.go)使用合成员工在线登录、Organization 和 ResolveSelf。上游准备并签发两张单据的独立消息，Receiver 验签后分别执行。验收端独立比对渠道库与 Inbox 中的身份、消息 ID、指纹及单号。回环推理返回两个不同标记。先将 AB-2 和 AB-1 混合归纳，再把无单号的归纳结果用于新一轮，确认撤权前可消费。
- 同一宿主进程保留原副本和摘要。账套限制提交后，仅 manager 创建的 AB-2 仍可见。独立 API 查询 AB-1 返回 404，底表原单、角色、两条 Inbox 回复保留。再次使用时，单份 AB-1 被拒，混合摘要按 AB-2、AB-1 顺序复核后也被拒，两次都没有调用 Command。原 AB-2 副本获准。五次真实框架调用中只有最后一次发生在撤权后，回环端仅见 AB-2 回复标记。
- 真实 CheckABReference 与断网 Freehand，输入和推理均为合成样本。使用测试容器命令接入 RunTask，未验安装调度、实际业务正文、线上人员入口、在途截断或供应商。历史同步结果若要复用，需受信采集端保存每条派生内容对应的原消息、会话及本人归属，消费端能取得当次在线身份并重新核对全部来源。本次未改共享表、管理接口或原生记忆。

### 新采集轮次的 PostgreSQL 检索与再消费

沿用上节环境及 `python3 -B -m tests.freehand.ab --history`。2026-12-17 以 f6764b2 为基准，改为从全文检索命中取得副本，保留上节历史证据。仅在一次性 Inbox 验收库建表，未发布后台采集、人员入口或共享数据库变更。

- [受信采集](../tests/freehand/history_inbox.py)在本人登录及绑定核对后，从 freehand_messages 取已完成会话。复用 [read_delta 同步夹具](../tests/freehand/history_pg.py)的文本许可、游标与追加语句。仅 INSERT 返回的新轮次按账套、操作员、Agent、完整原生会话 ID 和正轮次关联原消息。turn_sources 保留原消息 ID 和会话定位。映射、正文和游标同一语句写入，缺失或匹配多条时由非空约束或主键阻止提交。不回填旧行。
- [宿主检索](../tests/freehand/testdata/history_ab_test.go)使用 PostgreSQL 全文条件和当前本人范围，逐字段关联原记录。命中只取定位，CopyAB 根据原消息重新核权并读取原回复，SummarizeAB 在实际使用前再次复核。仅检验每个关键词唯一可定位的命中。另放入一条相同正文的无映射样本，green 在底表命中两行，只有一条能用于归纳。
- 独立 SQL 对照渠道、Inbox、原生采集和映射。两个会话共三轮，AB-1 第二轮指令没有单号，签名消息不带新引用。followup 命中第二轮，继承第一轮 AB-1。限制提交后，重新检索该轮无法取得副本，撤权前已持有的第二轮副本和混合摘要也均未进入框架。green 仍可检索、复核并实际消费。六次框架请求中只有最后一次在撤权后到达回环端，仅含 AB-2 回复标记。原三轮及存量对照保留。
- 真实 Freehand 与 oit-go 来源核权，合成人员、单据及回环模拟推理。未验证线上调度、多命中排序、历史数据迁移、原生长期记忆或真实业务正文。

### 已同步副本撤权

使用上文 PostgreSQL 会话同步及索引验收的 `za44:native` 夹具，单独运行 `python3 -B -m tests.freehand.history_pg --revoke`。按 [#29 引用的决策第 12 条](https://github.com/hansonyu183/zagent/issues/14#issuecomment-7793061788)保留历史。验收端预设 alice 同一原生会话的第一轮来自 A，第二、三轮来自 B。入库正文沿用合成许可清单。读取时，全文检索和旧引用解析共用同一个视图，按受信来源映射与当前许可联查。引用只保存定位信息，不能作为授权凭据。

- 同步前两轮，共同关键词命中 A、B，旧引用分别返回原轮次。仅撤回 A 的模拟读取许可，复查共同关键词只见 B，A 的专有词和旧引用均无结果，B 的旧引用仍返回完整原轮次。
- 追加 B 的第三轮并重新同步，实际新增一轮。重复检索和旧引用核对，只有 B 的两轮可见。验收端独立比对原生历史和数据库底表，三轮一致，撤权前两轮保留。
- 权限、来源归属、推理和用量均为合成样本。视图只验证这两个读取路径，未接平台鉴权，未验证数据库直连隔离、混合来源摘要、已发出的副本或模型上下文。结束时销毁临时集群和沙箱，未执行原生删除或忘记。

## 同机双引擎恢复（#87、#88、#89、#92）

[恢复验收](../tests/freehand/restore.py)复用[工作区恢复](recovery.md)和上述只读函数。准备两个专用 Linux Docker 引擎，源端无容器，目标无容器、镜像及卷。使用两个不同的本地 Unix socket。宿主需有 Go 及已缓存依赖、PostgreSQL 工具和 restic。验收自建临时 PostgreSQL 集群，仅监听私有 Unix socket。管理服务使用动态回环端口。

```sh
export ZAGENT_SOCKET=/path/to/source/docker.sock ZA44_TARGET=/path/to/empty/docker.sock
export GOMODCACHE="$(go env GOMODCACHE)" GOCACHE="$(go env GOCACHE)"
docker -H "unix://$ZAGENT_SOCKET" build -t za44:restore adapters/freehand
python3 -B -m tests.freehand.restore
docker -H "unix://$ZAGENT_SOCKET" image rm za44:restore
```

2026-12-17，同一 Mac 上两个独立 Colima 虚拟机，Docker 29.5.2、Freehand 0.1.5、restic 0.20.0。真实框架、备份、恢复及工作区，推理和用量由容器内回环模拟。使用本地加密仓库，未测 S3、真实异机、独立故障域或生产恢复。

- 源端合成用户 owner 的专属 Agent alice 完成两轮。验收将核准历史、Agent、原生会话 ID 和第二轮游标写入工作区 conversations/thread.json。该文件只是测试样本，不定义共享格式。通过 /recovery/manual 取得整机快照，核对恢复日志、新库来源、清单内源容器和镜像 ID。
- 备份后源端完成第三轮和工作文件更新。向已有容器恢复返回 409，用归档时的游标只读到第三轮。停源容器及管理进程，使用 zagent-recovery 恢复至空目录和同一临时实例的新库。确认 owner 归属、停用和隔离状态，以源库复核当前身份并核对 checked_at。
- 目标引擎载入快照内的 Freehand 原镜像，调用 /recovery/restore 创建新容器。重复恢复和唤醒均返回 409。宿主从未启动的目标容器回读，两轮历史、来源标识、用量和游标与样本一致，工作仍为 pending，源端为 completed。归属核对依赖管理库及清单，工作区自述不能证明身份或防篡改。
- 工作区归档不含 tmp、sessions、auth.json 或植入两处的合成凭证标记。归档内的派生 config.json 和 AGENTS.md 未写入目标工作区。源端使用原镜像的 Freehand CLI 和 --resume，合成配置写入工作区 .freehand，回环服务和只读脚本放在工作区 tmp。未验证适配器配置安装、配额卷或授权重发。

**#92 原镜像复验通过**。基线 63ae713，直接构建 adapters/freehand，未派生镜像或预置 docker-init 挂载点。源容器启用 --init，根可写，备份前 docker diff 仅见 C /usr、C /usr/sbin、A /usr/sbin/docker-init。手动备份返回 200。快照 dd7310c18cac，源容器 5d76bd96b41f，目标容器 ad2671adc7a3。原镜像、快照清单与目标容器的镜像 ID 一致，前缀 4d6d4b689020。

## 保持开放

sessions 目录按现行规则排除。已恢复可读历史，无法凭归档游标在空目标上按原 ID 续聊。原生会话迁移、主线人员访问集成、线上周期同步与组合检索、独立记忆、撤权后的副本治理、任务进度和实际费用仍待联验。任何归档位置、现权复核或跨线接口变更须先协调。
