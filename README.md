# ZAgent

ZAgent 是企业内部的 Agent 集群管理平台。规划中，每个用户 Agent 只服务一名用户，独立 Agent 承担指定职责。每个 Agent 独占一个沙箱。ZAgent 管理配置、调度和操作确认，业务消息由 Agent 直接处理。

已提供 [管理服务、Web、CLI 与审计](docs/management.md)和 [Docker 沙箱管理模块及真实验收](docs/sandbox.md)。见 [Freehand 双沙箱联验与三框架能力评估](docs/research/frameworks.md)。MVP 通过 OIT 交互，微信、企业微信、多框架切换和分级知识库暂缓。[微信和企业微信数据工具](https://github.com/hansonyu183/zagent/issues/26)独立交付，不影响 MVP 验收。

## 阅读入口

- [OIT 员工渠道](integrations/oit/README.md)说明独立宿主、交办终端及本人操作确认。

- [Freehand 运行时](docs/freehand.md)说明沙箱配置、流式调用、取消、续接与模型验收。
- [Codex 与 Pi 运行时](docs/rpc.md)保留已有试验结果，暂缓交付。

- [用户、权限、模型与费用管理](docs/governance.md)包含配置入口、策略与网关验收。

- [领域术语](CONTEXT.md)定义两类 Agent、身份绑定、操作确认和个人调度。
- [现行规格与验收范围](https://github.com/hansonyu183/zagent/issues/29)限定本人业务、独立运行和管理员资料移交。禁止 Agent 间交互。
- [OIT 接口调用](docs/oit-tools.md)说明授权范围与验收方式。
