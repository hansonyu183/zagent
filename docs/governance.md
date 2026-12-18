# 用户、权限、模型与费用管理

[#41](https://github.com/hansonyu183/zagent/issues/41) 使用[管理服务](management.md)的管理员会话和操作审计。Web 进入「平台治理」，从「管理配置」选择一行编辑并保存。CLI 运行 `zagentctl govern ACTION`，标准输入第一行密码，第二行为对应的 [JSON 请求](../contracts/governance.yaml)。查询空参数传 `{}`。每个动作对应 `POST /governance/ACTION`。

## 用户与独立 Agent

- create 为用户建立唯一同编号 Agent。独立 Agent 填 dedicated、部门编号（公司直属用 company）和负责人用户编号。编号使用 1 至 63 位小写字母、数字、下划线或短横线，以字母或数字开头。
- sync 需要主账套开启 organization，当前在线本人同时具备平台和 OIT 管理员资格。按账套与操作员匹配已有绑定，排除已登记的独立账号，只新增未启用用户。首次授权登录就会启动[组织刷新及停用处理](organization.md)。登录前先登记专属账号，已有手建用户先用 associate 关联主账套，避免生成额外候选。department 设置归属，组织单元不自动推断为部门。
- 关联时通过 [OIT 身份模块](oit-identity.md)预留身份，预留独立提交。中断时用相同编号和身份重试。用户须完成首次本人绑定，独立 Agent 如需 OIT 只能绑定专属账号。activate 在启用时核验绑定，负责人身份不传递。业务调用仍须通过来源系统授权。

## 权限

template 以 name 完整替换规则，assign 将一个模板应用到一个范围。effective 按 enterprise、department:部门编号、agent:编号依次覆盖同名规则。check 在每次请求读取已提交配置，未启用、缺少许可及拒绝返回 403。confirm 要求调用侧取得批准，不能直接执行。Web 每行填一个键值，接口使用 rules 对象。

```text
tool:files=allow
operation:files:send=confirm
network=allowlist
network:example.org:443=allow
document:work:read=allow
document:work:space:folder:file:read=deny
```

[工具服务](tools.md)部署和调用直接复用同一套权限计算，调用对应 operation:包名:call。操作受工具总许可约束，拒绝优先。文档从来源到空间、目录、文件取最具体规则，动作支持 read、create、update、delete、share。网络模式支持 offline、allowlist（默认）、internet、intranet、open。目标按主机与端口允许或拒绝。网络执行端应提供解析后的 IP 和目标沙箱身份，其他沙箱恒拒绝。管理端策略验证不执行网络或文档请求。

## 模型与费用

管理进程和独立受信网关使用相同 PostgreSQL 和 ZAGENT_VAULT_KEY（32 随机字节的十六进制表示）。凭证仅放在受控宿主。key 在同一供应商账号内按编号新增或轮换，revoke 清除密文，下一次预留拒绝使用。models 只显示元数据。model 配置唯一模型，单价以微元/Token 计。可预设更低单价的模型，在当日累计费用达到 switchAt 后、无在途请求时于下一次获准预留切换，持续至管理员重新配置。

limits 完整替换范围配置，零表示不限。日月按上海时间和预留发起时间计算，费用按当时部门及单价归集。企业、部门、个人的费用、Token、请求数及并发上限须同时满足。warn 指定预警百分比，达到上限后暂停新增请求。usage 和 alerts 展示最近准入检查的告警，下次准入重新计算。

受信供应商适配器调用 `zagent-quota reserve`，从标准输入发送如 `{"agent":"alice","tokens":100}`，Token 数须覆盖最大用量。事务提交后标准输出返回预留编号及唯一模型等元数据，私有管道或套接字 FD 3 交付密钥。适配器须隔离密钥并限制真实用量。用 `zagent-quota settle` 输入 `{"id":"预留编号","tokens":80}` 结算，禁止重复或超额。中断保留最大预留，核实实际用量后再结算。管理端不转发推理。验收覆盖网关准入和结算，未接入真实付费供应商。

## #29 验收

按[管理验收](management.md#29-自动化验收)运行 tests/management/run.sh。实际工具撤权另按[工具验收](tools.md#29-自动化验收)运行 tests/tools/acceptance.py。管理脚本用真实 oit-go、隔离账套和合成身份验证目录及首次绑定，对照 Web、CLI、审计 API 和数据库，启动独立网关进程争用最后一个额度。2026-12-17 在 macOS arm64、Go 1.26.6、Node 26.5.0、PostgreSQL 17.12、Docker 29.5.2、oit-go fe74577b 实测。文档拒绝的 Web 与 CLI 操作编号前缀为 6ad279d6 和 b9cdf62f。四个并发请求仅一个获准，最终独立 SQL 回读 3 次、15 Token、55 微元。

## Freehand 管理配置（#40）

从仓库根目录运行管理服务，宿主需 python3 和同版本的 [Freehand 适配器](freehand.md)。部署方设置 ZAGENT_FREEHAND_GATEWAY 为受信 HTTPS 网关地址。先用 #41 为 Agent 指定模型。Web 从「平台治理」的「管理配置」保存，在「公共指令」「框架配置」查询。CLI 用 `zagentctl govern ACTION`，输入沿用上文约定。

| ACTION | 第二行 JSON 示例 | 行为 |
|---|---|---|
| instruction | `{"scope":"department:sales"}` | 查询单层指令，未设置时返回空串、版本 0 |
| instructions | `{"scope":"department:sales","content":"列明数量。","expectedVersion":0}` | 按范围版本完整替换，空串清除 |
| framework | `{"agent":"alice","framework":"freehand","native":{"max_output_tokens":256},"expectedVersion":0}` | 首次填 0，后续填当前 desiredVersion，完整替换该 Agent 的框架专属配置 |
| configuration | `{"agent":"alice"}` | 解析当前配置并回读三级指令、模型、专属配置、内容摘要及版本 |

公共指令复用 enterprise、department:编号、agent:编号。按上述顺序合成，无部门时部门层为空。专属配置按 Agent 和框架分别保存，支持 freehand、codex、pi。以该 Agent 最新版本为当前选择，切换框架即使摘要相同也递增版本。Codex 和 Pi 的 native 只能填空对象，需已启用且现行策略允许 shell 调用，部署设置见 [RPC 安装](rpc.md#受信宿主安装与唤醒)。版本冲突返回 409，重新查询后核对再提交。企业或部门指令、归属、网关、模型及自动切换的变化在下一次解析时由 #78 校验并计算摘要。合成内容改变时递增该 Agent 的 desiredVersion，排版或键序变化保留版本。合并后指令过长时解析失败，须修正相应范围。密钥撤销后停止解析与安装。

管理员必须确保指令、Hooks 和 MCP 参数中没有秘密。校验器限制结构，无法识别自由文本中的任意密钥。管理接口不接受网关覆盖，模型和供应商凭证沿用 #41。配置审计记录操作、结果、散列身份及成功时的目标摘要和版本，排除指令、专属参数和密钥。

### 受信安装与回读

保存只更新待发布配置。宿主必须先按 [A 安装顺序](freehand-install.md)唤醒、阻止该容器的新消息并排空在途轮次，再在同一事务内调用 [InstallPaused](../internal/governance/publication.go)。传受信安装器、目标 Agent、已核实的容器 ID 和预期版本。核对启用状态、用户本人绑定或独立 Agent 的负责人及适用的专属绑定，锁定配置与模型授权。仅当 A 安装结果和 C 原生加载回执与当前目标、镜像、框架、模型、版本及摘要一致时记录加载结果。成功提交后才能恢复消息，失败回滚并保持暂停，未知结果重新核实。

configuration 只在现属容器与当前版本、摘要匹配已确认记录时返回 appliedVersion。该记录证明一次原生加载，不保证旧会话已切换。当前缺少覆盖所有消息入口的暂停和排空凭据，未开放在线发布路由。不得用沙箱运行状态或一次空闲观察替代该前提。

### 隔离验收

[管理验收](management.md#29-自动化验收)覆盖 Web、CLI、权限、冲突、版本及脱敏。另测真实加载时，按 [A 的定向验收](freehand-install.md#定向验收)准备独占空白引擎、派生镜像和两个新的 256 MiB 配额卷，目标分别为 alice、bot，卷根属主均为 10001:10001。验收端独占容器的整个生命周期，不启动渠道、消息进程或推理。使用独立 PostgreSQL 和已构建 Web，在仓库根目录执行。

```sh
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
export ZAGENT_IMAGE="$(docker image inspect -f '{{.Id}}' za40:install)"
ZA40_LOAD=1 ZAGENT_FREEHAND_GATEWAY=https://gateway.test/v1 tests/management/run.sh
```

2026-12-17 在 macOS arm64、Docker 29.5.2、PostgreSQL 18.4、Go 1.26.6、Node 26.5.0、oit-go d323679、Freehand 0.1.5 实测。Web 与 CLI 查询操作前缀 9e90b152 和 252400c1。用户 Agent 版本 4、独立 Agent 版本 2 分别加载，独立 SQL 和容器文件核对一致。未发起模型请求，未验证在线排空或自动恢复。

### #82 发布故障对照

[定向测试](../tests/management/publication_faults_test.go)只调用受信宿主入口。按[安装验收](freehand-install.md#定向验收)准备独占引擎、镜像、专用 PostgreSQL 端口和预建空数据库 `za40fault`，配额卷换为 `d40fault`，256 MiB，属主 10001:10001。使用无账套的合成独立 Agent，不启动渠道、任务客户端或模型推理。在仓库根目录运行，完成后销毁专用数据库和测试卷。

```sh
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
export ZAGENT_IMAGE="$(docker image inspect -f '{{.Id}}' za40:install)"
export PGDATABASE=za40fault
bin="$(mktemp -d)"
go test -race -c -o "$bin/fault" ./tests/management
ZA40_FAULTS=1 "$bin/fault" -test.run '^TestPublicationFaults$' -test.v -test.timeout=90s
rm "$bin/fault" && rmdir "$bin"
```

2026-12-17，Go 1.26.6、PostgreSQL 18.4、Docker 29.5.2、Linux arm64、Freehand 0.1.5。目标版本 1，容器前缀 `d03aea9fcea4`。另一数据库连接核对治理查询与两张表。每次先读容器内已有原生配置，再执行会重写配置的 `--load`。三次模型和输出上限均符合预期，实际加载摘要前缀均为 `b16ed117e45a`。

| 故障窗口 | sandbox_installations 与 gov_loads | 治理查询 | 证据边界 |
|---|---|---|---|
| InstallPaused 返回后回滚外层事务 | 均无记录 | 无 appliedVersion | 数据库回滚未撤销已经完成的卷替换。加载成功无法证明提交 |
| 同版本再次安装，发送 COMMIT 后不读取响应 | 均匹配目标、版本和摘要 | appliedVersion 为 1 | 独立回读确认本次已提交。发布方缺少回执时不能推定回滚 |
| 同一容器重启，StartedAt 从 07:50:29.965 UTC 变为 07:50:30.825 UTC | 仍匹配 | 重新加载前仍为 1 | 旧记录未区分启动代次，随后探测成功只证明当次可加载 |

以上证据均不能单独授权恢复。未验证在线暂停、在途排空、消息接收或业务副作用，不据此重投消息或开放发布。
