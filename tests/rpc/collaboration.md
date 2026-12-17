# #49 四种组合的宿主联验

## 签名批准与撤销

在 b8b83c2 上仅临时组合 [#122 6d85533](https://github.com/hansonyu183/zagent/blob/6d85533ae1b038b98c00e03bd3a2ff82aaffdf3c/docs/collaboration.md) 和 [oit-go #263 225a0a4](https://github.com/hansonyu183/oit-go/blob/225a0a465a8a6fc81c84e1dda63d3ac1e238560a/tests/collabintent/README.md)。下表四组各取正常回送与执行后撤销两条。用户 Agent 由本人批准，独立 Agent 由负责人批准。

- [宿主测试](testdata/collaboration.go)从平台在线会话核对本人，调用 Review，核对原请求完整展示后结束事务。临时归档复用 D 的管道客户端和签发夹具，分别固定 worker（alice）、manager（bob）登录。每次在发送展示前固定该进程的协作公钥。上游测试签发器复核登录、CSRF 与当次口令，宿主在新事务调用 ApplySignedIntent。
- 答复产生后撤销的组由原批准人重新调用 ReviewRevocation，另签撤销证明。Approved 同时阻止回送和后续执行。已完成的工作保留。仅检验合成回声的内容和接收方，未涉及业务、记忆或在途强停。
- 2026-12-17 运行 `--signed`，独立 SQL 及逐容器记录核对通过。8 条待批时零调用。8 次签名批准后各执行一次，4 条仅向原请求方回送匹配的 pong 并完成，4 条签名撤销后零回送，批次均为 denied。前后审批、任务和批次 ID 一致。
- 使用真实框架、隔离 PostgreSQL、合成员工及断网沙箱内的 TLS 回环模拟推理。未验真实员工界面、渠道、生产信任配置或付费模型。

## 历史四组合基准 5939fc9

2026-12-17 在 #121 主线 f338ee9 的临时检出组合 [#120 f4bc87c](https://github.com/hansonyu183/zagent/commit/f4bc87ce13e6cac70cbc458ccaed1ba92aa07d3e) 和 [#122 固定候选 7c2cafc](https://github.com/hansonyu183/zagent/commit/7c2cafc5118fc98b41baf72e9e564dc3877b44ce)，按 docs/recovery.md 末节和 docs/collaboration.md 调用内部接口。该基准只带验收代码。单独检出时缺少审批包，不启用 collaboration 构建标签。

| 请求方 | 被请求方 | 审批身份 | 正常回送 | 执行后暂停 | 执行后撤销 |
|---|---|---|---|---|---|
| alice 用户 Codex | bob 用户 Pi | bob | 1 | 0 次回送 | 0 次回送 |
| bob 用户 Pi | buyer 独立 Freehand | alice | 1 | 0 次回送 | 0 次回送 |
| audit 独立 Pi | alice 用户 Codex | alice | 1 | 0 次回送 | 0 次回送 |
| buyer 独立 Freehand | audit 独立 Pi | bob | 1 | 0 次回送 | 0 次回送 |

每组另有一个批准后租约过期的批次。上轮仅登记批次的基准保留在 e5fbb7d。

[宿主测试](testdata/collaboration.go)在空库依次加载 scheduler.Schema、collaboration.Schema、scheduler.TaskSchema。每个被请求方用 Queue.Handle 的 plan 和 signal 创建同一计划下四个正文相同的事件批次。RegisterTask 和 Ask 同事务提交。首次 claim 后比对批次绑定的 UUID 与登记结果。后续按原批次 ID 和轮次报告，按原审批 ID、任务 UUID 和被请求方复核 Approved。原事件只标记合成回声。

- 第 1 轮领取后 wait。[独立进程](collaboration.py)用 psql 核对 16 条 pending 对应 waiting，无活动租约，沙箱调用为零。该历史基准经 oit-go 登录后直接驱动 Decide，现行夹具走上文签名路径。复核批准后由宿主 resume，重复恢复返回 409。
- 第 2 轮重新领取。执行前复核范围并用 submit 登记原审批 ID，随后调用 freehandhost.Command。正常组在有效轮次重复提交返回 409。回送前重新核权并通过 progress 核验租约，只向原请求方发送匹配的回声，取得 received 后报告 done。PauseTask 和 Revoke 在已有结果后提交，均阻止回送及后续执行，报告 denied。
- 过期组保持批准有效，取得答复后将该 Agent 租约配置为一秒，用 progress 续租并等待自然到期。原轮回送被拒。再次领取进入第 3 轮 checking，保留原提交引用。旧轮提交和回送均返回 409。新轮只报告 unresolved，进入 held。
- 独立回读审批、任务、批次对应关系及轮次、决定人、暂停、提交引用、回执和租约释放。4 条 done、8 条 denied、4 条 held。逐容器核对共 16 次执行，仅 4 次正常回送。框架真实，推理为断网沙箱内 TLS 回环模拟。
- 仅验证受信测试宿主显式调用队列与审批接口。两次复核和实际投递分开，未证明原子性、在途取消或故障下恰好一次。未验自动调度服务、恢复库、人员转交、真实员工意图和渠道、父任务级联、业务及记忆披露。#49 和 #51 保持开放。

## 本地撤回基准 ed60e44

2026-12-17，主线 aedd833 与 [#122 e293ccd](https://github.com/hansonyu183/zagent/commit/e293ccd70a4298d515257c0bfe58afe54ac45ecc) 在独立临时树联验。三个执行方各自用 RegisterChild 做本地拆分，另一框架的 Agent 用 Ask 请求协助。沿用上文审批、领取及提交链，真实框架配合断网回环推理。该历史组合没有跨 Agent 派发所需的可信目录 CheckDispatch，未用合成放行函数代替。父子任务属于同一 Agent，跨框架的是协作双方。

- alice 请求 bob（Pi），audit 请求 alice（Codex）。长命令先写 running，等待 45 秒后才会写 late。执行方撤回父 UUID 后，独立 SQL 已见子批次 cancelled，docker top 仍见原适配器、框架、shell 和 sleep 的相同 PID。
- 受信测试宿主持有该轮上下文，复核 Approved 被拒后取消上下文。[RunTask](../../adapters/freehand/inbox.go) 复用 Inbox 单轮流和私有标准输入 ETX。[RPC 适配器](../../adapters/rpc/runtime.py) 将 ETX 送入原有 turn/interrupt 或 abort 路径，EOF 不触发中断。两轮均在 10 秒内收到匹配会话的 cancelled 和退出码 130。独立复查进程清单恢复到执行前，running 保留，late 不存在。仅证明这两条命令停止，已写入的副作用不会回滚。
- bob 请求 buyer（Freehand）。故意不发送中断，独立进程查到取消后才放行回环响应。宿主收到完整回声，但回送前复核被拒。这里验证迟到回复，不计作 Freehand 中断。
- 三组父子批次均 cancelled，三条审批均 revoked。子批次保留第 2 轮和原提交引用，迟到 done 返回 409，不能再领。容器记录各一次工作，零回送。未验业务操作、跨进程通知、转交、重启或任意派生进程排空。

## 跨 Agent 撤回与宿主取消句柄

2026-12-17，先在 [C afb8168](https://github.com/hansonyu183/zagent/commit/afb81688627e12bc6baa36c48c51c9919b2463b6) 的临时树组合 [B #72 bb37dda](https://github.com/hansonyu183/zagent/commit/bb37ddad71e8d40cb40aa9c3c7a6a576fbad84d2) 与 [D #122 e293ccd](https://github.com/hansonyu183/zagent/commit/e293ccd70a4298d515257c0bfe58afe54ac45ecc)。该基准用 B 的 SignalInTest，Withdraw 只返回错误状态，显式调用 Interrupt 仅证明手动消费。

随后在 C 6e03954（主线 6c04a62） 配合相同 B 和 [D #122 5f80bd3](https://github.com/hansonyu183/zagent/commit/5f80bd3f1d96edd01e40ef306f7166a3096a70d6) 复验。使用 A 的 Queue.SignalTask，在调度事务内锁定组织快照、核对关系、登记任务和申请审批。审批决定由测试驱动。使用 trial 合成账套、真实登录绑定和断网回环推理。

- 用 B 的 manager → lead → worker 合成关系刷新目录。bob（Pi）向 alice（Codex）跨级登记子任务，RegisterChild 实际调用 Directory.CheckDispatch，反向核对被拒。子任务单独申请、批准并领取。另一条由 bob 请求、buyer（Freehand）执行的独立任务同时等待模型答复。
- [TaskRuns](../../internal/freehandhost/tasks.go) 按任务 UUID、执行方、批次 ID、领取轮次在同一宿主进程登记上下文。重复登记在途键被拒，返回时移除句柄。该表只定位当前轮次，持久去重和授权仍由上层负责。
- 子任务执行期间分别换掉 UUID、批次、执行方或改用旧轮次，均未命中。bob 按父 UUID 调用 WithdrawAndNotify。只有 D 撤回提交后传入的 Execution 才触发该轮中断。测试宿主核对通知和审批失效后，直接按通知四字段调用 Interrupt。Codex 回报 cancelled 和退出码 130，进程恢复至执行前清单，已写标记保留，迟到完成被拒，未重复领取或回送。
- 对照任务保持 running。独立进程随后放行其模型回复，原任务完成并经 Pi 回送一次。SQL 核对父子绑定、派发方、执行方、撤回时间是否存在、审批和提交引用。逐容器记录只有两次工作、一次对照回送。已退出的两个句柄均无法再次命中。

**通知边界。** 已验证受信测试宿主同步消费同进程回调。命中只表明已请求取消，原生结果仍以 Run 的返回为准。跨进程投递、通知丢失或重启恢复、真实人员来源、员工意图和渠道未验。Freehand 迟到对照故意调用无回调的 Withdraw。

## 隔离复验

macOS arm64、Docker 29.5.2、Go 1.26.6（-race）、PostgreSQL 18.4。OIT_SRC 指向只读 oit-go 仓库。旧版文本标识验收保留在 f2a5266 与 f47fd6e，不迁移旧库。主线合入 #72（549e5fa）后，跨 Agent 登记改用 org.CheckDispatchIn(tx) 在同一事务核权。下方脚本要求本地已有上文两个签名候选提交。脚本仅在 HEAD 与该 D 候选的临时归档内放入 #120 任务夹具和宿主测试，以 collaboration 标签编译。设置 ZAGENT_SOCKET 和对应 DOCKER_HOST，专用空引擎按 [#121](../../docs/rpc.md#受信宿主安装与唤醒)准备表内四个 Agent 各自全新 256 MiB 配额卷。卷根属主 10001:10001。按该节构建 Codex 0.177.1、Pi 1.10.0 的 za49:install-codex 和 za49:install-pi，按 [Freehand 安装](../../docs/freehand-install.md)构建 0.1.5 的 za40:install。仅验收镜像含临时回环证书。

```sh
for f in codex pi freehand; do
  base=za49:install-$f
  if [ "$f" = freehand ]; then base=za40:install; fi
  docker build -f tests/runtime/host.Dockerfile --build-arg BASE="$base" -t "za49:host-$f" .
done
tests/rpc/collaboration.sh --signed
```

历史撤回组合固定在 b8b83c2（D 5f80bd3 与 oit-go 7c31386）。跨 Agent 撤回用 `--dispatch`，本地撤回用 `--withdraw`，独立更换全新配额卷。结束后回收专用镜像、配额卷及底层测试盘。不得复用已有工作区。

## #56 同一 Agent 的上下文交接（独立准备）

[正式宿主调用与边界](../../docs/rpc.md#同一-agent-的-ab-上下文交接)。从 46f2034 接续，仅验收时临时组合 #89 d28af43 历史采集及 #140 ef69661 的 Pi 安装准备段。OIT_SRC 指向备有 afb98ec 的只读 oit-go 仓库。准备专用空引擎、ZAGENT_SOCKET、DOCKER_HOST、全新 buyer 配额卷和空闲回环端口 39495。按上节构建同版本镜像，使用下列标签，结束销毁专用镜像及测试卷。

```sh
docker build -t za40:local adapters/freehand
docker build --build-arg FRAMEWORK=pi -t za56:pi adapters/rpc
docker build -f internal/sandbox/rpc.Dockerfile --build-arg BASE=za56:pi --build-arg FRAMEWORK=pi -t za56:install internal/sandbox
docker build -f tests/runtime/host.Dockerfile --build-arg BASE=za56:install -t za56:host .
tests/rpc/context.sh
```

- west 账套 worker 本人绑定 buyer。Freehand 三轮签名消息、历史同步及来源映射沿用 #89。撤权前同时输入 AB-1、AB-2 问答、继承 AB-1 的跟进、混合归纳及仅依赖 AB-2 的摘要。限制提交后独立 API 查 AB-1 返回 404，账套 SQL 仍见原单及角色，渠道和收件指纹、历史轮次映射保留。
- 98b25ff 已验证断网双向输入。正式入口增量验收由 zagent-first-install 安装 Pi 并回读已生效配置，调用 freehandhost.HandoffAB。错版和改写问题都被拒绝。Pi 的唯一请求只含 AB-2 问答及独立摘要。返回时原隔离 Freehand 经 Inbox.HandoffAB 接收同一问答和 Pi 新进度。实际请求均未携带 AB-1 原文、跟进或混合摘要。
- 真实 Freehand 0.1.5、Pi 1.10.0 和独立断网沙箱，合成身份及回环模拟推理。仅 Pi 走正式已安装目标，原 Freehand 为 #89 私有测试实例。未执行管理切换、迁移原工作区或故障回退。仅验证回程输入保留最新进度，未证明旧状态恢复安全。

## 业务 5 按实际派发链汇报

[report.sh](report.sh) 基于主线 2d9d04f，仅在临时归档组合 [#122 c2e7678](https://github.com/hansonyu183/zagent/commit/c2e7678b16ab77e33be86e31cb7257e554854b28) 与 oit-go 7c31386。沿用该版 tests/management/report.sh 的 #72 组织及登记夹具，直接取其 readOwn、send 和独立 API / SQL 核对逻辑。复用 #129 的隔离环境、安装和检查点。按上节构建三种回环镜像，改用 worker、lead、manager、peer 四个空白卷，在仓库根运行 `tests/rpc/report.sh`。仅临时组合使用 collaboration 标签。

- 合成组织和 east 账套，worker 本人在线读取 AB-1。每个任务实际领取并提交 UUID。宿主对照来源校验模型返回金额，只交付指定字段。DeliverReport 回调只赋值，事务成功后接收方才经 Directory.RunTask 进入原生框架。每轮使用新会话。
- 逐级派发时，worker 的 Freehand 输入含单号、11.25 和私有测试标记。lead 的 Pi 仅收单号和金额，单笔汇总后 manager 的 Codex 仅收金额。manager 跨级直派 worker 时，金额直接回到 Codex，lead 无新增调用。旁支 peer 的 Pi 全程零调用。
- 在两阶段分别读取四个断网容器的回环请求记录，检查阶段、金额与已知明细标记，不保存完整输入或凭证。独立平台 SQL 核四条任务与原批次、派发方和父子关系。限定范围为上述六次真实框架输入和合成字段，回环推理不证明真实模型表现。未验真实员工、外部渠道、持久投递或重启去重。上级直查和撤回等权限对照沿用 D 的证据。

## 业务 6 财务本人查询与采购框架消费

在 4dee9d6 上运行 [tests/rpc/balance.sh](balance.sh)，仅临时组合 D #122 c2e7678。复用该版 tests/management/balance.sh 生成器、签批范围、在线工具和交付复核。oit-go ea08acb 为报表来源，#263 225a0a4 只用于私有测试签发。沿用上文隔离引擎、三种回环镜像构建方式和 OIT_SRC 设置，使用 finance、procurement 两个全新卷。

- 合成采购 manager 发起两笔独立请求，财务 worker 逐笔签批。实际展示的范围限定 trial、ds_012、供应商 S1、单据日期从 2025-10-01 起且到期日不晚于 2026-01-31。调度从等待点重新领取，按原请求提交。财务 Codex 根据该范围返回供应商参数，受信 oit-tools 在本人在线会话下校验参数并查询。模型不接触登录凭证。
- 第一笔在交付和实际消费前复核批准，现权复核通过后回送给指定采购。断网沙箱的 TLS 回环端逐次比对 Pi 的全部非系统消息，仅一条用户消息、一个文本块，内容精确为 `ds_012 报表余额合计 10.0000`。独立浏览器 API 与账套 SQL 一致。该数字仅为所选报表的余额合计，不代表未结应付、付款或到账。
- 第二笔财务取数后签名撤销，未释放结果。两次回读采购输入记录均为一次，财务共两次。平台 SQL 核对两组审批、原任务和第 2 轮批次，分别为 approved/done 和 revoked/denied。已完成的读取不回滚。
- 真实框架与工具，合成账套、员工和回环模拟推理。未验真实员工意图、渠道、供应商模型或外部送达。未注册其他工具。
