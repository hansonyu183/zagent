# ZAgent

ZAgent 是企业内部的 Agent 集群管理与协作平台。规划中，每个用户 Agent 只服务一名用户，独立 Agent 承担指定职责。每个 Agent 独占一个沙箱。ZAgent 管理配置、调度和审批，业务消息由 Agent 直接处理。

已提供 [管理服务、Web、CLI 与审计](docs/management.md)和 [Docker 沙箱管理模块及真实验收](docs/sandbox.md)。见 [Freehand 双沙箱联验与三框架能力评估](docs/research/frameworks.md)。MVP 通过 OIT 交互，微信和企业微信消息渠道安排在 P2。[微信和企业微信数据工具](https://github.com/hansonyu183/zagent/issues/26)独立交付，不影响 MVP 验收。

## 阅读入口

- [Freehand 运行时](docs/freehand.md)说明沙箱配置、流式调用、取消、续接与模型验收。
- [Codex 与 Pi 运行时](docs/rpc.md)说明单轮调用、隔离验收和待联验事项。

- [会话、独立记忆、同步备份与恢复](docs/memory.md)说明原生记住/忘记指令、平台同步索引、撤权封存与恢复核对。
- [用户、权限、模型与费用管理](docs/governance.md)包含配置入口、策略与网关验收。

- [领域术语](CONTEXT.md)定义两类 Agent、身份绑定、任务派发和协作审批。
- [规划图](https://github.com/hansonyu183/zagent/issues/2)索引产品规则和架构决策。
- [交付路线](https://github.com/hansonyu183/zagent/issues/17#issuecomment-7794436926)划分各阶段范围，[业务与性能验收](https://github.com/hansonyu183/zagent/issues/18#issuecomment-7793299283)列出测试样本和通过条件。
