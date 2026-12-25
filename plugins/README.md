# 插件

[声明检查](../scripts/test_extensions.py)覆盖插件入口、SDK 版本和工具元数据。在后端入口通过 `PluginContext.register_tool` 注册 `ToolSpec`。

按 [QwenPaw 插件指南](https://github.com/agentscope-ai/QwenPaw/blob/main/website/public/docs/plugins.zh.md) 验证插件加载、调用和停用后的行为。

## 已有插件

[OIT](oit/) 提供 Hub 集中授权管理，以及供 Agent 查询接口和调用业务操作的两个工具。

[Nextcloud](nextcloud/) 提供个人账号绑定、文件查询与传输，以及覆盖审批。

## 临时目录

构建与联调由 [lab.py](lab.py) 选择独立临时目录。本机 macOS 缺盘或错卷时停止，卷检查及 CI 分流见[测试](test_lab.py)。仅限合成数据，禁止放入生产凭证。临时 HOME、测试数据库、解包目录及构建中间文件随本次运行回收，dist 下的交付包保留。

成功、失败、收到 HUP、INT 或 TERM 时，等待进程组退出并回收本次联调容器，复核卷和目录身份后直接删除，标准错误输出状态摘要。无法确认退出或身份时保留现场，核实后再处理。强制杀死或掉电无法保证执行清理。
