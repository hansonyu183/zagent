# 插件

在 `plugins/<id>/plugin.json` 声明入口、最低 SDK 版本和所需能力。注册工具时声明 `tools` 能力，在后端入口通过 `PluginContext.register_tool` 注册 `ToolSpec`。

按 [QwenPaw 插件指南](https://github.com/agentscope-ai/QwenPaw/blob/main/website/public/docs/plugins.zh.md) 验证插件加载、调用和停用后的行为。

## 已有插件

[OIT](oit/) 提供 Hub 集中授权管理，以及供 Agent 查询接口和调用业务操作的两个工具。

[Nextcloud](nextcloud/) 提供个人账号绑定、文件查询与传输，以及覆盖审批。
