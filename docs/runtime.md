# #42 单机运行与隔离

[管理 API](../contracts/sandbox.yaml) 由 zagent 注册。先启动管理服务初始化表，再在受信宿主用同一个 PostgreSQL 和 ZAGENT_SOCKET 启动 `go run ./cmd/zagent-runtime -egress`（一个实例，需 Docker CLI）。不传 -egress 时只有调度。沿用系统管理员鉴权，渠道不能拿管理令牌。Agent 归属、启用与用户授权由治理侧判断。

## 生命周期

- 管理端创建后按需 POST wake，长任务在 idleSeconds 内重复 wake 续期。start、restart 同样重计。204 后读取状态，running 仅表示容器已启动。出口、框架和业务就绪需另探测。宿主按指定 Agent 调用 sandbox.OwnedID 核对归属标签、取得容器 ID，不提供渠道发现接口。
- GET/PUT policy 按 Agent 读取或替换设置。默认 idleSeconds 为 1800，resident 为 false。控制器每秒检查，按最后一次启动或续期计时，未接入续期的原始进程活动不延时。已激活的 resident 实例退出后自动唤醒。显式 stop 取消激活。调度进程停止期间没有自动启停。
- POST rebuild 限停止的配额实例。保留同一 /workspace，更换为当前受信镜像，回读挂载再删除旧容器。失败时检查 Docker 中 zagent- 前缀容器和 za-backup-旧ID，核对卷归属后再恢复名称。按旧 ID 绑定的工具须重新部署。POST clone/{target} 只沿用资源限额，用干净基础镜像和目标独占卷。事先分配全新目标 ID 与空卷，不复制源环境、授权、调度和数据。
- 创建时指定 diskMiB 选择独立 ext4 卷，限额包含文件系统开销，根只读，/tmp 为 64 MiB 临时内存盘。软件、依赖、会话与配置放 /workspace。未指定时沿用 [A1](sandbox.md) 匿名卷，无磁盘配额，不支持保数据重建。镜像不得带凭证、业务数据或额外挂载。受信宿主独占引擎并控制卷，核对标签、容量和设备映射。示例脚本通过 udev 的文件系统 UUID 挂载，避免 loop 编号变化导致串卷。重启宿主后须先重新关联各盘文件并检查 UUID 再启动服务。

使用 [#40 Freehand 安装镜像](freehand-install.md) 的配额实例另有专属只读配置卷。重建不复用该卷，按当前授权重新发布。

## 出口与审计

Docker 网络始终为 none。镜像内 zagent-bridge 只监听回环 3128，通过宿主按容器 ID 打开的 exec 标准流传递 CONNECT。脚本可跳过代理但没有直连路由。端口不发布，不注入 Docker socket、管理或数据库凭证。宿主按桥所属 Agent 检查治理模板，拒绝沙箱保留名与同机托管容器 IP，按解析出的 IPv4 校验并直连同一地址。默认白名单，域名需明确授权才代查 DNS。支持 TCP CONNECT，不提供普通 HTTP 转发、UDP 或 IPv6。策略在新建连接时判断，已建立连接不会强制断开。

管理请求查 management_operations。自动启停和出口查 sandbox_events 的 at、agent、action、code。网络目标只保留请求地址的 SHA-256。200 表示授权，403 表示拒绝，写审计失败不拨号。上游连接失败返回 502。无路由的直连尝试由网络命名空间阻断，不经过代理日志。

## #29 自动化验收

在一次性 Linux Docker 引擎上准备 [A1](sandbox.md) 所述 Alpine 根文件系统。以下用 arm64，构建上下文只放桥程序和 Dockerfile。Docker CLI 与 ZAGENT_SOCKET 必须指向同一专用引擎。PG 环境须允许新建测试库，管理端口 18838 空闲。TEST_LAN_IP 为宿主私网测试地址，短时监听随机端口，只返回合成文本。公网需能访问 dl-cdn.alpinelinux.org:443。

```sh
docker import --change 'CMD ["sleep","infinity"]' "$ROOTFS" za42:alpine
build=$(mktemp -d)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$build/zagent-bridge" ./cmd/zagent-bridge
docker build -t za42:ready -f - "$build" <<'IMAGE'
FROM za42:alpine
RUN apk add --no-cache lynx curl && ln -s /workspace/tools /opt/zagent
COPY --chmod=755 zagent-bridge /usr/local/bin/zagent-bridge
ENV HOME=/workspace
IMAGE
rm "$build/zagent-bridge"
rmdir "$build"
# 在专用引擎所在的 Linux 主机执行，Colima 可在 sudo 前加入 colima ssh -p 专用配置名 --
for id in alpha beta gamma; do sudo sh -s -- "$id" 128 < tests/runtime/volume.sh; done
ZAGENT_IMAGE=za42:ready TEST_LAN_IP="$TEST_LAN_IP" python3 -B tests/runtime/acceptance.py
```

脚本清理测试库、进程和容器。卷含合成标记，验收后销毁专用测试引擎和数据盘。

2026-12-17 在 macOS arm64、Go 1.26.6、Colima Linux arm64、Docker Engine 29.5.2、PostgreSQL 18.4、Alpine 3.22.2、Lynx 2.9.2 实测。测试镜像以相同组件导入后安装并提交。

| 操作 | 独立回读 |
| --- | --- |
| 两个不同负责人的实例并发运行 | 两个 Lynx 分别在第二次请求发回自己的 Cookie，文件、合成凭证、会话、可执行依赖独立。宿主挂载注入、脚本挂载、根写入失败 |
| 1 核、256 MiB、128 MiB 盘 | inspect 仅本实例卷，cgroup cpu.max 与 memory.max 匹配，写入 129 MiB 报空间不足 |
| 默认、离线、白名单、内网、互联网、开放 | 两端本地监听可达，五种模式双向互访失败，私网服务与公网按策略连接，同站点并发一允一拒，显式拒绝和停用后均拦截。独立 SQL 回读 8 次授权、30 次拒绝，管理拒绝 3 次 |
| 读取默认 1800 秒、调至 2 秒、常驻故障恢复、显式停止、冷启动、重建、克隆 | 到期停止，常驻被杀后恢复，显式停止后保持退出，重建 ID 变化且数据保留，克隆不含源标记 |

未等待完整 30 分钟。未测试 Chromium、真实员工凭证、渠道或框架就绪、OIT 和宿主重启恢复。
