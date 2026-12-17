# OIT 员工渠道

按 [#29](https://github.com/hansonyu183/zagent/issues/29) 和 [#46](https://github.com/hansonyu183/zagent/issues/46)，员工端、渠道和框架接入归 ZAgent。此模块面向受信工作站，独立于管理服务和沙箱。OIT 通过公开 Go 契约提供同一在线会话的身份、本人确认签名、单据定位及报表权限。普通 oit 服务无需 ZAgent。未增加 HTTP 路由。

- [交办终端](docs/employee-desk.md)启动 [employee](cmd/employee/main.go)。[宿主](employeehost/start.go)使用私有 Unix 流，分别连接首发映射库、平台库和收件库。沿用原映射表和请求键，不清空历史或重发已尝试的消息。
- [首发登记](docs/first-send.md)、[交付与回读](docs/channel-dispatch.md)、[消息证明](docs/message-proof.md)与[状态证明](docs/presence-proof.md)由渠道负责。消息直达本人 Agent，管理适配器只接收状态或唤醒请求与本人证明。
- [采购确认](docs/employee-confirmation.md)使用独立受信终端。凭据只在受信登录与复核流程中使用，不传给模型。原交办与采购办理的同一次登录交接、原业务菜单接入仍待 #46 联验。

## 构建和隔离验证

从 ZAgent 根目录执行。使用 Go 1.26.6，OIT_SRC 指向 [oit-go #273 的候选](https://github.com/hansonyu183/oit-go/commit/7fdbe789b8a5855edd63d35fe39395c25536e371) 干净检出。临时工作区只组合本地模块，无需改动业务服务的 go.mod。

```sh
export OIT_SRC=/path/to/oit-go
cd integrations/oit
tmp=$(mktemp -d)
python3 tests/workspace.py "$tmp" "$OIT_SRC"
GOWORK="$tmp/go.work" go build -o "$tmp/" ./cmd/...
GOWORK="$tmp/go.work" go test -race ./...
bash tests/firstsend/run.sh
bash tests/firstsend/run.sh --host
bash tests/firstsend/run.sh --desk
MYSQL_HOME=/path/to/mysql8 bash tests/confirm.sh
```

隔离测试需要 PostgreSQL 18 工具、OpenSSL、Python 3 和 trash。测试使用 Go overlay 复用 OIT 私有合成夹具，运行代码只引用公开接口。终端测试使用不可用的目标验证恢复，不代表模型或实际业务写入已通过。
