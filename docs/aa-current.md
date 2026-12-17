# 受信采购确认现权连接（#45）

依赖 #150 的发布校验和 [#148 管理连接](management.md)。用 `go build -tags oit_wait ./cmd/oit-tools` 构建。管理与工具配置同一个私有 ZAGENT_CONFIRM_CURRENT_SOCKET，沿用 ZAGENT_CONFIRM_SOCKET、发布仓库、授权及密钥配置。运行 `oit-tools -confirm-current`，保持宿主私有标准输入打开。管理连接只读一个原执行键 JSON 字符串和换行，返回单份 OperationEvidence 或关闭。既有按号 AB 读取从持久键恢复，同次现权和投影重新计算，管理端比对原摘要，交付仍走 WatchManager 和 Consume。

AA 来源的六种 AB 操作由受信宿主独占标准输入输出，每次一条 JSON。

1. Mode 为 begin，Original 包含 Agent、Ledger、Operator、原在线 Login 和 Check（#266 aa-check 的 permission 请求）。收到 execution 的 result 后由宿主持久保存独立键，再回写该键的 JSON 字符串确认保存。此后登记 Wait，返回状态及确认 ID。操作名只按正式清单生成。工具或模型不能选择身份、原键、目标或批准。
2. 未知或重启仅用 Mode 为 resume、原 Key 与原 Original 调 Reconcile。不能补建、重投或改用重登后的令牌。现权、会话、原请求、版本、AB 基线及 AA 行任一不符均不能继续。
3. 会话仅在进程内持有，Mode 为 forget 加 Key 移除，退出或过期后不可用。决定时再次核对，证据不带单号、数量或令牌。确认状态不授权写入。当前未接采购提交，不消费 AA 批准。aa-check 不代表办理。

定向验证使用全新隔离 PostgreSQL，PGHOST 与 ZA45_CURRENT_TEST 同为私有绝对目录，放入本次构建的 oit-tools，空库名 za45current，OIT_RELEASE_REPO 指向 oit-go ccb71c3。运行 `go test -race -tags oit_wait -count=1 -run '^TestCurrentHost$' ./cmd/oit-tools`。使用回环 OIT 合成响应，不产生员工决定。
