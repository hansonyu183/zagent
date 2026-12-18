# OIT 原生接口与授权

[当前范围](https://github.com/hansonyu183/zagent/issues/29)只允许通过受信宿主访问已核验的原生操作。oit-go 无需提供工具目录、业务流程或提醒服务。宿主从 OIT_RELEASE_REPO 的 Git 提交读取发布清单，检查摘要、版本和所用服务契约。变更不兼容时停止调用。新增路径不会自动开放。

## 本人查询

宿主指定 Agent，逐行接收 JSON。调用方不能传身份、令牌、URL 或请求头。每次发现和调用都按账套、操作策略、当前绑定和授权核验。目录结果不授予后续权限。

```json
{"action":"catalog","module":"sup","ledger":"east"}
{"action":"call","module":"sup","ledger":"east","tool":"sup.v_ab.by-number","number":"AB-1"}
{"action":"catalog","module":"ebm","ledger":"east"}
{"action":"call","module":"ebm","ledger":"east","tool":"ebm.pay.C.open","params":{"partyId":"P","limit":25}}
```

操作策略资源为 operation:oit: 加操作名。收货按号读取支持本人确认。应付查询还需独立批准 payable-open 且策略为 allow，按原生范围返回一页。params 可为空对象，支持 partyId、brandId、through、limit 和 afterId。即使本页为空也须按 next.id 继续，直到无 next。每次重新取权，失败不得将部分结果当作完整报表。

## 受信员工入口

[采购确认与查证](aa-current.md)仅供受信员工宿主。保留本人绑定、来源核对、操作确认和丢回执查证。-payable-source 仅验证员工报表来源，不负责报表导出。无沙箱通用写入口，未知结果不得重提。

## 隔离验证

设置 OIT_RELEASE_REPO 指向只读 oit-go 检出，运行 python3 -B tests/oit/contract_report.py。设置 OIT_SRC 指向同一干净版本，PGHOST 指向专用临时 PostgreSQL，再运行 tests/oit/identity.sh contracts、reference 和 wait。契约测试不代表业务 1–4 已完成真实验收。
