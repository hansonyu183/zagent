# #45 业务 2 的本地 Excel 独立验收

[工单](https://github.com/hansonyu183/zagent/issues/45)复用 #43 已上线到主线的在线工具和 [合成数据](online_dx.sql)。真实 Freehand 返回两组未结汇总和明细，验收宿主调用本地 Excel 写入器。无新增文件工具、离线授权或云文档操作。

## 已核实的样本边界

[业务 2](https://github.com/hansonyu183/zagent/issues/29)要求同口径核对金额和来源。[#72 合成数据](https://github.com/hansonyu183/zagent/blob/1899d3edcb531191b7706bdd16d8dcbd43a2c6ed/tests/oit/payables.sql)基础上，仅补合成供应商编号、截止日边界和金额、核销流水。east 账套在线非管理员 finance 按已有 B 部门范围查询 C 类供应商应付，未指定供应商和账款分类。第 27 笔只属于部门 A，分组和明细均排除。保留负余额和缺到期日的未结项，不套用逾期提醒筛选。

按 [oit-go #238 在线契约](https://github.com/hansonyu183/oit-go/blob/f673c70bd5a1042115e3fd59e7e7bce5c8db6305/contracts/README.md#应付汇总和未结明细)，本人会话分页读取 DX 的 `books/parties/read` 和 `books/bills/read`，独立登录同一在线身份逐笔比对 `C/open`。各请求独立核权、取快照，验收期间合成数据静止。以下合计只用于这组样本。

| 截止条件 | 供应商 | 未结笔数 | 金额 | 已核销 | 余额 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 不传 through，取当前 | 3 | 29 | 1355.00 | 32.75 | 1322.25 |
| through=20261216，含当天 | 3 | 29 | 1339.99 | 40.00 | 1299.99 |

指定截止日按账单日期纳入，回退其后 A、B 流水，再筛未结。第 31 笔尚未发生，第 29 笔当时未结。S3 两笔抵消后仍保留。S1 按原值汇总得到 1249.99，逐笔显示值相加只有 1249.98。

接口未提供币种，不做折算。此处不定义全部应付的期间、分组、币种或汇率，不用 ds_012 替代。来源止于账套、接口、截止条件、供应商及账单 ID，未验原单联查。

## 运行

准备 [#43 的专用 Docker 引擎与镜像](../../docs/oit-tools.md)，设置 ZA43_SOCKET 和 OIT_SRC。使用非 root 账号、PostgreSQL、Go 和装有 openpyxl 3.1.5、XlsxWriter 3.2.9 的 Python 3.10+。执行 `tests/oit/payables_xlsx.sh`。

2026-12-17 使用 oit-go 7c31386、Go 1.26.6、PostgreSQL 18.4、回环 39498。脚本创建独立临时集群，仅监听私有 Unix socket。断网 Freehand 0.1.5 在合成 finance 绑定下用回环脚本模型发起查询。以不同分页大小独立请求浏览器 API 核组数、账单和余额，另核原生明细。Excel 仅接收 Freehand 的结果。结束时沿用 DX 夹具在一次性库撤销测试读权验证拒绝，回收容器、集群和工作簿。

- XlsxWriter 在指定路径 outputs/finance.xlsx 独占新建文件，按截止条件分表。openpyxl 回读两表的来源、分组、样本合计和逐笔金额。SQL 独立按部门和截止条件重算未结，再对照每组和每笔。
- 省略 `--summary` 时追加原拒写用例。第二次请求仅指定 outputs/read-only/sample.xlsx。新建的目录无写位，系统必须在打开目标时拒绝。检查整个输出目录无新增文件且此前工作簿 SHA-256 不变。此项只验证本地文件系统拒写，不代替平台或云文档授权验收。
