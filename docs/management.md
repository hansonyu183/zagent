# 单机管理服务 · D1

[需求 #37](https://github.com/hansonyu183/zagent/issues/37) · [管理 OpenAPI](../contracts/openapi.yaml) · [沙箱 OpenAPI](../contracts/sandbox.yaml)

## 启动与查询

从仓库根目录执行。使用 Go 1.23 以上、Docker Compose、Node 26、pnpm 11 和能读取 zerp-ui 发行包的 gh。先用独立密码配置 POSTGRES_PASSWORD 和 ZAGENT_PASSWORD，后者用于本地 admin。保留原数据库卷时使用初始化时的数据库密码。

```sh
export PGHOST=127.0.0.1 PGPORT=5437 PGUSER=postgres PGDATABASE=zagent
export POSTGRES_PASSWORD ZAGENT_PASSWORD PGPASSWORD="$POSTGRES_PASSWORD"
docker compose up --wait
(
  cd web
  gh release download ui-v0.52.0 -R hansonyu183/zerp-ui -p zerp-ui-0.52.0-mobile-summary.tgz --skip-existing
  shasum -a 256 -c SHA256SUMS-mobile-summary &&
    pnpm install --frozen-lockfile && pnpm build
)
go run ./cmd/zagent
```

服务仅监听回环地址，默认打开 http://127.0.0.1:8737/ 。可用 ZAGENT_PORT 同步修改服务和 CLI 端口。宿主机进程从当前目录提供 web/dist、/openapi.yaml 和 /sandbox.yaml，启动时在指定数据库建管理审计表。结束进程后执行 `docker compose down` 保留数据卷。

- 管理员用 admin 和平台密码登录。CLI 使用 ZAGENT_OPERATOR=admin 并从标准输入读取密码。平台不接受第三方令牌作为管理凭证。会话有效期 15 分钟，重启后失效。
- 在平台治理页面创建用户或独立 Agent，配置部门、权限模板和模型。用户无需外部账号即可启用。渠道是可选入口，绑定及解除均需先暂停该用户。独立 Agent 没有个人渠道。
- 审计按 X-Operation-ID 查询。用户身份只写摘要，操作记录不含业务正文和凭证。

## #29 自动化验收

运行 tests/management/standalone.sh。完整 Web、CLI 和容器路径另用 tests/management/run.sh，需要专用 Docker 引擎、构建产物与隔离数据库。详见[独立运行](independence.md)。
