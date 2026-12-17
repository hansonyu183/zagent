# OIT 工具与权限核查（#43）

[工单](https://github.com/hansonyu183/zagent/issues/43) · [绑定与授权](oit-identity.md) · [实发授权范围](https://github.com/hansonyu183/oit-go/blob/505ba02552592f23a21960ee8c9caae500086947/docs/delegation.md)

## 发布契约与按权目录

[上游消费说明](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/contracts/README.md)及同提交的 [manifest](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/contracts/manifest.json)、[service OpenAPI](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/contracts/service.openapi.json)、[browser OpenAPI](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/contracts/browser.openapi.json) 是注册和权限映射来源。ZAgent 不再维护路由副本。

宿主需安装 Git 和 Python 3，指定只由受信部署端控制的本地 Git 发布检出。HEAD 应对应目标服务构建提交，不能指向开发分支。发布端负责核对运行版本和账套装配，随服务切换此检出。上游没有在线版本接口，工具不轮询远端，不读未提交文件。检查命令无需数据库或令牌。

```sh
export OIT_RELEASE_REPO=/path/to/trusted/oit-go-release
go run ./cmd/oit-tools -contracts
# 有 #235 历史时比较两版，省略基线 SHA 只输出当前清单
python3 -I cmd/oit-tools/contracts.py --report 4181f3b963088252f5335a558aba689286772676
python3 -I tests/oit/contract_report.py
# 按身份验收环境准备专用 PGHOST 和干净的发布检出
OIT_SRC="$OIT_RELEASE_REPO" tests/oit/identity.sh contracts
```

目录和调用入口每次解析本地 HEAD。提交变化时，内嵌的[消费程序](../cmd/oit-tools/contracts.py)按同一 SHA 读取三份文件，核对格式、原始摘要、两侧版本和规范化内容版本、浏览器模型、原模板注册计数以及身份和工具的唯一操作、请求、响应及权限约束。通过后一次替换进程内契约，记录提交和版本。缺失、重复、变更不兼容或读取失败时返回 unavailable，不沿用旧许可。上游要求响应包含 nativeAmount，但允许其值为 null。现有读取器遇到空金额返回不可用，不补零。未缓存人员权限。离线按模块查目录时实时换取权限，续接同样重建。仅登录而没有离线授权不能取得离线工具。调用独立重验，不能拿上一次的清单当授权。

发布报告与宿主共用校验。报告按表示、方法、路径列出 operations，保留原模板、装配条件、必需头和完整在线权限及其依据。templateOverlaps 按原模板统计，pathOverlaps 按展开路径与 x-overlap 双向核对。capabilities 依两侧同名操作和权限管理声明的 operation 配对，differentRules 列出不同的权限字段，忽略依据文件的位置差异。配对仅供核对，不代表两种请求、返回或权限可互换。diff 列增删键和 changed 旧行，新行查 operations。行摘要也覆盖请求和响应引用等变化。共享组件变动须对照整体 version。readmeChanged 单列说明变动，须人工核读。

在 oit-go 7c31386（版本 3bec9799）核得以下缺口。#242 到 #246 只有契约说明变化，停用物资单据保留获权历史读取，办理仍要求启用。

- 原模板服务 136、浏览器 178，重叠 40 对。展开后分别 152、199，重叠 37 对。88 项有在线描述。unmapped.onlineOnly 列 87 项无离线映射，其中 11 项标记 onlineTool，含 ds_012 的初始化和续页。unmapped.registrationOnly 列 262 项仅注册。closed 逐项列出 338 项没有可调用适配器的路径。另有 service.identity 核实本人和唯一离线工具 sup.v_ab.by-number。该工具仍需平台和本人实时核权。
- 权限管理服务 16 项、浏览器 26 项。5 对 GET 重叠，4 对 POST 模板展开后路径不同。16 对同能力的 checks、requires 均有差异。脚本管理服务 8 项、浏览器 12 项，路径不重叠，8 对读写权限描述相同，原生保存另需 If-Match。浏览器运行时源码读取单列，不能替代编辑。上述管理操作均未映射。另一对同能力为 AB 按号读取，浏览器多 sessionLedger 检查，只有原生服务侧有工具映射。

contracts 套件使用独立回环端口 39435，核对 oit-go 构建提交和干净状态。真实双账套验证首次登录、收权后重登、停管理、短令牌实际过期后续接、单据回读和解绑。独立临时 Git 仓库模拟新版本、损坏及回退，验证同一进程重新加载和拒绝旧契约。合成版本只验证消费行为。

### 按登录和重登加载收货目录

按 [#25](https://github.com/hansonyu183/zagent/issues/25)，受信登录适配器可为已绑定的本人启动独立的 `oit-tools -login-catalog <agent> <ledger> sup`。每次收到成功的浏览器登录，向私有 stdin 传一份原始响应 JSON，顶层补入 `model`，取自同次 HTTP 响应头 X-OIT-Model-Version。每份回一个 JSON，调用方须整体替换该账套目录，失败或断流清空。仅 tools 可交给 Agent，unmapped 供宿主核对缺口。失败时 gap 标识未通过的检查，model 含发布校验，route 为模块或路由，projection 为单据目录，permissions 为本人资源，identity 为登录或绑定。未返回单据投影无法区分服务未装配和本人不可见。登录响应含凭证，只在受信进程间传递，禁止落盘、记录或经普通工具和 Freehand 转发。入口不接收密码，不办理绑定或签发。

浏览器读取候选按模块取本人资源 read 和对应 operations 位，AB 还核对 voucher:AB 路由及唯一可读的物资类型和分组。平台允许且另有可续接的 canReadAB 才列原生按号读取。浏览器按号读取关闭。在线调用不使用离线授权。

### 在线本人 AB 与 DX

受信宿主启动 `oit-tools -online <agent> <ledger> <operator> <sup|ebm>`，首条传上述登录响应。仅使用本次返回的 tools。重登、切人、切账套或退出时关闭旧管道，等进程退出后重建。普通工具、Freehand 不得持有登录响应或该管道。只允许个人 Agent。每次调用核对发布版本、当前平台规则及绑定会话，实际请求由 oit-go 逐次核权，无独立预检。拒绝、过期或版本变化后丢弃未完成结果，重登前不续页。成功返回 state=ok 和 result。示例输入仅用于受信管道。

```jsonl
{"tool":"sup.v_ab.list","arguments":{"from":"20260201","to":"20260203"},"supplier":"S1"}
{"tool":"sup.v_ab.by-id","arguments":{"id":"21"}}
{"tool":"ebm.pay.DX.parties","arguments":{"through":"20261216"}}
{"tool":"ebm.pay.DX.bills","arguments":{"partyId":"S1"}}
```

sup 的列表仅传单据日期，按降序游标读完。省略宿主条件 supplier 返回列表。提供时须同时获权 by-id，逐单对照单头、物资头 B 的 eba_id 后仅返回匹配详情，保留存储值及引用标识，不展开 AA。ebm 需要本人 CSRF，按视图追踪独立游标。arguments 仅限可选 partyId、brandId、through，无筛选传空对象。未结按截止日含当天，省略时取当前。无币种信息，不折算，不代表全部应付或计划付款日。

2026-12-17 以 Go 1.26.6 和干净 ea08acb 跑真实处理器与独立工具进程，无模型。复用 #91 的 4f88c2c 合成样本。login 读到 23、22、21 三单，独立浏览器 API 对照日期列表，S1 的两单三行逐行核 SQL，撤权后原管道拒绝，新登录不再列出。专用 PGHOST 下 `tests/oit/identity.sh dx` 使用回环 39498，部门 B，当前和截至 20261216 均为三组、29 笔，分别净额 1322.25 和 1299.99。按原值汇总，保留负余额及零净额组。两种口径逐组逐笔对照独立 API 与 SQL 的标识和余额，撤权拒绝。contracts 复验停管理、61 秒后续接及确认不披露，payables 复验原筛选与撤权。

隔离复跑用 `MYSQL_HOME` 指向本机 MySQL 发行目录，`OIT_SRC` 指向干净的 oit-go 检出，`ZA43_EMPTY_DDL` 指向受信的 [#35 空表](research/oit-go.md#复跑-29-p0) SQL，另含 app_obj_source_list 和 app_obj_source 空表及上游 tests/firstsend/browser_ab.sql 的详情列。只含建表语句，不含选库、数据或权限。沿用 #91 的合成登录和创建人限制，运行 [tests/oit/login_catalog.sh](../tests/oit/login_catalog.sh)。使用私有 socket 新建两种数据库和回环 39496，服务仅有合成业务库 SELECT。本轮使用 MySQL 8.0.41 合成空表和 PostgreSQL 18.4。SQL 独立核 sup/v_ab、AB 和 reader 的 A。只接受当次登录投影，不得重放历史登录响应来刷新目录。

### 在线本人应付明细与来源复核

按 [oit-go #254](https://github.com/hansonyu183/oit-go/pull/254)，`onlineTools` 单独按工具名唯一匹配 `rep_ds.ds_012.query`，严格验证三个操作。清单的 x-mapping 与报告的 unmapped 按离线范围统计，不代表在线许可。与 AB、DX 独立核权。

受信宿主使用平台 PostgreSQL、OIT_RELEASE_REPO 和回环 OIT_URL。每个在线本人会话使用独占的私有管道与 socket，不需要离线签发或解封密钥。仅发现时用 `oit-tools -login-catalog <agent> <ledger> rep_ds`，输入同上。供 C、D 复核与查询时，双方设置 ZAGENT_PAYABLES_SOCKET 为当前宿主所有的 0700 目录下的同一绝对 socket 路径。

1. 启动 `oit-tools -payables <agent> <ledger> <operator>`，向私有 stdin 写同次成功的浏览器登录响应，顶层 model 取自该响应头。等待 stdout 返回 ok 和唯一工具再使用。重登、退出或换人时关闭旧 stdin，等待进程退出并以新会话重建。切勿把登录结果、管道或 socket 交给沙箱。
2. C 在 Inbox.CheckPayables 中将认证后的 Scope 转为绑定。每次交付、重试和回读分别调用，非 nil 一律停止。只复核当前报表非导出访问，不证明某一行可见。

```go
return oit.CheckPayables(ctx, oit.Binding{
    Agent: s.Agent, Identity: oit.Identity{Ledger: s.Ledger, Operator: s.Operator},
})
```

3. 查询只用受信 stdin。宿主先按同一绑定验证消息和用途，filters 必须来自验签通过的原 context.filters，arguments 为待核的两个参数。B 逐值比对，禁止把调用方自报的条件同时填到两处。示例仅含合成值。

```json
{"filters":{"ledger":"east","report":"ds_012","supplier":"S1","due_through":"2026-01-31"},"arguments":{"supplier":"S1","due_through":"2026-01-31"}}
```

每次核平台 operation:oit:rep_ds.ds_012.query、在用本人绑定和带 CSRF 的在线 _session，再以无参 GET initialize 核当前读取权和 revision。查询由工具生成执行标识，POST query 带 CSRF 且两项均勾选，按原 queryId 续页。只在完整成功时返回 result.rows 和 result.totals，失败丢弃，不导出、不下钻、不自动重投。金额按 [ds_012 口径](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/contracts/README.md) 除以 100 保留四位，不能代替未结应付。

隔离复跑需独占的本机 PostgreSQL、PGHOST 和干净的 OIT_SRC。运行 `tests/oit/identity.sh payables`，回环 39497。ce56d94 与 8692434 实测合成 worker 的真实浏览器登录、独立进程、非导出核验和限定查询。三张合成账单仅命中 1，独立 SQL 核到期日 20260131 和余额 10.0000。追加 100 行后两页合计 110.0000。缺 CSRF、换供应商或撤回 ebm_rep.pay 均停止。未联验正式员工渠道和 C、D 的验签交接。

### 合成路由未覆盖的动态分支

按 [账套目录构造](https://github.com/hansonyu183/oit-go/blob/4181f3b963088252f5335a558aba689286772676/internal/store/catalog.go) 和 [MUP 设计](https://github.com/hansonyu183/oit-go/blob/4181f3b963088252f5335a558aba689286772676/docs/plans/mup-api.md) 核查。以下仅列注册条件，不能补成某个账套已发布的 URL。

| 分支 | 待核对项 |
| --- | --- |
| 资料 | 合成配置仅七种。服务侧联系人不注册，资金账户、币种另加 master-data 子路径。浏览器编辑与服务读路径不能合并。逐账套核模块、对象、子资源、写入开关与父记录范围。 |
| 单据、期初和库存 | 样本含 AB、BB、VA 和 CX、CY。实际单据随凭证类型变化，需核对解析器及操作装配。供应商 DX、DY 和各库存视图依对象登记，另查期初基线、成本和联查目标权限。 |
| 报表 | [报表注册](https://github.com/hansonyu183/oit-go/blob/4181f3b963088252f5335a558aba689286772676/cmd/oit/httpapi/report.go) 对 ds_edt_io_pair、ds_012 另注册 GET 查询、导出、下钻。实际对象由目录确定，库存下钻按目标、仓库、单据、行定位，应付下钻按账单定位。原生报表未验证。浏览器 ds_012 非导出查询见上节。 |

## 独立进程隔离验证

[oit-tools](../cmd/oit-tools) 的工具调用模式只供受信主机按已核实的单一 Agent 启动，使用独占标准输入输出管道。默认模式由宿主传 Agent 编号作为唯一参数，提供平台 PostgreSQL 环境、回环 OIT_URL、OIT_DELEGATION_KEY 及独立随机 32 字节十六进制 ZAGENT_OIT_SEAL_KEY。不得把主机命令、环境或身份选择权交给沙箱。先按 #39 建立授权，管理侧按 [治理规则](governance.md) 核对 tool:oit 与 operation:oit:sup.v_ab.by-number。每行一个 JSON 请求。

```json
{"action":"catalog","module":"sup","ledger":"east"}
{"action":"call","module":"sup","ledger":"east","tool":"sup.v_ab.by-number","number":"AB-1"}
```

目录与执行逐次核平台策略、换取 identity-ab-v1、核 canReadAB 和本人会话。查询另由 oit-go 核当前单据范围。未开放任意路径、SQL、脚本和写入。stdio 和 Freehand 不接受或返回执行键，confirm 的宿主登记条件见下文。

按 #39 同一环境及前置条件运行 identity.sh。合成平台身份和规则由验收端写入。真实 zagent 进程 /status 未认证返回 401，独立工具进程查 east，停管理进程并核实端口关闭。保持同一管道，重启 oit-go，收回 A 后目录与调用均拒绝，恢复后可发现。west 短令牌实际过期后仍可查询，独立登录 API、SQL 与结果核对金额及来源。平台 confirm、deny 均无数据，恢复 allow 可读，解绑后不可读。浏览器空体请求分别核旧模型 409、跨账套 401、缺失及错误 CSRF 403，正确上下文因未装配写服务返回 503，未验证写成功。

## 沙箱客户端隔离联验

本机同架构的专用空 Docker 引擎和 [#39 隔离 PostgreSQL](oit-identity.md) 就绪后，指定专用 Unix socket。使用独立回环端口 39433 和随机管理端口。只运行 TestSandboxAB，不运行路由清单或恢复套件。

```sh
ZA43_SOCKET=/path/to/dedicated/docker.sock tests/oit/identity.sh sandbox
```

脚本仅将静态合成客户端导入空镜像。容器禁网、只读、非 root，无宿主挂载。宿主以固定 buyer 核对 OwnedID，用不可变容器 ID 和 ServeClient 启动一次客户端，通过标准输入输出接同一个受信 oit-tools 进程。沙箱不持有数据库连接、OIT 令牌、密钥或 Docker socket，无权指定 Agent 或操作员。

客户端先按号读 west 的 AB-1，再尝试冒充其他 Agent。工具端拒绝冒充请求，宿主停止管理进程并验证端口关闭。验收端单独取得同一绑定的短令牌，等待 61 秒并确认本人会话拒绝旧令牌后，客户端再发查询。每次成功均对照独立登录 API 及账套 SQL，核对单号、来源和合成金额 22.50。收回 v_ab 的 A 权限后下一次为 denied，恢复原权限后可读。仅在签发端撤销离线授权后下一次为 unavailable，客户端要求没有数据。现有工具将换取令牌失败统一映射为 unavailable，不能单凭该状态区分撤销和故障。

## 已运行 Freehand 的在线本人入口

宿主核对容器归属后使用独占的 zagent-tool 通道。按下节准备专用引擎和镜像。启动 `oit-tools -freehand-online <agent> <ledger> <operator>`，设置 ZAGENT_SOCKET、OIT_RELEASE_REPO、OIT_URL 和平台数据库连接。不需要离线密钥。与 -freehand、通用 toolhost 不同时占用同一监听。

- 只有受信宿主可写进程 stdin。每次登录或重登传同次浏览器登录成功响应，在顶层补入响应头对应的 model。stdout 的 ok 表示本人会话已接收，具体操作另行核权。重登替换全部投影，身份不符时清空旧状态。退出时关闭管道并等待进程退出，切换账套或人员时另启绑定进程。
- 沙箱通过镜像内的 tool.py 发送以下报文。catalog 只列目标模块和原账套可用工具。call 复查发布版本、当前平台策略及本人绑定，真实处理器检查数据范围。服务拒绝或契约变化时不返回结果，须重新登录。沙箱不能传登录材料、操作员或离线凭证。
- rep_ds 仅当受信接收端随登录传入已核实的顶层 context.filters 才开放。沿用上文的 ledger、report、supplier、due_through 四项，沙箱只能提议原 supplier 和 due_through。参数替换被拒。DX 沿用前述独立截止日规则。

```jsonl
{"action":"catalog","ledger":"east","module":"sup"}
{"action":"call","ledger":"east","module":"sup","tool":"sup.v_ab.source","arguments":{"number":"AA-1","item":"2"}}
```

### 原生在线采购前置读取

按 [#257](https://github.com/hansonyu183/oit-go/pull/257) 的 service-self 映射，sup 还可发现下列工具。核同次浏览器模型、voucher:AB 路由和 allPermissions 各 read 位，原生 _session 另核本人和 CSRF。业务 GET 固定服务表示，不发浏览器模型头。AA 权限对象按定义解析，样本为 order_read，不要求 AA 路由。

| 工具 | 字符串参数 | 读取权 |
| --- | --- | --- |
| sup.v_ab.sources | 无，受信端成对续游标，空页仍检查下一页 | AA 和 AB |
| sup.v_ab.source | number 为 AA 单号，item 为行号 | AA 和 AB |
| sup.v_ab.definition | 无，审核方式可空 | AB |
| sup.v_ab.numbering | date 为 YYYYMMDD，仅预览，不占号 | AB |

上述读取目录不开放办理、posting 或任意 URL。仅在线宿主可另接[员工逐次确认的原请求](aa-current.md#freehand-触发原请求)。离线按号读取不变。

### #43 隔离验收

以 Go 1.26.6、PostgreSQL 18.4、MySQL 8.0.41、干净 oit-go 7c31386 和 Freehand 0.1.5 运行。专用禁网容器内回环模型只生成 bash 调用并回显工具消息。每轮两次模拟模型请求、一次真实工具调用，使用新对话隔离旧结果。同组重登和撤权保持同一容器和工具进程。准备好专用 ZA43_SOCKET、MYSQL_HOME、OIT_SRC 和前述空表；PG 套件另需专用 PGHOST。

```sh
tests/oit/login_catalog.sh agent
tests/oit/login_catalog.sh freehand
tests/oit/identity.sh dx freehand
tests/oit/identity.sh payables freehand
tests/oit/identity.sh contracts
```

1. agent 在回环 39499 复用 [#258 合成登录](https://github.com/hansonyu183/oit-go/blob/7c31386c0200c1d895a436dac12e310b9c5b155e/tests/agent/browser-purchase.sh)。服务只读，验收端在临时库收回 AA 权限。manager 取得来源列表和 AA-1 第 2 行，余量 5.0000 与独立 GET 和 SQL 一致。另核 AB 定义。无 ebm 目录。撤权后原调用 403 且无数据。重登后两项来源消失，编号预览 AB-20260102-001 仍可用。错人重登失败且旧目录不可用。
2. 其余三组复用上述 AB、DX 和 ds_012 数据与对照结果。Freehand 回读日期列表和 21 号详情，DX 的 S3 两笔净额为零，ds_012 的 S1 余额为 10.0000，替换为 S2 无数据。回环验收代理在真实处理器返回第二页后收紧平台策略，Freehand 仅获 403，未收到已读取的明细。
3. contracts 验证管理停机、短令牌实过期后续接、撤权和确认不披露。管理端持久等待及已运行沙箱续接的独立证据见下文。正式员工交互和其他框架分别验收。

## Freehand 按号调用

受信宿主在上述环境中另设专用 Docker 的 ZAGENT_SOCKET，运行 `oit-tools -freehand buyer`。沙箱归属由宿主按 Agent 校验，固定容器 ID 后经 ServeClient 运行镜像自带的 `python -I /opt/tool.py serve`。此接法独占该沙箱的 zagent-tool 通道，不能同时启动通用 toolhost 的同名监听。共享适配器不变，通用工具并存需另行协调。

Freehand 通过原生 bash 工具将上文一行请求送入 `python -I /opt/tool.py`。响应沿用 code 和 data 外层，data 是原工具结论。成功为 200，非法请求为 400，明确拒绝为 403，其余为 503。客户端遇到非 200 退出 1，不能因失败重放、转用其他身份或跳过确认。

按 [Freehand 运行环境](freehand.md) 和 [隔离账套](oit-identity.md) 准备同一专用引擎和干净的 oit-go 发布源码。以下仅运行真实框架用例，使用回环 39434 和随机管理端口。

```sh
export ZA43_SOCKET=/path/to/dedicated/docker.sock
docker -H "unix://$ZA43_SOCKET" build -t za43:freehand adapters/freehand
tests/oit/identity.sh freehand
```

TestFreehandAB 使用禁网容器、Freehand 0.1.5、真实适配器与独立工具进程。沙箱回环模拟模型只给出调用命令并回显实际 tool 消息，不提供期望金额。验收端独立登录 API 并读 SQL，按金额、来源、单号核对完整回包。随后收回合成角色 v_ab 的 A 权限，同容器新会话重查，避免携带上一轮可见数据。仅允许 403 和 denied，无单据、身份或凭证字段。两轮各两次模拟模型请求、一次真实工具调用。

## 关闭项与跨线边界

1. 发布清单标记 partial。缺动态账套完整组合、服务装配、请求体子操作及全量人员权限投影。脚本与权限管理已有在线描述，仍缺 Agent 映射和离线范围。其他报表和写操作不开放。不得以登录资源、原始角色行、管理员标记或浏览器重叠路径补权。
2. OIT 来源只适配上述九项在线工具及原生按号读取。[本地 Excel 包](../tests/oit/payables_xlsx.md)复用在线 DX 两项读取，单独核验工具许可及文件创建权，不调用 OIT 导出。正式员工渠道与同版管理确认集成仍依赖 #67，默认构建无管理适配器时确认操作暂停。此前临时组合 #67 c423e8b 与 B 候选，在 ea08acb 运行 wait，管理中断、原键对账、同一等待 ID、未批准不交付通过。此前合成客户端、Freehand 和固定管理候选的证据单列，未计作当前整套员工渠道联验。

## 单张 AB 引用现权复核（#43、#40）

受信主机以既有工具端环境运行 `oit-tools -ab-reference`。工具进程与 C 宿主同一系统账号，设置相同的 `ZAGENT_AB_REFERENCE_SOCKET` 绝对路径，使用独占 0700 目录，与恢复和确认套接字分开。OIT 凭证和发布检出留在工具端，不把套接字或身份选择权交给沙箱。该模式只处理来源复核，按连接隔离 Agent，不接收普通工具调用。

C 每次交付、重试、回读均须先按 [#250 契约](https://github.com/hansonyu183/oit-go/blob/0c4a8fd16b4e9d2bca6f531a409200853393613a/docs/message-proof.md) 验证证明、用途及原消息，解析本人 scope，按原消息映射取出唯一的 AB 引用 doc。在 CheckSource 中调用

```go
caller := oit.Binding{Agent: scope.Agent, Identity: oit.Identity{Ledger: scope.Ledger, Operator: scope.Operator}}
return oit.CheckABReference(ctx, caller, doc.Ledger, doc.Number)
```

仅本次返回 nil 可以继续。不能从当前文本或主账套补全、替换引用。工具端要求引用账套与本人账套一致，验证发布契约、本人绑定、用户 Agent、平台 allow 和离线按号读取的现权及单据范围。只回布尔值。confirm 在此入口始终停止，不登记或消费确认。校验失败或无法核实均停止，不得复用结论或剥离引用继续。

在专用 PostgreSQL 上设置 PGHOST 和指向干净 0c4a8fd 的 OIT_SRC，运行 `tests/oit/identity.sh reference`（回环 39495）。合成 west/worker 的 AB-1 可用，跨账套、错操作员和 confirm 均停止。仅收窄创建人范围后复核停止，独立本人 API 返回 404，账套 SQL 确认原单与角色读取动作仍在。未验 C 的消息验签、原引用映射及正式渠道联动。

## AB 原请求等待（#43 与 #46 分支联验）

[受信宿主](../cmd/oit-tools/executions.go)仅处理本人按号读 AB。宿主私有命令 `oit-tools -begin <agent>` 从标准输入读取一行 call，策略为 confirm 时生成独立 UUID，返回状态和已保存的执行键。相同参数再次发起是新操作。宿主须保留原键，重启或登记结果未知时使用 `oit-tools -resume <agent> <key>`，不再提交参数。普通工具通道每次 call 都是新操作，不能指定执行键、Agent 或操作员。

- 宿主在 Wait 前将账套、当前绑定操作员和单号加密存入 oit_ab_requests，认证数据包含 Agent 与执行键。复用 ZAGENT_OIT_SEAL_KEY 分域派生 AES-GCM 和证据摘要密钥。
- 仅当前策略为 confirm 且调用与原请求相符时进入等待。登记失败返回 unavailable，成功只回 confirm。原请求即使遇到策略变化也不会进入普通查询的披露路径。
- 按 [#67 固定契约](https://github.com/hansonyu183/zagent/blob/15d1d17e41e05c232ef11a688c8d3b29a5bb57d7/docs/oit-entry.md#46-独立宿主等待和管理恢复对账)，首次登记调用 Wait，管理停机时仍可登记。恢复只调用 Reconcile。宿主与管理进程使用同一受信系统账号、平台库和独占 0700 目录下的绝对路径 `ZAGENT_CONFIRM_SOCKET`，不传给沙箱。两端回读的 ID、状态一致才算对账成功。管理不可达、记录缺失或复核失败时返回 unavailable，保留原键，不补建或换键重投。对账不能充当 Ready。
- Current 传回原键调用 abCurrent，按绑定重新换取离线授权并查当前单据范围。绑定和操作由宿主提供，单号的 HMAC-SHA256 同时用作 Target 和 Parameters，金额的独立域摘要用作 Baseline。只核对该只读投影，不代表凭证版本。等待记录留在管理端。
- 含 #67 的集成树使用 `go build -tags oit_wait ./cmd/oit-tools` 和 `tests/oit/identity.sh wait`。独立 #69 未链接 #67 时，普通通道仅暂停，-begin 可保存原请求，但登记和续办返回 unavailable。此时仅保存的原请求没有等待记录，后续对账也不会补建。

### 批准后的单次读取（#67 15d1d17e）

受信宿主单独运行 `oit-tools -deliver <agent> <key>`，只向宿主私有标准输出交付一次。初次 Wait 成功后，宿主将返回的确认 ID 写入原执行记录的 confirmation_id。交付按 Agent 和持久键恢复原操作与该 ID，不接受外部指定的确认 ID。旧记录或登记结果未知时若未保存 ID，只能对账，不能交付。`-resume` 不写入确认 ID、不消费或返回业务数据。

每次尝试通过 [WatchManager](https://github.com/hansonyu183/zagent/blob/15d1d17e41e05c232ef11a688c8d3b29a5bb57d7/docs/oit-entry.md#46-消费期间的管理实例核验) 新建专用连接，将同一连接的 Ready 交给 Consume，提交成功后在返回前再核验一次。只返回本次 Current 核权取得的 AB 结果。检查失败即丢弃，不重连、不重投。结果未知时由受信宿主用原键执行 `-resume` 对账，不补发。管理可用性只在各检查时点成立，无法与提交及披露组成原子操作。未链接 #67、缺批准或管理不可用时返回 unavailable。普通工具和 Freehand 报文不能指定执行键、确认 ID 或交付指令。实际员工证明递交和正式渠道调用仍未接通。

本轮 `tests/oit/identity.sh wait` 核对宿主保存的 ID 与管理端一致，缺批准和缺记录时不交付，普通通道拒绝控制指令。临时独立进程联验使用 #67 的 testChoices 临时签名和私有 decide。批准后停管理，交付失败且未消费。恢复后按原键对账仍为 approved，独立进程交付 west 的 AB-1 一次，金额 22.50 与独立 API 和 SQL 一致。SQL 回读 consumed，重放无数据。未验证真实员工签名渠道。

#### 原生登录签发与一次交付（#67 42ecdd1）

在专用本机 PostgreSQL 上设置 PGHOST=127.0.0.1、PGPORT、PGUSER 和 PGPASSWORD，确保回环 39494 空闲。执行 [tests/oit/employee.sh](../tests/oit/employee.sh)。脚本使用本仓库已提交的 HEAD，需本地有 #67 的 42ecdd1 和 OIT_SRC（默认相邻 oit-go）中的 #274 候选 505ba02 和 #245 合并提交 29df540。工具服务连接 505ba02。#67 内嵌签名夹具仍固定在 29df540，仅供历史回归。现行独立确认验收见 [purchase_live.py](../tests/oit/purchase_live.py)。脚本在临时目录组合固定代码，复用 [签发夹具](https://github.com/hansonyu183/zagent/blob/42ecdd199740450a4ffb3127245646bdc23e75b9/tests/management/employee.sh) 与同包测试函数 decideEmployeeAB。受信工具测试进程通过私有管道按原键提供每次重新核验的证据，决定方法只在管理包测试内调用。

隔离验收使用合成 west/worker 与 buyer。独立工具进程 -begin 后，oit-go 原生登录和签名逻辑处理夹具给出的选择。D 首次决定生效，反向选择冲突。`-deliver` 返回 AB-1，来源与合成绑定 west/worker 一致，金额 22.50 与独立本人 API 和账套 SQL 对照，重复交付无数据。平台 SQL 按同一执行键、确认 ID 核对 waiting、approved、consumed 及决定和消费时间。签发在监听前运行，密钥为临时生成，未验真实员工界面、正式密钥部署或跨项目生产递交。

#### 前版宿主方法联验（a32fa30）

临时 TestLocalDelivery 竞态联验使用独立 zagent 管理进程、私有 Unix 套接字和管理包内临时 Ed25519 测试签名。真实 oit-go 29df540、PostgreSQL 18.4、回环 39493。重建工具宿主后，正常消费仅发出一次 AB 按号查询，west 合成 AB-1 的来源和金额 22.50 经独立 API 和 SQL 核对。另一次在 AB 查询响应返回宿主前重启管理进程，新进程已监听同一路径，旧连接仍失败，宿主无数据、无重试。按原键对账仍为原 ID、approved。SQL 共两条记录，仅一条 consumed。

#### 前版受控生命周期联验（#67 19dced6）

临时隔离联验使用管理包内的临时 Ed25519 测试签名、私有决定方法和受控生命周期。真实 oit-go 29df540、PostgreSQL 18.4、回环 39493。重建宿主后，批准的请求在消费时只发出一次 AB 按号查询，west 合成 AB-1 的来源与金额 22.50 经独立 API 和 SQL 核对。拒绝、缺 Ready、错配 ID 和重放均无数据。提交成功后在交付前停止生命周期，SQL 已为 consumed，仍无数据。未验证真实员工渠道或提交丢回执。

### 早期回调联验证据（2026-12-17）

B 单独运行 `OIT_RELEASE_REPO=/path/to/clean/oit-go go test -race -count=1 ./cmd/oit-tools` 检查受信参数、回调键和报文边界。另在 487dc3f 独立工作树叠加本轮 B 改动，取 f3ecc4b 的 management/confirmation.go、management/service.go 和 tests/oit/fixture.go。仅临时联验适配器引用 D 类型，复用 identity.sh 隔离夹具定向运行 TestWaitIntegration（Go 1.26.6，竞态检查）。使用干净 oit-go 678d21c5bd1f83690a5b406d5135d59db58b0e52、回环 39493、私有 PostgreSQL 18.4。原键与独立摘要密钥由验收宿主随机生成。

- 独立操作员 API 和账套 SQL 对照 east、west 的 AB-1，金额分别为 11.25、22.50。重建宿主对象后同键回读同一 ID，同参数新键和另一账套新键各有独立记录。
- 同键换账套、同账套同金额换单号、原金额变为 11.26 均冲突。操作员不符、east 撤权（独立 API 403）、west 创建人范围收窄（404）均不能回读。逐次核对响应仅含状态。独立 SQL 只见三个不同 ID，均为 waiting，决定和消费时间均为空。

## AA 引用 AB 的受信只读核验

从 [oit-go #266](https://github.com/hansonyu183/oit-go/blob/ae86e70/contracts/README.md) 起单独核对 onlineActions。受信宿主运行 `oit-tools -aa-check agent ledger operator`，私有标准输入先传同版本人浏览器登录，再传一份按本地 AACheck 定义保存的原动作快照。限定建单、修改、送审、撤回、审核、反审核。要求在线身份、CSRF、已发布来源读取、AA 和 AB 读取资格、来源策略允许且动作策略要求确认。将内部 phase 分别映射到只读 POST /api/v1/sup/v_ab/permissions 和 /api/v1/sup/v_ab/results，请求体不含 phase，不开放办理路由，不给沙箱提供核验入口。

permission 成功返回 confirmation-required，仍须逐次明确确认。result 成功只返回 snapshot-matched，不能证明请求 UUID 已执行，仍需按号和 ID 回读。其余情况停止，结果不明保留未决，禁止重投。独立的[受信确认宿主](aa-current.md)负责消费、单次办理及回读，普通工具和离线边界不变。

## 应付汇总交付到 Nextcloud

沿用在线本人 Freehand 入口。受信登录的 Context.Document 指定完整 CSV 目标。通过 [nextcloud 通用工具](tools.md) 交付，要求该工具按人部署获权。报表调用方不接收地址或凭证。示例仅为合成参数。

```json
{"action":"catalog","module":"nextcloud","ledger":"east"}
{"action":"call","module":"nextcloud","ledger":"east","tool":"nextcloud","arguments":{"through":"20261216","target":"writer:team:finance:balance.csv"}}
```

复用本地 Excel 的两次 DX 未结汇总和明细读取。UTF-8 CSV 保留账套、截止、币种适用范围、供应商、笔数、账单 ID、金额、已核销、未结及来源路径。受信报表的工具输入含编码后内容最多 1 MiB。超限或无权时不转存。未覆盖全部应付、汇率折算和线上文档验收。
