# 插件

在 `plugins/<id>/plugin.json` 声明入口、最低 SDK 版本和所需能力。注册工具时声明 `tools` 能力，在后端入口通过 `PluginContext.register_tool` 注册 `ToolSpec`。

按 [QwenPaw 插件指南](https://github.com/agentscope-ai/QwenPaw/blob/main/website/public/docs/plugins.zh.md) 验证插件加载、调用和停用后的行为。
