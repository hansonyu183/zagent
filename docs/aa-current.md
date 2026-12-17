# 受信采购确认现权连接（#45）

依赖 #150 的发布校验和 [#148 管理连接](management.md)。用 `go build -tags oit_wait ./cmd/oit-tools` 构建。管理与工具配置同一个私有 ZAGENT_CONFIRM_CURRENT_SOCKET，沿用 ZAGENT_CONFIRM_SOCKET、发布仓库、授权及密钥配置。运行 `oit-tools -confirm-current`，保持宿主私有标准输入打开。管理连接只读一个原执行键 JSON 字符串和换行，返回单份 OperationEvidence 或关闭。既有按号 AB 读取从持久键恢复，同次现权和投影重新计算，管理端比对原摘要，交付仍走 WatchManager 和 Consume。

AA 来源的六种 AB 操作由受信宿主独占标准输入输出，每次一条 JSON。

1. Mode 为 begin，Original 包含 Agent、Ledger、Operator、原在线 Login 和 Check（#266 aa-check 的 permission 请求）。收到 execution 的 result 后由宿主持久保存独立键，再回写该键的 JSON 字符串确认保存。此后登记 Wait，返回状态及确认 ID。操作名只按正式清单生成。工具或模型不能选择身份、原键、目标或批准。
2. 登记结果未知或提交前重启仅用 Mode 为 resume、原 Key 与原 Original 调 Reconcile。不能补建、重投或改用重登后的令牌。现权、会话、原请求、版本、AB 基线及 AA 行任一不符均不能继续。
3. 会话仅在进程内持有，Mode 为 forget 加 Key 移除，退出或过期后不可用。决定时再次核对，证据不带单号、数量或令牌。确认状态不授权写入。aa-check 不代表办理。
4. 取得本人批准后，宿主发送 `{"Mode":"apply","Key":"原执行键"}`。此命令不接收新参数。只有同一管理连接有效、原动作 Consume 提交成功并确认存下核对材料时，才会提交一次。办理前必须具备 sup.v_ab.by-number、sup.v_ab.posting 的 allow 读取策略。建单须有定义与编号预览读取权，确认时同时固定当前定义和下一编号。既有单每次从原 ID 的 posting 取同 revision 的完整 receipt。上游仅在已明确启用的环境按本人现权办理，不扩展离线授权。
5. 提交后或丢回执时先用 aa-check result，按号回读再对照 ID 的 posting、状态、来源及 revision。仅回 snapshot-matched 或 unresolved。上游没有请求 UUID，匹配仅说明当前快照符合原操作，不能作为唯一执行或库存、应付、日志独立验收证明。未决禁止重投。仅以 Mode 为 verify 加原 Key 和 Original 再核。oit_aa_results 用托管密钥加密提交前 receipt 和 revision，仅修改的 result 带 before，建单只存密封标记，均绑定原会话、身份、参数和键。消费与提交之间中断也可能保持未决。

定向验证使用全新隔离 PostgreSQL，PGHOST 与 ZA45_CURRENT_TEST 同为私有绝对目录，放入本次构建的 oit-tools，空库名 za45current，OIT_RELEASE_REPO 指向 oit-go ccb71c3。运行 `go test -race -tags oit_wait -count=1 -run '^TestCurrentHost$' ./cmd/oit-tools`。使用回环 OIT 合成响应，不产生员工决定。

## 办理和丢回执联验

在 #157 和 #148 组合树，使用全新私有 PostgreSQL 空库 za45action，PGHOST 与 ZA45_ACTION_TEST 同为独占绝对目录，OIT_RELEASE_REPO 指向 81dfb7e。Go overlay 只为测试复用管理包内合成签名函数。业务端是回环夹具，未接真实员工或业务库。

```sh
go build -race -tags oit_wait -o "$PGHOST/oit-tools" ./cmd/oit-tools
printf '{"Replace":{"%s/internal/management/aa_action_test.go":"%s/tests/oit/aa_action_test.go.txt"}}' "$PWD" "$PWD" > "$PGHOST/overlay.json"
go test -overlay "$PGHOST/overlay.json" -race -count=1 -tags oit_wait -run '^TestPurchaseConsumption$' ./internal/management
```

## 员工终端与受信宿主

依照 [oit-go #270](https://github.com/hansonyu183/oit-go/blob/c19d545/docs/employee-confirmation.md) 用专用 oit-confirm 实例承载登录和确认。受信宿主构建 `go build ./cmd/oit-purchase`，建立两对私有 Unix 双向流。

- 第一对分别交给 oit-confirm 的 requests-fd 和 oit-purchase 的文件描述符 3。
- 第二对一端用作 oit-tools -confirm-current 的标准输入和输出，另一端由 oit-confirm 的 current-fd 与 oit-purchase 的文件描述符 4 共享。只允许这两个读写方按顺序交接。
- oit-purchase 无参数，私有标准输入每次只收上述 Original 对象。调用方读到 execution 后先持久保存原键，再回写同一键字符串。随后由终端独占工具流，员工看清操作、本人、影响、单号和来源后选择并输入当次 OIT 口令。选择、口令、证明及确认 ID 均不能从宿主输入。
- recorded 也可能是拒绝。终端交回流后，宿主按原键及原件 resume，核同一确认 ID 和 approved 才调用 apply。拒绝返回 rejected。超时、断流或状态不明保持未决，退出时停用该组流；用原键和原件按上节区分登记对账和办理后核对，禁止重新发起。不要向模型开放任一描述符。

## 六项真实办理与独立回读

在 ZAgent 根目录设置 OIT_SRC 为干净的 oit-go c19d545 检出、MYSQL_HOME 为 MySQL 8.0.41 发行目录，使用 Go 1.26.6、PostgreSQL 18.4、OpenSSL 3 和 Python 3 运行 `python3 -B tests/oit/purchase_live.py`。合成期初取自主线可达的 42ca145，与上游原引用 4f88c2c 文件树完全相同。无需现有服务、业务 DSN 或个人密钥。

脚本只使用本轮新建的私有 Unix socket 数据库和回环进程。沿用上游 tests/receipt 原生结构、AA-91、期初流水和 workflow.sql 两个角色。PostgreSQL 的 AA-91 配置不能启用 browserVouchers，直接登录有路由但权限集为空。将本轮生成的合成账套装入独立 MySQL，补齐目录和展示结构，通过 -check-schema 后走真实浏览器登录、本人绑定、工具进程及管理决定。伪终端用合成员工选择和当次口令驱动真实 oit-confirm、zagent-confirm、管理进程及 oit-purchase。专用 Ed25519 种子仅供本轮隔离终端使用。已覆盖正式签发链，未验真人交互、Agent 自主调用或离线办理。

制单人引用第 1 行建单 2 U、修改为 3 U、送审、撤回、再送审。审核人审核及反审核。第一次审核成功后回环代理截断回执，反审核后重新送审，第二次另行确认、正常接收回执。两轮均按原单号独立 GET，并用只读 SQL 逐步核对数量、金额、引用、状态、库存、供应商余额、本单账单和流水、操作日志及操作员。两次审核各新增 339，应付从期初 40 到 379，库存从 12.5 到 15.5，反审核恢复。制单人越权和审核人明确拒绝均不发审核请求，原记录不变。

## Freehand 触发原请求

复用 [在线沙箱通道](oit-tools.md) 和上面的 oit-purchase。宿主为一次原请求准备以下输入。

- 建立私有 Unix socketpair，一端接 oit-purchase 的 stdin 和 stdout，另一端作为 `oit-tools -freehand-online <agent> <ledger> <operator>` 的描述符 3。不要混用两个进程的描述符编号。前一原件的最终回执读完后才可交接下一原件，断流或未决按原键核对。
- 仅为在线宿主设置 ZAGENT_PURCHASE_EXECUTION，指向宿主私有持久目录内该原请求独占的绝对文件名。目录不可挂载到沙箱。宿主在首次触发前独占创建文件，收到 execution 后同步落盘再确认保存。恢复时保留同一文件，即使为空也不能换名重试。不要把口令或会话写入该文件。
- 首份私有登录响应的顶层 context.purchase 传原 Check，phase 为 permission。宿主保留原件，重登不会继承或重新分配此次办理。每份新原件另启在线工具进程。未提供交接条件时沿用普通读取目录。

通过本人会话、发布、来源、读取策略和动作确认策略检查后，sup 目录只追加本次动作，例如 sup.v_ab.approve。沙箱按原账套 call，不传参数。首次返回 pending，须在员工终端独立确认。后续相同 call 仅查询进度，可得 pending、rejected、snapshot-matched 或 unresolved。工具的 ok 只表示状态可读。未决交回受信宿主，不能当作失败重新发起。模型看不到原件、键、确认 ID 或办理响应。

在上节环境另备独占 ZA43_SOCKET 和 za43:freehand 镜像，执行 `python3 -B tests/oit/purchase_live.py --freehand`。两个断网 Freehand 0.1.5 容器分别代表制单人和审核人，回环模型只驱动工具调用。覆盖原件参数篡改拒绝、六项办理、审核拒绝及另行确认后成功响应截断。逐步复用上节 API 和 SQL 核对，截断后只允许一次审核请求。正常审核对照和越权沿用上节独立验收。合成员工通过正式终端签发，不涉及真人交互或离线办理。

## 办理结果未决时单独核对

已提交或无法确定提交结果时，受信宿主可启动一次 `oit-purchase -verify`。不连接员工终端，不启动新办理。登记阶段的未知结果仍按前文 resume 处理。

1. 为恢复进程准备一对新的私有 Unix 流，一端接 `oit-tools -confirm-current` 的 stdin 和 stdout，另一端交给 `oit-purchase -verify` 的描述符 4，不传描述符 3。沿用原数据库、托管密钥和管理连接，工具监听使用独占私有路径。
2. 为核对进程设置 ZAGENT_PURCHASE_EXECUTION，指向之前保存的原键文件，使用私有绝对路径，内容为原始键字符串，无 JSON 引号及换行。私有 stdin 提供同一份 Original，含原会话与 permission 请求。不要传新登录、审核决定或确认 ID。会话丢失或失效时保留未决，不落盘保存令牌。
3. 只发送一次 verify。stdout 仅返回 snapshot-matched 或 unresolved 状态。断流、启动失败、无回执或原件不可核都保留未决。保留原键，禁止重投。快照匹配的含义与前文相同。

按六项真实办理的环境运行 `python3 -B tests/oit/purchase_live.py --verify`。完成建单、修改和送审后，回环代理截断真实审核的成功响应并暂时拒绝 aa-check。确认已消费，首次核对与新进程核对均未决。恢复接口后另一组新进程凭原件和原键核对成功。独立 API 和 SQL 核对审核状态、日志、库存和应付，要求只有一笔审核请求且恢复前后业务记录一致。正常审核对照复用 #166。本项覆盖采购宿主和工具新进程，原会话由受信调用方保留。
