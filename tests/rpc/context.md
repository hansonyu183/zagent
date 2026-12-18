## #56 同一 Agent 的上下文交接（独立准备）

[正式宿主调用与边界](../../docs/rpc.md#同一-agent-的-ab-上下文交接)。使用本分支内的 Pi 安装夹具。OIT_SRC 指向备有 afb98ec 的只读 oit-go 仓库。准备专用空引擎、ZAGENT_SOCKET、DOCKER_HOST、全新 buyer 配额卷和空闲回环端口 39495。使用下列标签，结束销毁专用镜像及测试卷。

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
