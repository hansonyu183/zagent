# #45 业务 2 的本地 Excel 独立验收

[工单](https://github.com/hansonyu183/zagent/issues/45)复用 #43 已合入主线的在线工具和 [合成数据](online_dx.sql)。Freehand 经本人在线会话调用 [dx-excel 版本 1](../../internal/toolkit/packages/dx-excel/1)，在自身断网沙箱生成工作簿。验收宿主只回读。

## 已核实的样本边界

[业务 2](https://github.com/hansonyu183/zagent/issues/29)要求同口径核对金额和来源。[#72 合成数据](https://github.com/hansonyu183/zagent/blob/1899d3edcb531191b7706bdd16d8dcbd43a2c6ed/tests/oit/payables.sql)基础上，仅补合成供应商编号、截止日边界和金额、核销流水。east 账套在线非管理员 finance 按已有 B 部门范围查询 C 类供应商应付，未指定供应商和账款分类。第 27 笔只属于部门 A，分组和明细均排除。保留负余额和缺到期日的未结项，不套用逾期提醒筛选。

按 [oit-go #238 在线契约](https://github.com/hansonyu183/oit-go/blob/f673c70bd5a1042115e3fd59e7e7bce5c8db6305/contracts/README.md#应付汇总和未结明细)，本人会话分页读取 DX 的 `books/parties/read` 和 `books/bills/read`，独立登录同一在线身份逐笔比对 `C/open`。各请求独立核权、取快照，验收期间合成数据静止。以下合计只用于这组样本。

| 截止条件 | 供应商 | 未结笔数 | 金额 | 已核销 | 余额 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 不传 through，取当前 | 3 | 29 | 1355.00 | 32.75 | 1322.25 |
| through=20261216，含当天 | 3 | 29 | 1339.99 | 40.00 | 1299.99 |

指定截止日按账单日期纳入，回退其后 A、B 流水，再筛未结。第 31 笔尚未发生，第 29 笔当时未结。S3 两笔抵消后仍保留。S1 按原值汇总得到 1249.99，逐笔显示值相加只有 1249.98。

接口未提供币种，不做折算。此处不定义全部应付的期间、分组、币种或汇率，不用 ds_012 替代。来源止于账套、接口、截止条件、供应商及账单 ID，未验原单联查。

## 文件工具

沿用 [工具库](../../docs/tools.md) 的登记、部署和授权机制。仅适用于已有在线 DX 两项读取许可、沙箱工具授权、独占密钥和指定文件创建权的本人。工具运行在已核验归属的原容器，依赖 Python 3 与 XlsxWriter 3.2.9。受信宿主按 [在线登录](../../docs/oit-tools.md) 运行 `oit-tools -freehand-online`，另提供同一 ZAGENT_TOOL_DIRECTORY。沙箱内不配置目录或凭证。

```json
{"action":"catalog","module":"excel","ledger":"east"}
{"action":"call","module":"excel","ledger":"east","tool":"dx-excel","arguments":{"target":"finance.xlsx","through":"20261216"}}
```

- 只接受文件名 finance.xlsx 和有效截止日。固定在 /workspace/finance.xlsx 独占新建，禁止覆盖、链接跟随或改存。使用内存组装工作簿。仅回送文件名和 SHA-256。失败或响应未知先检查原目标，不自动重投。
- 两张表分别读取当前与指定截止日的在线 DX 汇总和明细。宿主从绑定身份取数，按页核权，不接受模型自报数据。只走读接口，不调用 OIT 导出或 ds_012。打包后的 gzip 正文受现有 8192 字节输入限制，超限不写。各请求有独立快照，未提供跨请求一致性保证。
- 受信入口同时要求工具库的启用与授权、tool:dx-excel 和 operation:dx-excel:call 允许、document:workspace:finance.xlsx:create 允许。需确认时不写。策略只约束该工具，不改变沙箱用户本身已有的文件系统访问能力。

## 隔离运行

使用专用引擎，设置 ZA43_SOCKET 和干净的 OIT_SRC。对 [Freehand 镜像](../../docs/oit-tools.md) 在构建期加入 XlsxWriter，运行用户仍为 agent。宿主使用非 root 账号、PostgreSQL、Go 和装有 openpyxl 3.1.5 的 Python 3.10+。

```sh
docker -H "unix://$ZA43_SOCKET" build -t za45:base adapters/freehand
docker -H "unix://$ZA43_SOCKET" build -t za43:freehand - <<'EOF'
FROM za45:base
USER root
RUN python -m pip install --no-cache-dir XlsxWriter==3.2.9
USER agent
EOF
tests/oit/payables_xlsx.sh
```

2026-12-17 使用 oit-go 7c31386、Go 1.26.6、PostgreSQL 18.4、回环 39498、Freehand 0.1.5 与回环脚本模型。实测镜像在构建期离线装入相同版本的 Python 包。脚本创建临时集群，使用一次性合成身份，经管理 API 注册、部署、授权，不接既有账号或账套。

独立比较浏览器 API 和原生明细，从容器回读原文件并核摘要，openpyxl 与 SQL 核对两表的来源、分组、合计和逐笔金额。省略 `--summary` 时另验越界路径拒绝。验收端移开已核实的样本文件，使原目标空闲，再移除合成用户的文件创建权。目录与调用均拒绝，核对调用历史、工作区及 /tmp 无转存工作簿，原样本哈希不变。未接云文档。
