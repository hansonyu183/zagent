# OIT 员工渠道

按 [#29](https://github.com/hansonyu183/zagent/issues/29) 和 [#46](https://github.com/hansonyu183/zagent/issues/46)，员工端、消息、签名、渠道和框架接入归 ZAgent。受信进程只通过公开 HTTP 核验 OIT 在线身份和业务权限。两个项目独立构建，均不导入对方的 Go 包。

- [交办终端](docs/employee-desk.md)启动 [employee](cmd/employee/main.go)。[宿主](employeehost/start.go)使用私有 Unix 流，分别连接首发映射库、平台库和收件库。沿用原映射表和请求键，不清空历史或重发已尝试的消息。
- [首发登记](docs/first-send.md)、[交付与回读](docs/channel-dispatch.md)、[消息证明](docs/message-proof.md)与[状态证明](docs/presence-proof.md)由渠道负责。消息直达本人 Agent，管理适配器只接收状态或唤醒请求与本人证明。
- [采购确认](docs/employee-confirmation.md)使用独立受信终端。凭据只在受信登录与复核流程中使用，不传给模型。原交办与采购办理的同一次登录交接、原业务菜单接入仍待 #46 联验。

## 构建和隔离验证

使用 Go 1.26.6，从 ZAgent 根目录执行。构建无需 OIT 源码。仅隔离联验需要将 OIT_SRC 指向 [oit-go #274 候选](https://github.com/hansonyu183/oit-go/commit/505ba02552592f23a21960ee8c9caae500086947) 干净检出。

```sh
export OIT_SRC=/path/to/oit-go
cd integrations/oit
tmp=$(mktemp -d)
export GOWORK=off
go build -o "$tmp/" ./cmd/...
go test -race ./...
bash tests/firstsend/run.sh
bash tests/firstsend/run.sh --host
bash tests/firstsend/run.sh --desk
MYSQL_HOME=/path/to/mysql8 bash tests/confirm.sh
```

隔离测试需要 PostgreSQL 18 工具、OpenSSL、Python 3 和 trash。测试另起 OIT 进程，使用合成账套和回环 HTTP。终端测试使用不可用的目标验证恢复，不代表模型或实际业务写入已通过。
