# #49 四种组合的宿主联验草稿

2026-12-17 在 #121 主线 f338ee9 的临时检出组合 [#122 固定候选 f47fd6e](https://github.com/hansonyu183/zagent/commit/f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7)，按其 docs/collaboration.md 调用内部接口。C 草稿只带验收代码。单独检出时缺少审批包，不启用 collaboration 构建标签。

| 请求方 | 被请求方 | 审批身份 | 正常回送 | 执行后撤销 |
|---|---|---|---|---|
| alice 用户 Codex | bob 用户 Pi | bob | 1 | 0 次回送 |
| bob 用户 Pi | buyer 独立 Freehand | alice | 1 | 0 次回送 |
| audit 独立 Pi | alice 用户 Codex | alice | 1 | 0 次回送 |
| buyer 独立 Freehand | audit 独立 Pi | bob | 1 | 0 次回送 |

[宿主测试](collaboration_test.go)为每组创建两个合成任务标识。Ask 提交后，执行和回送均须通过原 ID、任务及被请求方的 Approved 复核。待批时两者均被拒绝。[独立验收进程](collaboration.py)在决定前查询 PostgreSQL，8 条 pending，决定人及时间为空，四个沙箱无协作标记。

- 合成员工经真实 oit-go 登录及会话核对。测试直接调用 Decide，提交后再检查完整范围及双方身份。由 freehandhost.Command 在被请求方执行一轮，只接受对应任务的单个合成回声。回送前另开事务复核，只向批准记录的请求方发送该标记。另一路在得到回答后调用 Revoke，既不回送也不启动下一轮，保留已完成执行痕迹。
- 独立 psql 核对任务标识、双方、决定人和时间字段，4 条 approved、4 条 revoked，审批摘要没有实际回声。各容器回环端只记合成任务标识、阶段与测试值，逐容器比对共 8 次工作、4 次回送。四个不同容器均为 none 网络。模型端只模拟文本，不作权限判断。
- 宿主测试直接指定合成任务、来源、参与者及决定。未验证员工意图证明、渠道传输、权威任务登记和领取、重放或父任务级联、真实业务与记忆授权。已验证的是复核前已提交的撤销，未证明在途执行可被中止或复核与投递原子化。不得据此关闭 #49 或 #51。

## 复验

macOS arm64、Docker 29.5.2、Go 1.26.6（-race）、PostgreSQL 18.4。OIT_SRC 指向只读 oit-go 7c31386。用临时树将上述候选与本草稿组合，设置 ZAGENT_SOCKET 和对应 DOCKER_HOST，专用空引擎按 [#121](../../docs/rpc.md#受信宿主安装与唤醒)准备表内四个 Agent 各自全新 256 MiB 配额卷。卷根属主 10001:10001。按该节构建 Codex 0.177.1、Pi 1.10.0 的 za49:install-codex 和 za49:install-pi，按 [Freehand 安装](../../docs/freehand-install.md)构建 0.1.5 的 za40:install。仅验收镜像含临时回环证书。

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
