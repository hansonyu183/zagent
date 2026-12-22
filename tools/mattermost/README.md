# Mattermost 0.2.0

供受信 Python 进程组合的扩展，默认不启动。适配 QwenPaw 2.3.2b1（500726a15）、官方 Mattermost 渠道 0.1.2、Team Edition 11.6.0 和 [OIT 0.4.0](../../plugins/oit/README.md) 组合部署。启用聊天的 oit-go 需要包含 04c4826 的授权修复。使用宿主 Python 环境，解包官方渠道 ZIP，把含 qwenpaw_channel_mattermost 的目录和本工具 src 加到 PYTHONPATH。个人进程另加本次 OIT 安装包的解包根目录。

## 接入

为每个机器人新建独占账号、凭据和持久目录，限制目录权限为 0700。只用受信 HTTPS 站点。仅回环合成测试用 HTTP。启动前核对账号 ID、凭据归属和其他机器上的连接，禁止复用归属未核实的机器人或并行运行另一份连接。同目录按机器人 ID 互斥。官方渠道可能下载附件和读取历史，限制媒体目录访问并按站点规则清理。扩展只把重新从 REST 取出的当前未编辑普通帖文字送入模型。

### 员工交流入口

每位员工在 Hub 创建一个无业务工具的交流 Agent，以及按职责授权的执行 Agent。只有交流 Agent 连接专用 Mattermost 机器人。独立 Agent 按独立 Hub 用户管理，不自动纳入员工配置。不得给员工执行 Agent 配置原生 Mattermost 频道。

单 worker Hub 先安装 OIT 和 Nextcloud 两个个人桥，再调用 `employee.attach(hub, outer.state.oit_control, site, directory_session, private)`。private 是只监听受限 Unix 套接字的 FastAPI 应用，禁止向外暴露 /mattermost/connect。以原生 hub 作为 Uvicorn 入口，将 Nextcloud 的 manage 路由插在 hub 的兜底路由前。site 为 Mattermost HTTPS 根地址，directory_session 返回主账套 ID 和仅用于读取聊天映射的管理员短期会话。将 Nextcloud 和 OIT 个人包加入受信进程的导入路径。管理路由仅向已认证账户开放，两个 tool 路由只监听私有 Unix 套接字。

管理员在 Hub 数据目录 oit-chat/employees 下逐员工原子发布权限 0600 的 JSON，重启 Hub 和运行时。保留原机器人状态目录和投递记录。示意配置如下。

```json
{"user":"Hub用户ID","agent":"交流AgentID","owner":"员工聊天ID","bot":"机器人ID","model":"授权模型ID","workers":{"通用":"通用AgentID","oit":"业务AgentID","nextcloud":"文档AgentID"},"selections":[]}
```

在本目录运行 `python3 build.py 原版频道.zip mattermost.zip 私有套接字绝对路径`。平台插件管理上传并启用生成的员工频道包，保持全局授权关闭。只在交流 Agent 模板启用 Mattermost。在「用户管理 → 选择用户 → 个人凭证」打开对应交流 Agent 的 mattermost 频道，填写与 site 完全相同的 HTTPS 地址和专属机器人令牌，启用频道。本人私聊限制和群聊禁用由受信绑定强制执行。工具不处理通用私聊审批队列，额外开启 access_control_dm 会拒绝连接。私聊设置保持默认值，勿配置宿主已废弃的白名单字段。账号按 Agent 保存，模板不保存令牌。

原生频道进程通过私有套接字订阅连接状态，通道关闭即释放连接。Hub 用官方通信组件维护唯一 WebSocket，连接时核对机器人 ID，执行时复核当前账号和频道授权。只接收本人私聊文字，不启用原生群聊、主动推送或通用消息展示选项。轮换同一机器人令牌可直接保存。更换机器人还需同步受信绑定。迁移前停旧服务、备份数据及密钥，通过账号管理接口保存并验证脱敏回读，移除旧 JSON 的 token 后启动。不可同时启用官方独立驱动。

### 账号目录和员工映射

组合部署在受信宿主使用 `UnixStreamServer` 和 `export_accounts.Directory`，为 server.nextcloud、server.mattermost 分别指定固定的 (Docker 上下文, 容器名称)。通过仅 Hub 可访问的 Unix 套接字提供服务。打开管理页和保存时仅查询对应服务，不定时同步或落盘。仅列启用的 Nextcloud 用户和活跃非机器人聊天账号。在 Hub 端通过 `account_directory.accounts(path, system)` 读取，分别给 nextcloud_hub.install 和 employee.attach 传入无参 accounts 回调，system 对应 nextcloud 和 mattermost。随 employee.py 部署同目录的 admin.html。

「用户管理 → 个人凭证」搜索 Hub 用户，打开 plugin/mattermost，核对原账号并选择新员工。仅能更新已配置专属机器人和交流 Agent 的员工。保存前确认私聊权限转移，原子更新员工文件并重连。保留机器人、执行者和工具授权。OIT 服务端聊天映射独立校验，变更后须确保其与所选账号一致。手工编辑文件时先停止 Hub。

每个用户、员工聊天 ID 和机器人只能出现一次。workers 按授权选配。所有执行者、交流 Agent 都须属于该用户并可使用指定模型。交流模板要求核对 JSON 中的 request 和 result，仅验收通过时回复 PASS。未通过时提示核实，不自动重做。手工修改受信 JSON 后需重启，个人凭证页保存的员工映射自动重连。

- 本人 DM 以 `oit east worker 查 AB-1` 指定账套和操作员。selections 逐端列出 [账套,操作员]，仅在 DM 是唯一选择入口时用空列表。仍须逐账套签发、核验聊天映射和工具授权。
- `nextcloud 列出根目录` 转交文档 Agent，按模板授予文件工具。工作区上传下载在个人工作区操作，覆盖须本人另行批准。
- 其他消息默认交给通用执行者。每轮只传本次请求，验收者无工具。模型验收不能代替业务审批。未配置 OIT 时不转发 OIT 请求。

公共机器人在独立进程只安装渠道和本工具，不提供 OIT、个人目录或个人凭据。用独立受限账号的 Hub 模型服务 httpx.AsyncClient（base_url 为 Hub 模型源，服务端设置运行时 Bearer，trust_env=False）创建 assistant_model.PublicModel(client, model_id)。在 Channel 构造时将其作为 model，省略 personal 参数。只在加入的公开和私有频道响应独立的 @用户名，回复对应线程。每次模型请求仅含当前文字，不传工具或会话。退出上下文后关闭 client。

## 查证和停用

停止接收并退出 async with。保留专用状态目录。SQLite delivery 表按源帖 ID 先占位再执行，reply 为成功发送的帖子 ID 列表。NULL 包括拒绝、执行中断及投递结果未知。用源帖 ID 在原 DM 或线程核对机器人回帖和 OIT 操作记录。未知时不自动重跑或补发。断线重连不补扫离线历史。回退时先停扩展、核实在途操作、撤销专用凭据，再恢复原 Hub 包和启动配置。

## 隔离验证

在仓库根目录另把 plugins/oit/tests 加入 PYTHONPATH，OIT_SOURCE 指向匹配的 oit-go。执行 `python -m pytest tools/mattermost/tests` 核对双账套授权、续签和单边撤权。仅在独占空库运行 `python tools/mattermost/tests/smoke.py`。该脚本在 127.0.0.1:18065 注册测试管理员、用户和机器人，需允许创建机器人和访问令牌。检查 WS 重连、模拟模型请求、线程、丢回执、重启重放及本人 DM。预期两次 TimeoutError 警告，退出码 0。测试后回收该空库。
