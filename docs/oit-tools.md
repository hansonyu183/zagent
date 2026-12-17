# OIT 工具与权限核查（#43 未完成）

[工单](https://github.com/hansonyu183/zagent/issues/43) · [绑定与授权](oit-identity.md) · [实发授权范围](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/agent-grants.md)

## 可复核基线

在干净的 oit-go 检出上运行，OIT_SRC 默认指向相邻仓库。脚本只读指定提交的 git archive，在临时副本通过 Go overlay 观察两个 ServeMux 实际注册，保留原 HandleFunc 调用。默认核对 HEAD，可传完整提交号。版本、模型或路由变化时失败并要求复核。该检查不自动发布工具，也不验证部署站点。

```sh
python3 tests/oit/catalog/check.py
tests/oit/identity.sh
```

2026-12-17，oit-go d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20，oit-application-model-27。[逐项清单](../tests/oit/catalog/routes.tsv) 含 135 条浏览器、129 条服务注册，其中 39 对方法和路径模板完全相同。固定注册 135 条，FixtureRouting("ky") 合成配置额外 125 条，启用 AgentGrants 额外 4 条。各账套动态对象、服务装配和数据范围可能不同。未将 264 条注册计作 264 个可用操作。

- 两种表示共用 /api/v1。服务用 X-OIT-Client 为 service，浏览器带模型版本、账套、会话，写操作遵守 CSRF。按表示、方法、模板和子操作分别核对。浏览器单据工作流的 path=body 表示路由动作与请求动作的对应关系，如 approve 对 check。
- operations 和 checks 是人工核查索引。字母为 MUP 动作，竖线表示任选，scope 包括对象和数据范围，owner、delegation、workflow 标记归属、委派或流程条件。review 标记 93 行仍有细项待核，包括来源、写入、报表和动态配置。其余行也不能据此发放权限。脚本源码要求专门的管理资格，服务用 If-Match，浏览器用 revision。MUP 角色、成员、组和授权两套动作名、管理范围、基线约束不同，权限项维护不能从服务读路径推导写权。
- [路由注册](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/cmd/oit/httpapi/router.go)、[权限管理](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/usecase/access.go)、[工作流](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/usecase/approval.go) 和 [会话限制](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/cmd/oit/httpapi/session.go) 可交叉复核。服务 GET sup/v_ab/{key}/{value} 分三个分支，只有 by-number/{number} 获短令牌许可，编号和过账查询均关闭。浏览器同类查询不能替代。

### 合成路由未覆盖的动态分支

按 [账套目录构造](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/internal/store/catalog.go) 和 [MUP 设计](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/docs/plans/mup-api.md) 核查。以下仅列注册条件，不能补成某个账套已发布的 URL。

| 分支 | 待核对项 |
| --- | --- |
| 资料 | 合成配置仅七种。服务侧联系人不注册，资金账户、币种另加 master-data 子路径。浏览器编辑与服务读路径不能合并。逐账套核模块、对象、子资源、写入开关与父记录范围。 |
| 单据、期初和库存 | 样本含 AB、BB、VA 和 CX、CY。实际单据随凭证类型变化，需核对解析器及操作装配。供应商 DX、DY 和各库存视图依对象登记，另查期初基线、成本和联查目标权限。 |
| 报表 | [报表注册](https://github.com/hansonyu183/oit-go/blob/d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20/cmd/oit/httpapi/report.go) 对 ds_edt_io_pair、ds_012 另注册 GET 查询、导出、下钻。实际对象由目录确定，库存下钻按目标、仓库、单据、行定位，应付下钻按账单定位。合成样本只有资格查询和目录，未验证报表数据、底层资格、导出或下钻。 |

## 独立进程隔离验证

[oit-tools](../cmd/oit-tools) 只供受信主机按已核实的单一 Agent 启动，使用独占标准输入输出管道。默认模式由宿主传 Agent 编号作为唯一参数，提供平台 PostgreSQL 环境、回环 OIT_URL、OIT_AGENT_KEY 及独立随机 32 字节十六进制 ZAGENT_OIT_SEAL_KEY。不得把主机命令、环境或身份选择权交给沙箱。先按 #39 建立授权，管理侧按 [治理规则](governance.md) 核对 tool:oit 与 operation:oit:sup.v_ab.by-number。每行一个 JSON 请求。

```json
{"action":"catalog","module":"sup","ledger":"east"}
{"action":"call","module":"sup","ledger":"east","tool":"sup.v_ab.by-number","number":"AB-1"}
```

目录与执行逐次核平台策略、换取 identity-ab-v1、核 canReadAB 和本人会话。查询另由 oit-go 核当前单据范围。未开放任意路径、SQL、脚本和写入。confirm 仅暂停，不保存待批单或自动重放。

按 #39 同一环境及前置条件运行 identity.sh。合成平台身份和规则由验收端写入。真实 zagent 进程 /status 未认证返回 401，独立工具进程查 east，停管理进程并核实端口关闭。保持同一管道，重启 oit-go，收回 A 后目录与调用均拒绝，恢复后可发现。west 短令牌实际过期后仍可查询，独立登录 API、SQL 与结果核对金额及来源。平台 confirm、deny 均无数据，恢复 allow 可读，解绑后不可读。浏览器空体请求分别核旧模型 409、跨账套 401、缺失及错误 CSRF 403，正确上下文因未装配写服务返回 503，未验证写成功。

## 沙箱客户端隔离联验

本机同架构的专用空 Docker 引擎和 [#39 隔离 PostgreSQL](oit-identity.md) 就绪后，指定专用 Unix socket。使用独立回环端口 39433 和随机管理端口。只运行 TestSandboxAB，不运行路由清单或恢复套件。

```sh
ZA43_SOCKET=/path/to/dedicated/docker.sock tests/oit/identity.sh sandbox
```

脚本仅将静态合成客户端导入空镜像。容器禁网、只读、非 root，无宿主挂载。宿主以固定 buyer 核对 OwnedID，用不可变容器 ID 和 ServeClient 启动一次客户端，通过标准输入输出接同一个受信 oit-tools 进程。沙箱不持有数据库连接、OIT 令牌、密钥或 Docker socket，无权指定 Agent 或操作员。

客户端先按号读 west 的 AB-1，再尝试冒充其他 Agent。工具端拒绝冒充请求，宿主停止管理进程并验证端口关闭。验收端单独取得同一绑定的短令牌，等待 61 秒并确认本人会话拒绝旧令牌后，客户端再发查询。每次成功均对照独立登录 API 及账套 SQL，核对单号、来源和合成金额 22.50。收回 v_ab 的 A 权限后下一次为 denied，恢复原权限后可读。仅在签发端撤销离线授权后下一次为 unavailable，客户端要求没有数据。现有工具将换取令牌失败统一映射为 unavailable，不能单凭该状态区分撤销和故障。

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

## 未通过项

1. 上游未发布完整 OpenAPI、逐操作权限映射和可同步的版本化清单。登录资源、原始角色行和管理员标记不足以生成授权。离线仅开放本人会话及上述 AB 读取，缺其他业务、浏览器、脚本、权限管理、报表和写操作的令牌范围。
2. ZAgent 尚未完成基于上游发布物自动同步、登录与重登全量重建、全部动态对象核对。已验合成客户端和 Freehand 的 AB 只读路径，未验真实付费模型、正式工具包部署、平台审批等待队列和恢复对账。接入共享入口前需与对应模块协调。保留草稿，不关闭 #43。
