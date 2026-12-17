# 单机 Docker 沙箱 · A1

[#34](https://github.com/hansonyu183/zagent/issues/34) 提供宿主机 Go 模块。
[#37](https://github.com/hansonyu183/zagent/issues/37) 负责统一管理入口、管理员会话与审计。
挂载时保留路径前缀，传入宿主机校验的系统管理员权限判断，并在外层记录操作结果。
[OpenAPI](../contracts/sandbox.yaml) 使用管理服务的 bearer 会话。禁止直接信任客户端角色字段。

```go
mux.Handle("/sandboxes/", sandbox.New(socketPath, trustedImage, isSystemAdmin))
```

- 宿主使用本机 Linux Docker Engine 的 Unix socket，支持 API v1.45。镜像由宿主预装并固定，须有前台启动命令，工作目录为 /workspace。仅受信管理员可以控制引擎。保留 zagent- 名称前缀和 com.zagent.agent 标签。
- POST 创建、PUT 调整整核与 MiB 上限。P0 空白网络许可集用 none，隔离 PID、文件系统、网络和 IPC，禁提权、移除 capabilities，不挂载宿主目录或套接字。软件包可离线安装。独立出口、磁盘配额和调度见 [A3 使用与验收](runtime.md)。
- 未指定 diskMiB 时，工作目录使用每个容器独占的 Docker 匿名卷，软件和系统配置写入容器可写层。stop 保留两者，start 恢复原实例，restart 重启。管理进程重启后按名称和归属标签定位，以容器 ID 操作。删除容器会丢失可写层，归档恢复另行交付。
- 启动操作返回 204 表示引擎接受操作。GET 读取实际进程状态、退出码、OOM、引擎错误标记、累计 CPU 纳秒和内存字节。停止时用量返回零。logs 返回引擎近期生命周期事件与最近启停结果，事件受引擎缓存限制。原始输出、命令、标签、引擎报错可能含敏感内容，只保留在受控宿主。长期审计由 D 管理。

## #29 自动化验收

在独立测试引擎使用同架构 Alpine minirootfs 与匹配的已签名 tree APK。下例从本地文件导入测试镜像，使用专用空闲标签。先将 ZAGENT_SOCKET、ROOTFS 和 ZAGENT_APK 设为相应绝对路径，确保 APK 可读（0644）。

```sh
export ZAGENT_SOCKET ZAGENT_APK
docker -H "unix://$ZAGENT_SOCKET" import \
  --change 'CMD ["sh","-c","if test -f fail; then echo synthetic-secret >&2; exit 42; fi; exec sleep infinity"]' \
  "$ROOTFS" zagent-test:34
go test -count=1 -timeout=90s -v ./internal/sandbox -run '^TestDocker$'
docker -H "unix://$ZAGENT_SOCKET" image rm zagent-test:34
```

未设置 socket 时常规 Go 测试跳过真实验收。TestDocker 启动本机临时 HTTP 服务，通过 bearer 测试会话操作，
用 Docker CLI 独立读取并清理测试容器。验收身份为合成管理员，D 的实际登录、审计与联调另验。
本项不调用 OIT、模型或运行框架。

2026-12-17 在 macOS arm64、Go 1.26.6、Colima Linux arm64、Docker CLI 29.6.2 / Engine 29.5.2 上通过。
使用 Alpine 官方 v3.22 releases/aarch64 的 alpine-minirootfs-3.22.2-aarch64.tar.gz（校验官方 SHA256）
和 main/aarch64 的 tree-2.2.1-r0.apk。

| 操作 | 独立回读 |
| --- | --- |
| 创建两个实例、调整配额、启动 | inspect 与 API 的 ID 和状态一致，内存上限 192 / 256 MiB，网络 none，两者 CPU、内存读数均大于零 |
| 写工作文件、安装 tree、写 /etc 配置，停止、重启 HTTP 服务、恢复、重启 | 原 ID 下文件和配置按各自标记匹配，tree 可执行 |
| 两端分别监听 8080 / 8081 | 本地端口可达，双向读取对方文件、进程和连接对方端口均失败 |
| A 注入启动故障 | wait 返回 42，API 为 exited，日志有 die 和退出码，原始合成敏感串未返回。B 启动时间不变，端口可达 |
