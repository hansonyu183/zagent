# A2 工具库与部署

[#38](https://github.com/hansonyu183/zagent/issues/38) 的 [OpenAPI](../contracts/tools.yaml) 分为两个入口。
[管理服务](management.md) 负责版本和部署，独立进程 toolhost 接受 Agent 的目录、申请与调用请求。调用正文不经过管理服务。
签名摘要包 [receipt](../internal/toolkit/packages/receipt) 用两个版本验证完整路径。

## 运行

在管理服务的 PostgreSQL 和专用 Docker 引擎上，准备支持 Docker CLI 的宿主机及预装的 Linux Alpine 3.22 镜像。
启动管理服务前，设置 ZAGENT_SOCKET、ZAGENT_IMAGE 和 ZAGENT_TOOL_DIRECTORY。后者是受控主机上的 JSON 文件路径，
只允许服务账号读取，勿提交。以下为结构示意，须替换占位值。

```json
{
  "agent-a": {
    "TokenSHA256": "<Agent 独占随机令牌的 SHA-256 十六进制>",
    "Keys": {"receipt": "<该 Agent 独占的随机签名密钥，至少 32 字节>"}
  }
}
```

文件提供身份令牌摘要、签名密钥和可选的 Nextcloud 专用写入配置，原子替换后两进程按请求读取。旧文件中的 Department、Templates、Allowed 不参与决策。
先在[平台治理](governance.md)创建并启用 Agent，分配含 `tool:receipt=allow` 的模板。部门、模板成员及许可从治理库实时读取。
部署和授权仍由管理员操作。每次工具执行在取得部署锁后校验当前策略，`operation:receipt:call` 或工具许可要求确认时拒绝直接调用。
移除身份前先撤权并卸载。令牌和密钥分别独立随机生成，例如各用一次 `openssl rand -hex 32`。
只把令牌交给对应客户端。签名密钥留在受控主机。缺少工具许可或密钥时拒绝部署、授权及调用。

先启动管理服务建表，再带相同 PostgreSQL 配置、ZAGENT_SOCKET 和目录路径运行 `go run ./cmd/toolhost`。
默认仅监听 127.0.0.1:8738，可通过 ZAGENT_TOOL_PORT 调整。HTTP 调用端为宿主机本地的 Agent 客户端。
沙箱维持断网，部署与执行通过宿主 Docker CLI 进入目标容器。不要向沙箱挂载 Docker socket 或凭证文件。

断网沙箱内的客户端支持标准输入输出交互。受信宿主运行
`go run ./cmd/toolhost -sandbox agent-a /workspace/client`，指定沙箱内已安装的客户端命令。
toolhost 校验容器的归属标签，绑定容器 ID 后启动该命令。每行发送一个 JSON 请求并从标准输入读取一行
`{"code":200,"data":...}` 结果，身份取自已核验的沙箱。客户端不能指定其他 Agent 或宿主命令。

```json
{"Action":"catalog"}
{"Action":"request","Tool":"receipt"}
{"Action":"call","Tool":"receipt","Input":"sample"}
```

## 管理操作

用管理会话向 `POST /tools` 发送 JSON，每次一个动作。管理员按以下顺序演练。

```json
{"action":"register","tool":"receipt","version":"1"}
{"action":"register","tool":"receipt","version":"2"}
{"action":"deploy","tool":"receipt","version":"1","mode":"shared","targets":["department:sales","template:reader"]}
{"action":"grant","tool":"receipt","targets":["agent:agent-a"]}
{"action":"upgrade","tool":"receipt","version":"2","targets":["department:sales"]}
{"action":"rollback","tool":"receipt","targets":["department:sales"]}
```

- 工具程序随仓库构建。注册固定 SHA-256，已注册版本不可覆盖。每次按选择器并集去重，任一选择器未命中则整批拒绝。
- sandbox 在指定运行中沙箱的 /opt/zagent 下安装。private 为每个 Agent 分配独立服务容器，shared 让同包同版本复用一个服务容器。后两种模式使用隔离网络内的 BusyBox nc 监听，每次连接启动独立进程。签名由 toolhost 完成，容器只收到本次编码后的数据。
- 新部署默认启用且未授权。grant / revoke 调整授权，enable / disable 控制可用性。lock / unlock 控制版本变更。锁定对象会阻止整批升级或回退。管理员显式选择版本，rollback 切回上次版本。uninstall 取消部署，最后一个引用释放时才删除服务容器。
- 同包变更串行。先安装并运行健康检查，通过后一次提交新版本映射。失败保留原映射，清理前重查引用。遇到 503 先查状态、事件和实际容器，尤其是数据库中断或进程强停后，未确认的残留资源需要管理员核对。沙箱内的普通摘要程序可由其用户自行运行，只有独立服务能签发有效回执。
- `GET /tools/status/receipt` 返回登记摘要、部署版本、容器 ID 和授权状态。`GET /tools/history` 返回最近 200 条申请、操作、调用及异常。通过管理操作编号回读管理审计。

## Agent 使用和包契约

向 toolhost 发送 Agent Bearer 令牌。GET /catalog 浏览，POST /request/receipt 提交申请。管理员从历史记录查看申请并决定部署和授权。
POST /call/receipt 输入最多 8192 字节。工具程序从标准输入读取一行十六进制数据，输出版本和摘要，空格分隔。
版本 1 依赖 sha256sum，版本 2 依赖 sha512sum，均需要 /bin/sh。安装时用 health 探针检查依赖和版本。沙箱程序每次调用先按登记摘要核验，再执行已经核验的字节。
回执签名是 HMAC-SHA256，内容依次为 Agent、包名、版本、摘要，字段间用 NUL 分隔。密钥按 UTF-8 字节使用。
新包需随仓库加入对应目录的版本程序和验收样本，遵守该输入输出约定。沙箱包源码须小于 8192 字节。

## #29 自动化验收

使用一次性 PostgreSQL 集群和空闲 Docker 测试引擎，准备 psql、createdb、dropdb、Go、Python 3、Docker CLI。
设置 PGHOST、PGPORT、PGUSER、PGDATABASE 及 ZAGENT_SOCKET，确保本机 18838 和 18839 空闲。
镜像需有持续运行的默认命令，例如将校验后的 Alpine 官方 minirootfs 导入专用引擎。

```sh
docker -H "unix://$ZAGENT_SOCKET" import --change 'CMD ["sleep","infinity"]' "$ROOTFS" za38:local
ZAGENT_IMAGE=za38:local python3 tests/tools/acceptance.py
```

2026-12-17 在 macOS arm64、Go 1.26.6、PostgreSQL 18.4、Colima Docker Engine 29.5.2、
Alpine 3.22.2 aarch64 上实测。脚本建临时库并启动两个真实进程，使用合成身份，逐项独立回读。

| 场景 | 结果 |
|---|---|
| 5 个身份，4 个部署目标，两个断网沙箱客户端 | 按 Agent、部门、模板选中，未选者可申请，调用被拒。缺少密钥、撤销许可、禁用或撤权均拒绝 |
| 两个身份共用服务 | 相同容器 ID，18 次并发请求逐条独立计算摘要和签名，身份、数据和凭证匹配 |
| 锁版和失败 | 锁版升级返回 409，篡改沙箱程序调用返回 422。移除沙箱 sha512sum 后升级返回 422，容器清单不变，四个对象仍执行版本 1 |
| 升级和回退 | 恢复依赖后整批执行版本 2，容器内直接执行也返回 2，回退后四个对象均返回 1 |
| 卸载与审计 | 释放单个共享引用后另一方仍可调用。最终无服务容器和沙箱程序残留。管理 API 与 SQL 逐条对照 89 条事件，未发现测试正文、令牌及密钥 |


#41 在 PostgreSQL 17.12 和独立 Docker 29.5.2 上复验。凭证文件和部署状态保持不变，真实共享工具签名通过后保存模板拒绝，下一次调用返回 403。确认要求及暂停 Agent 同样拒绝。工具历史与独立 SQL 逐条匹配 92 条事件。

## Nextcloud 通用文档工具

按上面的 register、deploy、grant 流程为 nextcloud 版本 1 部署 private 实例。断网包需要 xxd、sha256sum，对待写字节计算摘要。工具宿主封装 [Nextcloud WebDAV](https://docs.nextcloud.com/server/latest/developer_manual/client_apis/WebDAV/basic.html)，通过现有出站策略逐次核准固定地址。凭证不进入容器、工具消息或审计。

在指定 Agent 的受信目录项配置独立 Keys.nextcloud 与 NextcloudWriter。Agent 必须与该目录项的 Agent ID 相同，Purpose 必须为 personal-write。Host 是受信 HTTPS 主机及端口，Account 是获准写入的非管理员本人账号，AppPassword 只用该账号专用应用密码。禁止配置管理员、资料只读账号或其他人的凭证。账户用途和归属须由部署者核实。每次上传前用 [OCS 当前账号](https://github.com/nextcloud/server/blob/master/apps/provisioning_api/appinfo/routes.php) 复核本人 ID 和组列表，admin 账号、admin 组、身份不符或无法核实时均拒绝。Targets 是允许创建的完整目标列表，例如 ["writer:team:finance:balance.csv"]。四段依次为账号、空间、目录、文件。空间和目录是该用户文件根下已存在的两级目录。每段拒绝斜杠、反斜杠、编码路径及点路径。

要求 tool:nextcloud、操作调用、网络目标和目标的 document 读、建策略均允许。例如 document:writer:team:finance:balance.csv:create 与同范围 read。服务端仍须授予实际访问权。现有 GET /catalog 提供注册版本，POST /call/nextcloud 传入 JSON 字节，字段 target 为完整目标，content 为标准 Base64。通用请求沿用 8192 字节限制。只支持条件新建和立即原址回读核对摘要，不覆盖、建目录、跟随重定向、改投或自动重试。回读失败时可能已创建，须先核实。

仅开发接入。使用 go test ./internal/toolkit -run TestNextcloud 验证版本包及本地 TLS 回环 WebDAV 回执，未连线上 Nextcloud。

## 通用 OpenAPI 查询

通过普通注册、部署和授权流程安装 openapi 版本 1，模式为 private。需要 tool:openapi、operation:openapi:call、对应操作与目标网络均允许。操作策略名为 operation:openapi:连接名.操作标识。受信目录内每个 Agent 单独设置 Keys.openapi 和 Connections，不与模型共享凭证。以下为配置结构示例，凭证及摘要需由部署者在仓库外设置。

```json
{"Connections":{"orders":{"Agent":"alice","Host":"service.example:443","Token":"<personal bearer>","Spec":"/private/service.json","SHA256":"<sha256>","Operations":{"lookup":"/v1/orders/{id}"}}}}
```

请求通过 POST /call/openapi 提交。宿主用固定地址、凭证、可选 X- 请求头和摘要固定的 OpenAPI 3 JSON，按 operationId 与路径双重匹配。仅接受已获准的只读 GET、直接定义在操作上的简单路径和查询参数。远端继续核验权限和参数。拒绝重定向、任意路径、未知参数、未授权操作及大于 1 MiB 的响应。需确认的动作不自动执行。当前不提供通用写入或自动续签。

```json
{"Connection":"orders","Operation":"lookup","Params":{"id":"A1"}}
```

同一配置方式适用于其他 ERP。删除连接后该连接不可调用，其他工具不依赖它。
