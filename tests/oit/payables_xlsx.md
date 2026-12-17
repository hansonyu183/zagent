# #45 业务 2 的本地 Excel 独立验收

[工单](https://github.com/hansonyu183/zagent/issues/45)依赖 #43。仅供验收程序使用，不注册工具，不接入 Agent、离线授权或云文档。

## 已核实的样本边界

[业务 2](https://github.com/hansonyu183/zagent/issues/29)要求同口径核对金额和来源。[#72 合成数据](https://github.com/hansonyu183/zagent/blob/1899d3edcb531191b7706bdd16d8dcbd43a2c6ed/tests/oit/payables.sql)中，使用 east 账套的在线非管理员 finance，按现有 B 部门范围分页读取 GET /api/v1/ebm/ebm_rep.pay/C/open。C 对应[供应商应付 DX](https://github.com/hansonyu183/oit-go/blob/adc47c4758878b5e4f0c733a447c81b6c9a01853/internal/party/opening.go)。[当期未结查询](https://github.com/hansonyu183/oit-go/blob/adc47c4758878b5e4f0c733a447c81b6c9a01853/internal/store/party.go)不传截止日，按当前可见且金额与已核销额不同的账单返回。保留负余额、到期当天及缺到期日的记录。#72 的双方交集和逾期正余额筛选只适用于提醒。

仅核对这组数据。业务 2 尚未明确正式报表是否只取当前未结、期间和截止日、供应商及账款分类分组、币种与折算规则。样本没有供应商编号和币种，不能据此认定全部应付、按币种汇总或正式报表完成。来源粒度到接口、账套、类别及账单 ID，未验原始凭证追溯。

## 运行

使用非 root 账号，准备 PostgreSQL 命令行与本地服务端、Go、curl、Python 和干净的 oit-go 测试检出。本仓库需包含 #72 的固定提交对象，脚本直接用 git show 读取，不依赖其工作树。缺少对象时可从 origin 拉取 PR #72 引用。验收用的 Python 环境应安装 openpyxl 3.1.5 和 XlsxWriter 3.2.9。

```sh
OIT_SRC=/path/to/isolated/oit-go tests/oit/payables_xlsx.sh
```

脚本创建独立临时 PostgreSQL 集群，仅监听私有 Unix socket。oit-go 只监听临时回环端口，仅装配在线账套。验收夹具使用已有合成身份和范围，不变更运行中的权限。Excel 只接收 API 数据，SQL 仅用于独立验收。结束时关闭进程并删除账套和工作簿。

- XlsxWriter 在指定路径 outputs/finance.xlsx 独占新建文件，openpyxl 回读来源、笔数、每行金额和合计。验收 SQL 独立按样本部门范围过滤、逐行计算并用窗口函数汇总。应有 29 笔，金额 1355.00、已核销 32.75、余额 1322.25。第 26 笔余额 37.25 只是一笔。部门 A 专属的第 27 笔和已结的第 29 笔不应出现。
- 第二次请求仅指定 outputs/read-only/sample.xlsx。新建的目录无写位，系统必须在打开目标时拒绝。检查整个输出目录无新增文件且此前工作簿 SHA-256 不变。此项只验证本地文件系统拒写，不代替平台或云文档授权验收。
