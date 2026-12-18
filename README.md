# ZAgent

ZAgent 管理 Agent、模型、渠道与工具。平台用户独立于业务系统。每个 Agent 独占沙箱、会话和任务，只处理本人或自身授权范围内的工作。禁止 Agent 间直接或间接交互。

- [管理服务、Web、CLI 与审计](docs/management.md)
- [隔离与生命周期](docs/sandbox.md)
- [通用工具及可选 OpenAPI 连接](docs/tools.md)
- [独立运行与架构验收](docs/independence.md)

## 阅读入口

- [Freehand 运行时](docs/freehand.md)说明沙箱配置、流式调用、取消、续接与模型验收。
- [Codex 与 Pi 运行时](docs/rpc.md)保留已有试验结果，暂缓交付。

- [用户、权限、模型与费用管理](docs/governance.md)包含配置入口、策略与网关验收。

- [领域术语](CONTEXT.md)定义两类 Agent、身份绑定、操作确认和个人调度。
- [现行规格与验收范围](https://github.com/hansonyu183/zagent/issues/29)限定本人业务、独立运行和管理员资料移交。禁止 Agent 间交互。
