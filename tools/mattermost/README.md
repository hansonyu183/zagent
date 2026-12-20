# Mattermost 0.1.0

供受信 Python 进程组合的扩展，默认不启动。适配 QwenPaw 2.3.2b1（1911458dd）、官方 Mattermost 渠道 0.1.2、Team Edition 11.6.0 和 [OIT 0.4.0](../../plugins/oit/README.md) 组合部署。启用聊天的 oit-go 需要包含 04c4826 的授权修复。使用宿主 Python 环境，解包官方渠道 ZIP，把含 qwenpaw_channel_mattermost 的目录和本工具 src 加到 PYTHONPATH。个人进程另加本次 OIT 安装包的解包根目录。

## 接入

为每个机器人新建独占账号、凭据和持久目录，限制目录权限为 0700。只用受信 HTTPS 站点。仅回环合成测试用 HTTP。启动前核对账号 ID、凭据归属和其他机器上的连接，禁止复用旧机器人或并行启动原生渠道实例。同目录按机器人 ID 互斥。官方渠道可能下载附件和读取历史，限制媒体目录访问并按站点规则清理。扩展只把重新从 REST 取出的当前未编辑普通帖文字送入模型。

个人进程在单 worker Hub 的 lifespan 内使用下列入口。沿用 oit_hub.install 返回的 app 和传入的 hub。依赖由受信服务端注入，不能来自聊天正文、模型或浏览器参数。

```python
from assistant_model import HubModel
from chat_channel import Channel
from personal import Personal

policy = Personal(
    mm_user_id, uid, agent_id, app.state.oit_control, directory_session, binding_path
)
model = HubModel(hub.state.model_gateway, capability, model_id)
async with Channel(site, token, bot_id, state_path, model, personal=policy):
    await shutdown.wait()
```

- binding_path 为受信管理员维护的专用 JSON 文件路径（Path），示例为 `{"owners":[["uid","agent","mm"]],"selections":[["east","worker"]]}`。owners 只允许唯一匹配的 Hub 用户、Agent、聊天用户。selections 逐端列出当前账套与操作员，必须全部与消息一致。仅在 DM 是唯一选择入口时使用空列表。由受信入口原子更新文件，状态不明时移走文件以暂停调用。Mattermost 帖子无法识别发送设备。directory_session() 返回主账套 ID 和该账套聊天管理员的短期直接登录会话字典，含 token 和 csrfToken，仅用于 GET 聊天映射。无有效来源或会话失效时停止使用。
- capability() 返回该个人运行时的当前 Hub 模型凭据，附冒号和原生 Agent ID。使用宿主签发时提供的值，随运行时更新。模板需授予模型、oit_apis 和 oit_call，用户须已逐账套签发。每条本人 DM 以 `oit east worker 查 AB-1` 形式独立指定账套、操作员和请求。无默认账套。拒绝、异常和无效格式不回复。单轮最多六次模型请求，工具按授权执行，可能修改数据。

公共机器人在独立进程只安装渠道和本工具，不提供 OIT、个人目录或个人凭据。用独立受限账号的 Hub 模型服务 httpx.AsyncClient（base_url 为 Hub 模型源，服务端设置运行时 Bearer，trust_env=False）创建 assistant_model.PublicModel(client, model_id)。以此替换上例 model，省略 personal 参数。只在加入的公开和私有频道响应独立的 @用户名，回复对应线程。每次模型请求仅含当前文字，不传工具或会话。退出上下文后关闭 client。

## 查证和停用

停止接收并退出 async with。保留专用状态目录。SQLite delivery 表按源帖 ID 先占位再执行，reply 为成功发送的帖子 ID 列表。NULL 包括拒绝、执行中断及投递结果未知。用源帖 ID 在原 DM 或线程核对机器人回帖和 OIT 操作记录。未知时不自动重跑或补发。断线重连不补扫离线历史。回退时先停扩展、核实在途操作、撤销专用凭据，再恢复原 Hub 包和启动配置。

## 隔离验证

在仓库根目录另把 plugins/oit/tests 加入 PYTHONPATH，OIT_SOURCE 指向匹配的 oit-go。执行 `python -m pytest tools/mattermost/tests` 核对双账套授权、续签和单边撤权。仅在独占空库运行 `python tools/mattermost/tests/smoke.py`。该脚本在 127.0.0.1:18065 注册测试管理员、用户和机器人，需允许创建机器人和访问令牌。检查 WS 重连、模拟模型请求、线程、丢回执、重启重放及本人 DM。预期两次 TimeoutError 警告，退出码 0。测试后回收该空库。
