# Issue tracker

使用当前仓库的 GitHub Issues，通过 gh CLI 操作。

## 操作约定

- 创建任务使用 gh issue create，多行正文使用 heredoc。
- 读取任务使用 gh issue view，同时获取评论和标签。
- 查询任务使用 gh issue list，按状态和标签过滤。
- 添加评论使用 gh issue comment。
- 调整标签使用 gh issue edit。
- 关闭任务使用 gh issue close，并说明原因。
- 发布规格或任务时创建 GitHub Issue。

## Pull requests as a triage surface

**PRs as a request surface: no.**

## Wayfinder

- 使用 wayfinder:map 标签标识规划主任务。
- 使用 GitHub Sub-issues 组织子任务。
- 使用 GitHub 原生任务依赖管理阻塞关系。
- 子任务按类型标记 research、prototype、grilling 或 task，
  使用 wayfinder: 前缀。
