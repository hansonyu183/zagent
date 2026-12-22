# Nextcloud 0.2.0

适配 hansonyu183/QwenPaw 2.3.2b1（500726a15），macOS Local 隔离，Python 3.12，SDK 1.0 tools。使用宿主环境的 httpx、FastAPI、uvicorn 和 defusedxml。组合 Hub 依赖此版本的 Python 接口，升级前重新联验。个人插件只处理工具和本人工作区文件。Hub 按每次调用核验运行时、个人租户、启用状态和绑定，以本人应用密码请求 HTTPS WebDAV。

## 安装

1. 在本目录执行 `sh build.sh`（zip、Python 3），将 dist/nextcloud.zip 解压到管理员专属目录。停 Hub 并备份 Hub 数据库及加密密钥。使用仅宿主可写的短套接字路径，在解压目录以单进程启动。配置受信服务根地址，不含 remote.php。由现有 HTTPS 反向代理保留 Hub 身份认证，放行 /nextcloud/manage，禁止外部访问 /nextcloud/tool。禁用代理和调试日志中的认证头、正文及敏感链接采集。
2. 写能力默认关闭。管理员仅在目标部署确认支持相应服务端原子条件后，在启动前设置空格分隔的 NC_CONDITIONS，逐项选择 `MKCOL_create`、`PUT_create`（If-None-Match: *）、`PUT_replace`（If-Match）、`MOVE_create`（Overwrite: F）、`MOVE_replace`（Overwrite: T 和带目标 URL 的 If ETag）。文件移动使用源 If-Match。目录仅无覆盖移动使用 Overwrite: F。涉及目录的覆盖还要求确认源与目标的目录版本条件并显式启用 `MOVE_collection_replace`。Nextcloud 33.0.8 的 SabreDAV 仅对文件校验 ETag，针对目录的两种条件均实测返回 412，因此该版本请保持此项关闭，目录同名时经审批仍会安全停止。代理或存储无法保证条件时不启用该项。不要以普通成功请求作为支持条件的依据。
3. 多用户 Hub 用只含 nextcloud/ 的个人包在平台插件管理导入 Tool 插件，再为执行模板勾选需要的工具。旧 General 包须先核对引用并卸载。单机部署将解压出的 nextcloud 目录安装到每位用户个人工作目录 plugins/ 下，在插件管理页启用并重启个人运行时。Hub 依赖的 packages/personal_bridge 已随包提供。不要将 personal_bridge、nextcloud_hub 或中心凭证复制到个人目录。管理页停用即卸载六个工具。全局停用时先解绑，停止实例与组合 Hub，恢复原 Hub 启动方式。重启 Hub 后要重启个人运行时以刷新桥接令牌。

```sh
umask 077
export QWENPAW_HUB_DIR=/private/var/nc-lab/hub
export NC_SOCKET=/private/var/nc-lab/hub.sock
export NC_URL=https://cloud.example.org
python -m qwenpaw.plugins.check ./nextcloud --runtime
python -m uvicorn nextcloud_hub:create_app --factory --uds "$NC_SOCKET" --workers 1
```

与 OIT 共存时在同一工厂中创建一次原生 hub，先按 OIT 说明调用 `outer = oit_hub.install(hub, socket, contracts)`，再返回 `nextcloud_hub.install(hub, socket, url, outer=outer, capabilities=conditions)`。socket 为同一 Path，conditions 为上文已验证的能力名集合。保留两套管理和内部路由的访问限制。

## 个人管理与最小验证

管理员在「用户管理 → 选择用户 → 个人凭证 → plugin/nextcloud」选择 Nextcloud 账号并核对服务，允许与 Hub 用户异名，输入应用密码完成首次配对。此入口要求平台已启用插件并加载新版中心组件。绑定历史阻止再次配对，换绑、解绑和审批由本人处理。

组合部署向 install 传入 accounts 回调，返回启用账号 ID 到显示名的字典。个人凭证页列出可选账号，代配提交时重新核对目录并验证应用密码。独立部署未提供目录时手工输入账号。

本人在受信客户端以 Hub 登录 Bearer 调用同源 POST /nextcloud/manage，JSON 的 action 取以下值。凭证只在此加密连接上提交，不发给 Agent，不写入工作区。Hub 使用加密凭证库的独立 nextcloud 作用域，个人环境不注入应用密码。

- 管理员首次配对用 `enroll`，传 user（目标 Hub 用户 ID）、account（选中的 Nextcloud 用户 ID，目标 Hub 用户可为启用的管理员或普通用户）及 password（应用密码）。已有绑定或解绑记录均拒绝。解绑后仅保留空对象标记，凭证移除；本人仍可自行绑定。
- `bind` 传 account（Nextcloud 用户 ID）和 password（本人应用密码），验证根目录后绑定或换绑。用 `show` 核对 service、account 和 pending。用 `unbind` 解除绑定。换绑和解绑清除待办，在已经执行的操作结束后生效。
- `approve` 或 `reject` 传 approval。请先在 show 核对操作、源路径或文本摘要（字节数和 SHA-256）、目标、版本及覆盖影响。批准后让 Agent 使用相同参数附加 approval 再调用一次。待办只驻留本次 Hub 进程，拒绝、消费或重启后失效。版本冲突返回最新待办时须重新确认。

远程 path 和 target 从本人根目录 / 开始，除根目录外不带末尾斜杠。local 是当前工作区相对路径，父目录须已存在。使用合成文件验证以下调用。

- `nextcloud_list(path="/")` 应返回 item 与 entries。空目录的 entries 为空。文件属性含路径、大小、修改时间和 ETag。
- `nextcloud_mkdir(path="/验证")` 后用 `nextcloud_write(path="/验证/a.txt", mode="create", text="样本")` 新建。重试同名新建或 mode 设为 update 应收到 pending。核对批准后回读的 verified。上传工作区文件用 local 代替 text。
- `nextcloud_search(path="/验证", query="a")` 按文件名忽略大小写包含匹配，逐目录查询，最多返回 50 个文件。用返回的 offset 续查，目录变化后建议从头查。无匹配返回成功空数组。
- `nextcloud_read(path="/验证/a.txt")` 返回 UTF-8 文本和版本。指定 local 则下载原始字节，仅新建。文件在内存中传输，适合小文件。
- `nextcloud_move(path="/验证/a.txt", target="/验证/b.txt")` 后核对源消失和目标内容。遇到同名目标也要本人批准。无权限、缺版本或服务不支持条件时停止。结果 unknown 时先由独立客户端核实，禁止盲目重放。保留 Hub 的 nextcloud.audit 和个人运行时 nextcloud.workspace 的 INFO 日志以核对用户、动作、时间、目标摘要和结果。

## 隔离联验

在本目录使用上述宿主 Python 环境，设置 QWENPAW_SOURCE 为含指定提交的本地宿主仓库绝对路径，CONTRACTS 为 OIT 测试用 oit-go contracts 目录绝对路径。选择已备好 ghcr.io/nextcloud-releases/aio-nextcloud:latest（联验版本 33.0.8）及 caddy:2.11.4-alpine 的 Docker 上下文，执行 `sh tests/lab.sh sh tests/run.sh`。脚本从 Git 导出宿主源码，创建临时 HOME、两个隔离运行时、SQLite Nextcloud 及本机 TLS 代理，退出时销毁容器和测试目录。模型使用合成流，真实 Hub 调用两个已安装的插件。A、B 有各自私有目录，A 分享目录给 B，依次只读、可写、撤回。独立 HTTPS 客户端核对实际权限和字节。响应丢失、回读被拒、缺失 ETag 用传输层注入，竞态通过独立客户端实际写入。

构建和联调使用[插件临时目录规则](../README.md#临时目录)。
