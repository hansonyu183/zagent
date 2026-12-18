# 员工交办终端

[oit-desk](../cmd/oit-desk/main.go) 是受信本机父进程。它直接启动同模块的 [employee](../cmd/employee/main.go)。仅在受信、员工独占的 Unix 终端使用。须由宿主方控制二进制、启动参数、进程环境和私有目录，不能让员工或模型自行配置宿主、接触密钥或读取其他人的记录。

## 启动及恢复

按[构建说明](../README.md)单独装配 employee、zagent-presence、渠道库和接收端。先独立启动 OIT，OIT_ADDR 为受信回环地址和实际端口，例如 127.0.0.1:8080。给每项新交办分配私有目录内一个尚不存在的记录路径。示例中的路径均由受信启动方提供。

```sh
go build -o oit-desk ./cmd/oit-desk
./oit-desk -employee "$EMPLOYEE" -oit "$OIT_ADDR" -employee-host "$HOST" -record "$RECORD"
./oit-desk -employee "$EMPLOYEE" -oit "$OIT_ADDR" -employee-host "$HOST" -record "$RECORD" -resume
```

第二次调用仅在需要核对或恢复时运行。每次从员工终端读取账套、操作员及不回显的口令。父进程通过配置的回环地址调用原生 POST /api/v1/_session/signin 和带 CSRF 的 GET /api/v1/_session，按后者的实际身份绑定记录。不使用代理、重定向、离线授权或预填会话。

新请求选择聊天、业务文本、单张 AB、有序 AB 多选或 ds_012 供应商与计划付款截至日。手工输入定位字段，账套固定为本人登录账套，继续对话可填写本人已有会话 ID。当前没有浏览器业务页自动取选。输入“发送”仅表示交办，不能替代[操作确认](employee-confirmation.md)。

发送前以私有文件保存本人、随机请求键和原始 [Input](first-send.md)，拒绝覆盖。不保存口令、会话凭据或回复。记录含明文交办及引用，须按业务数据保护和保留，使用支持硬链接和同步的本地私有文件系统。恢复须以原账套原本人重新登录，核对原文后沿用原件。禁止编辑或在结果未决时换路径重投。

父进程通过继承的 Unix socketpair 提交 Ledger、Token、CSRFToken 和 Input。员工宿主按现权调度并校验回执，已尝试消息仅按原 ID 回读。未就绪或丢回执保留原记录。拒绝、冲突或未确认不显示回复。终端转义回复中的控制字符。每次交办结束关闭私有连接并等待子进程退出。未新增 HTTP 路由或管理直连。

## 定向验收

在本模块执行 `bash tests/firstsend/run.sh --desk`。依赖 Go 缓存、PostgreSQL 工具、OpenSSL、Python 3 和 trash。伪终端只输入员工按键。实际父子进程在一次性合成库登录，核对 AB 引用、换人拒绝和重启后原键与两项 ID。平台库留空，未向 Agent 投递。另用 `go test -race ./cmd/oit-desk` 以合成回执验证显示与错误隔离。热态真实回复、冷启动、外部来源服务和浏览器集成须另行联验。
