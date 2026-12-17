# #45 业务 2 的本地 Excel 独立验收

[工单](https://github.com/hansonyu183/zagent/issues/45)依赖 #43。仅供验收程序使用，不注册工具，不接入 Agent、离线授权或云文档。

## 已核实的样本边界

[业务 2](https://github.com/hansonyu183/zagent/issues/29)要求同口径核对金额和来源。[#72 合成数据](https://github.com/hansonyu183/zagent/blob/1899d3edcb531191b7706bdd16d8dcbd43a2c6ed/tests/oit/payables.sql)基础上，仅补合成供应商编号、截止日边界和金额、核销流水。east 账套在线非管理员 finance 按已有 B 部门范围查询 C 类供应商应付，未指定供应商和账款分类。第 27 笔只属于部门 A，分组和明细均排除。保留负余额和缺到期日的未结项，不套用逾期提醒筛选。

按 [oit-go #238 在线契约](https://github.com/hansonyu183/oit-go/blob/f673c70bd5a1042115e3fd59e7e7bce5c8db6305/contracts/README.md#应付汇总和未结明细)，同一会话分页读取 DX 的 `books/parties/read` 和 `books/bills/read`，逐笔比对 `C/open`。各请求独立核权、取快照，验收期间合成数据静止。以下合计只用于这组样本。

| 截止条件 | 供应商 | 未结笔数 | 金额 | 已核销 | 余额 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 不传 through，取当前 | 3 | 29 | 1355.00 | 32.75 | 1322.25 |
| through=20261216，含当天 | 3 | 29 | 1339.99 | 40.00 | 1299.99 |

指定截止日按账单日期纳入，回退其后 A、B 流水，再筛未结。第 31 笔尚未发生，第 29 笔当时未结。S3 两笔抵消后仍保留。S1 按原值汇总得到 1249.99，逐笔显示值相加只有 1249.98。

接口未提供币种，不做折算。此处不定义全部应付的期间、分组、币种或汇率，不用 ds_012 替代。来源止于账套、接口、截止条件、供应商及账单 ID，未验原单联查。

## 运行

使用非 root 账号，准备 PostgreSQL 命令行与本地服务端、Go、curl、Python 3.10+ 和干净的 oit-go 测试检出。本仓库需包含 #72 的固定提交对象，脚本直接用 git show 读取，不依赖其工作树。缺少对象时可从 origin 拉取 PR #72 引用。验收用的 Python 环境应安装 openpyxl 3.1.5 和 XlsxWriter 3.2.9。

```sh
OIT_SRC=/path/to/isolated/oit-go tests/oit/payables_xlsx.sh --summary
```

脚本创建独立临时 PostgreSQL 集群，仅监听私有 Unix socket。oit-go 只监听临时回环端口，仅装配在线账套。验收夹具使用已有合成身份和范围，不变更运行中的权限。Excel 只接收 API 数据，SQL 仅用于独立验收。结束时关闭进程并删除账套和工作簿。

- XlsxWriter 在指定路径 outputs/finance.xlsx 独占新建文件，按截止条件分表。openpyxl 回读两表的来源、分组、样本合计和逐笔金额。SQL 独立按部门和截止条件重算未结，再对照每组和每笔。
- 省略 `--summary` 时追加原拒写用例。第二次请求仅指定 outputs/read-only/sample.xlsx。新建的目录无写位，系统必须在打开目标时拒绝。检查整个输出目录无新增文件且此前工作簿 SHA-256 不变。此项只验证本地文件系统拒写，不代替平台或云文档授权验收。
