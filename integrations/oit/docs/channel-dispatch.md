# 双入口交付与受信渠道宿主

依据 [#16](https://github.com/hansonyu183/zagent/issues/16) 和 [#67 建议一至五](https://github.com/hansonyu183/zagent/blob/42ecdd1/docs/oit-entry.md)。[Channel.Dispatch](../dispatch.go) 是受信宿主可调用的 Go 方法，未注册路由、配置服务地址或连接平台。传输协议和正式存储未冻结。

## 宿主装配

按[构建说明](../README.md)装配独立宿主。普通 cmd/oit 不依赖 ZAgent，不给业务服务或沙箱配置平台套接字。

```go
dispatch, err := employeehost.Bind(deps, employee.Channel{
    DB: mappingDB, MessageKey: messageKey, PresenceKey: presenceKey, Probe: probe,
}, presenceBinary, presenceSocket)
if err != nil {
    return employee.ChannelReceipt{}, err
}
return dispatch(authority.WithSession(r), input)
```

启动时装配一次，两个员工入口共享返回的 dispatch。deps 通过 authority.New 指向原登录使用的回环 OIT 实例。消息和状态密钥相互独立，OIT 会话密钥只归服务端。binary 和 socket 必须是受信配置的绝对路径。按[管理命令契约](https://github.com/hansonyu183/zagent/blob/1e4f009/docs/management.md)在独占目录部署，使用同版本 zagent-presence。仅 [channel.Manage](https://github.com/hansonyu183/zagent/blob/1e4f009/adapters/channel/manage.go) 处理私有管道和命令结果。不得从请求填充路径或目标。

probe 由 C 提供，类型为 `func(context.Context, authority.Actor) (employee.AgentEntry, error)`。每次按当前本人绑定探测，不得缓存上次入口。[Freehand 接收端](../employeehost/freehand.go)复核原消息和来源权限。status 或 wake 返回 probe 仅允许在线复核后再次探测。channel.ErrDenied 立即停止，channel.ErrUnconfirmed 表示未确认，保留原键等待核验。管理中断时已就绪的入口仍可直达。

## 调用约定

宿主用在线员工请求、authority.Client 及 [firstsend.Request](first-send.md) 调用 `channel.Dispatch(authority.WithSession(r), deps, input)`。聊天和业务页共用同一渠道库，重试须保留原 clientRequestId、正文及引用。会话失效后由本人重新登录。只把结果返回当前获权调用方。

| 注入项 | 约束 |
| --- | --- |
| DB、MessageKey | OIT 专用渠道映射库及 [C 消息签名](message-proof.md) 私钥。不得交给接收端 |
| Probe | 本地按已认证身份解析并探测当前本人 Agent 入口。仅实际可达且绑定可信才返回 AgentEntry。明确冷态返回 nil、nil。身份、绑定或策略核验失败返回错误，禁止默认目标 |
| Manage、PresenceKey | 冷启动时使用独立渠道管理适配器和[本人证明](presence-proof.md)私钥。只传 status 或 wake 及对应证明。上下文仅用于取消和截止时间，不序列化。管理侧无权接收消息、指纹、原令牌或回执 |
| AgentEntry | 本人就绪入口。Deliver 接收消息和证明。Read 只接收原 messageId、conversationId 和回读证明。每次验签、重核绑定、平台策略及来源权限。C 在执行前仍须持久去重 |

1. 在线认证并准备首发记录。热入口直接使用，不依赖管理服务。冷态先查 status，仅在 EntrySleeping 时请求 wake。收到 EntryReady 后再次实际探测。未就绪返回 ErrEntryPending，调用方按原键稍后重试。禁止将 204 或 running 当作入口就绪。
2. 重新核权签发 deliver，原子地将对应首发记录的 attempted 从 false 改为 true 并提交。只有胜出者调用一次 Deliver。标记仅说明已占用交付机会。它不代表 C 已登记。若提交后发出前崩溃，原请求可能始终未到达，需保留原 ID 对账。
3. 传输层必须把丢回执、断线等不确定结果归为 ErrDeliveryUnknown。该错误、超时、空状态或 unknown 触发一次重新核权签名的 Read。明确错误原样返回。请求上下文已取消时由后续在线请求续查。并发未胜出或已尝试的重试只回读，不唤醒、不补投。入口不可达则等待。禁止换号重投。
4. 同时核对两个原 ID 后才返回状态及回复。accepted 只证明登记，running、waiting_confirmation、completed、failed 表示执行状态。结果未明不披露回复，不推断业务提交。不得依赖旧缓存绕过现权。

## 隔离验证

见[隔离验证](../README.md)。首发测试使用合成账套和进程内接收端。宿主测试使用真实管理命令和私有套接字。
