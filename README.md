# QwenPaw 扩展

本仓库专门开发和维护 [QwenPaw](https://github.com/agentscope-ai/QwenPaw) 扩展。宿主源码和部署配置由 QwenPaw 项目维护。

| 需要实现的能力 | 开发目录 |
| --- | --- |
| 让 Agent 按指定流程完成任务 | [skills/](skills/) |
| 提供命令行工具或可复用的函数 | [tools/](tools/) |
| 在宿主内注册工具或接入其他 SDK 能力 | [plugins/](plugins/) |
| 通过 MCP 向客户端提供服务 | [mcp/](mcp/) |

新增扩展前，先查阅[领域术语](CONTEXT.md)和[开发规范](docs/development.md)。上表链接指向各类型的接入说明与验证方法。
