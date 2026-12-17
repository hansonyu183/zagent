# #49 四种组合的宿主联验草稿

2026-12-17 在 #121 主线 f338ee9 的临时检出组合 [#122 固定候选 7c2cafc](https://github.com/hansonyu183/zagent/commit/7c2cafc5118fc98b41baf72e9e564dc3877b44ce)，按其 docs/collaboration.md 调用内部接口。C 草稿只带验收代码。单独检出时缺少审批包，不启用 collaboration 构建标签。

| 请求方 | 被请求方 | 审批身份 | 正常回送 | 执行后暂停 | 执行后撤销 |
|---|---|---|---|---|---|
| alice 用户 Codex | bob 用户 Pi | bob | 1 | 0 次回送 | 0 次回送 |
| bob 用户 Pi | buyer 独立 Freehand | alice | 1 | 0 次回送 | 0 次回送 |
| audit 独立 Pi | alice 用户 Codex | alice | 1 | 0 次回送 | 0 次回送 |
| buyer 独立 Freehand | audit 独立 Pi | bob | 1 | 0 次回送 | 0 次回送 |

[宿主测试](collaboration_test.go)在全新隔离库依次加载 scheduler.Schema、collaboration.Schema。用 Queue.Handle 的 plan 和 signal 为每个被请求方创建同一事件计划的三个批次，任务正文相同。以被请求方、计划、原事件构成 BatchRef。RegisterTask 与 Ask 同事务提交。后续执行和回送各自以原审批 ID、登记返回的任务 UUID 和被请求方调用 Approved，核对完整范围。原事件只用于标记测试轮次，不作为授权证明。

- [独立验收进程](collaboration.py)在决定前用 psql 联查审批、任务、调度批次，核对审批外键、归属、批次 ID 和原三元组。12 条 pending 的执行与回送均被拒绝，四个断网沙箱无协作调用。
- 合成员工经真实 oit-go 登录及会话核对。测试直接调用 Decide，提交后经 freehandhost.Command 执行一轮。只允许向原请求方回送与本次事件匹配的合成回声。另两路在已取得结果后分别提交 PauseTask、Revoke，回送和下一步执行均被拒绝。最后一个批次仍正常完成。
- 再次独立回读，12 组审批 ID、任务 UUID、批次 ID 的对应关系未变。4 条 approved 未暂停、4 条 approved 已暂停、4 条 revoked 未暂停。决定人和时间字段符合预期。各容器回环记录合计 12 次工作、4 次回送。模型端只模拟文本，不作权限判断。
- 12 个调度批次始终为 queued，attempt 为 0。执行由验收宿主在核权后直接发起。未接入 A 的调度领取、租约和恢复门禁，未验证调度器自动拦截、在途取消、原子投递、员工意图、真实渠道、父任务级联或业务与记忆披露。仅验证复核前已提交的暂停与撤销。不得据此关闭 #49 或 #51。

## 复验

macOS arm64、Docker 29.5.2、Go 1.26.6（-race）、PostgreSQL 18.4。OIT_SRC 指向只读 oit-go 7c31386。旧版文本标识验收保留在 f2a5266 与 f47fd6e，不迁移旧库。用临时树将 7c2cafc 与本草稿组合，设置 ZAGENT_SOCKET 和对应 DOCKER_HOST，专用空引擎按 [#121](../../docs/rpc.md#受信宿主安装与唤醒)准备表内四个 Agent 各自全新 256 MiB 配额卷。卷根属主 10001:10001。按该节构建 Codex 0.177.1、Pi 1.10.0 的 za49:install-codex 和 za49:install-pi，按 [Freehand 安装](../../docs/freehand-install.md)构建 0.1.5 的 za40:install。仅验收镜像含临时回环证书。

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
