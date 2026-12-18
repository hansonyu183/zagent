# QwenPaw 扩展

本仓库专门开发和维护 [QwenPaw](https://github.com/agentscope-ai/QwenPaw) 扩展。宿主源码和部署配置由 QwenPaw 项目维护。

| 需要实现的能力 | 开发目录 |
| --- | --- |
| 让 Agent 按指定流程完成任务 | [skills/](skills/) |
| 提供命令行工具或可复用的函数 | [tools/](tools/) |
| 在宿主内注册工具或接入其他 SDK 能力 | [plugins/](plugins/) |
| 通过 MCP 向客户端提供服务 | [mcp/](mcp/) |

每个扩展独占一个子目录，随附适用的 QwenPaw 版本、依赖、安装与启停步骤、所需权限和最小验证用例。仅供单个扩展使用的脚本和测试与该扩展放在一起。
