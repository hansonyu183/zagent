# 插件

[声明检查](../scripts/test_extensions.py)覆盖插件入口、SDK 版本和工具元数据。在后端入口通过 `PluginContext.register_tool` 注册 `ToolSpec`。

按 [QwenPaw 插件指南](https://github.com/agentscope-ai/QwenPaw/blob/main/website/public/docs/plugins.zh.md) 验证插件加载、调用和停用后的行为。

## 已有插件

[OIT](oit/) 提供 Hub 集中授权管理，以及供 Agent 查询接口和调用业务操作的两个工具。

[Nextcloud](nextcloud/) 提供个人账号绑定、文件查询与传输，以及覆盖审批。

## 临时目录

构建与联调用 [lab.py](lab.py)，仅限合成数据，禁止放入生产凭证。卷检查、CI 分流、退出及中断回收见[生命周期测试](test_lab.py)。保留 dist 下的交付包。

检查标准错误中的回收结果。进程、容器或目录身份未确认时保留现场，核实后再处理。强制杀死或掉电可能中断清理。
