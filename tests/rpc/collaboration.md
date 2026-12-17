# #49 四种组合的宿主联验草稿

2026-12-17 在 #121 主线 f338ee9 的临时检出组合 [#120 f4bc87c](https://github.com/hansonyu183/zagent/commit/f4bc87ce13e6cac70cbc458ccaed1ba92aa07d3e) 和 [#122 固定候选 7c2cafc](https://github.com/hansonyu183/zagent/commit/7c2cafc5118fc98b41baf72e9e564dc3877b44ce)，按 docs/recovery.md 末节和 docs/collaboration.md 调用内部接口。C 草稿只带验收代码。单独检出时缺少审批包，不启用 collaboration 构建标签。

| 请求方 | 被请求方 | 审批身份 | 正常回送 | 执行后暂停 | 执行后撤销 |
|---|---|---|---|---|---|
| alice 用户 Codex | bob 用户 Pi | bob | 1 | 0 次回送 | 0 次回送 |
| bob 用户 Pi | buyer 独立 Freehand | alice | 1 | 0 次回送 | 0 次回送 |
| audit 独立 Pi | alice 用户 Codex | alice | 1 | 0 次回送 | 0 次回送 |
| buyer 独立 Freehand | audit 独立 Pi | bob | 1 | 0 次回送 | 0 次回送 |

每组另有一个批准后租约过期的批次。上轮仅登记批次的基准保留在 e5fbb7d。

[宿主测试](collaboration_test.go)在空库依次加载 scheduler.Schema、collaboration.Schema、scheduler.TaskSchema。每个被请求方用 Queue.Handle 的 plan 和 signal 创建同一计划下四个正文相同的事件批次。RegisterTask 和 Ask 同事务提交。首次 claim 后比对批次绑定的 UUID 与登记结果。后续按原批次 ID 和轮次报告，按原审批 ID、任务 UUID 和被请求方复核 Approved。原事件只标记合成回声。

- 第 1 轮领取后 wait。[独立进程](collaboration.py)用 psql 核对 16 条 pending 对应 waiting，无活动租约，沙箱调用为零。合成员工经真实 oit-go 登录核对身份，测试直接驱动 Decide。复核批准后由宿主 resume，重复恢复返回 409。
- 第 2 轮重新领取。执行前复核范围并用 submit 登记原审批 ID，随后调用 freehandhost.Command。正常组在有效轮次重复提交返回 409。回送前重新核权并通过 progress 核验租约，只向原请求方发送匹配的回声，取得 received 后报告 done。PauseTask 和 Revoke 在已有结果后提交，均阻止回送及后续执行，报告 denied。
- 过期组保持批准有效，取得答复后将该 Agent 租约配置为一秒，用 progress 续租并等待自然到期。原轮回送被拒。再次领取进入第 3 轮 checking，保留原提交引用。旧轮提交和回送均返回 409。新轮只报告 unresolved，进入 held。
- 独立回读审批、任务、批次对应关系及轮次、决定人、暂停、提交引用、回执和租约释放。4 条 done、8 条 denied、4 条 held。逐容器核对共 16 次执行，仅 4 次正常回送。框架真实，推理为断网沙箱内 TLS 回环模拟。
- 仅验证受信测试宿主显式调用队列与审批接口。两次复核和实际投递分开，未证明原子性、在途取消或故障下恰好一次。未验自动调度服务、恢复库、人员转交、真实员工意图和渠道、父任务级联、业务及记忆披露。#49 和 #51 保持开放。

## 复验

macOS arm64、Docker 29.5.2、Go 1.26.6（-race）、PostgreSQL 18.4。OIT_SRC 指向只读 oit-go 7c31386。旧版文本标识验收保留在 f2a5266 与 f47fd6e，不迁移旧库。用临时树将 f4bc87c、7c2cafc 与本草稿组合，设置 ZAGENT_SOCKET 和对应 DOCKER_HOST，专用空引擎按 [#121](../../docs/rpc.md#受信宿主安装与唤醒)准备表内四个 Agent 各自全新 256 MiB 配额卷。卷根属主 10001:10001。按该节构建 Codex 0.177.1、Pi 1.10.0 的 za49:install-codex 和 za49:install-pi，按 [Freehand 安装](../../docs/freehand-install.md)构建 0.1.5 的 za40:install。仅验收镜像含临时回环证书。

```sh
for f in codex pi freehand; do
  base=za49:install-$f
  if [ "$f" = freehand ]; then base=za40:install; fi
  docker build -f tests/runtime/host.Dockerfile --build-arg BASE="$base" -t "za49:host-$f" .
done
go vet -tags collaboration ./tests/rpc
python3 -B -m tests.rpc.collaboration
```

结束后回收专用镜像、配额卷及底层测试盘。不得复用已有工作区。
