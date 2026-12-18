# OIT 双入口首发映射（内部候选）

对齐 [#67 建议二](https://github.com/hansonyu183/zagent/blob/42ecdd1/docs/oit-entry.md) 与 [#97 Inbox](https://github.com/hansonyu183/zagent/blob/3af39fa/adapters/freehand/inbox.go)。[内部交付流程](channel-dispatch.md)复用此映射，无公开路由或平台连接。

## 接入顺序

1. 渠道终端在首次提交前持久保存非空 clientRequestId 和原文。新交办用新键，断线、重启、跨入口重试均用原键。首次会话可省略 conversationId，续聊使用本人已有的渠道会话 ID。
2. [Prepare](../firstsend.go) 每次要求在线 POST 会话、匹配账套、CSRF 及当前启用员工。拒绝离线换取的短令牌。身份仅取自会话，入口由渠道确定。接受 chat 或 business 的非空文本，可附[一张 AB 收货单](message-proof.md#单一-ab-引用)、[业务页选中的 AB 记录](message-proof.md#选中的-ab-记录)或[应付明细筛选](message-proof.md#应付明细筛选)。拒绝其他引用、筛选或回复目标。
3. [Prepare](../firstsend/text.go) 在直发前以账套、操作员和 clientRequestId 唯一登记。并发由首个成功插入者确定 messageId、conversationId 和首次 entry。纯文本按首次 entry 的 UTF-8 字节、单个零字节和原文 UTF-8 字节计算 SHA-256，另比对显式会话。仅入口改变或省略原会话时复用。可见范围内改筛选、改引用、改正文、改会话或指定非本人会话返回 ErrConflict（对应 409）。存储故障或结果未知时停止交付，按原键重试。
4. D 只负责本人绑定、状态及唤醒，不收交办内容、指纹或原令牌。就绪后渠道以独立证明向 C 直发下列形状，clientRequestId 留在渠道侧。C 必须按当前身份和 messageId 二次去重并核对目标、会话与载荷。映射成功不证明已接收，响应丢失按原 ID 核实，不能换键重投。

```json
{"messageId":"564156af-2801-40cc-90cd-6ffdd596f57c","conversationId":"487ee455-c65d-4563-afcf-ecbcc00ac43c","entry":"chat","text":"核对收货","context":{}}
```

## 存储与复验

[表结构](../firstsend/schema.sql) 仅用于隔离准备，运行路径不建表。映射只存身份、请求键、两项 ID、首次入口、摘要、交付尝试标记和可选的 AB 定位信息，不存正文、单据内容或凭据。新建隔离表的 ab_number 保存单张单号，ab_selection 保存有序定位数组，供按原 ID 回读时逐单重新核权。纯文本两项均为 NULL。应付明细只增加 payable_filters 核权标记，条件进入指纹，不保存条件原文或报表行。未执行已有库迁移。ZAgent 渠道宿主使用独立映射库，正式启用前须落实备份，所有入口和实例必须共享同一份记录。未指定既有业务库、授权库或平台库。

在安装 Go、PostgreSQL 18 命令行工具和 trash 的本机运行 `tests/firstsend/run.sh`。脚本以私有 Unix socket 创建临时集群，在独立 Go 进程间重启数据库并比较两次 SQL 快照，退出时停止并清理集群。
