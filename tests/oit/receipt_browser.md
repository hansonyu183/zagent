# #45 业务 1 · 浏览器收货查询独立验收

[业务 1](https://github.com/hansonyu183/zagent/issues/29) 的在线读取部分。按 [oit-go #240 浏览器契约](https://github.com/hansonyu183/oit-go/blob/f537c7f765827e843c0b9e0d7ce4e5c77623d227/contracts/README.md#浏览器-aaab-查询) 使用登录给出的 voucher:AB 路由、同账套在线身份和模型版本，省略 X-OIT-Client。列表没有供应商和商品行。保留单据日期条件，以 next 续传 before，逐单按 ID 取详情。按标题读取通用头和物资头，核对单据类型、ID、单号、日期、状态，再按 eba_type=B、eba_id=S1 选取行。缺失详情或供应商不明会使验收失败。

## 复跑

沿用 [#35 一次性 MySQL 空表、账号、配置和合成登录说明](../../docs/research/oit-go.md#复跑-29-p0)。本轮使用干净的 f537c7f765827e843c0b9e0d7ce4e5c77623d227 构建 cmd/oit，模型 oit-application-model-27。仅在隔离建样阶段依次装入 [sample.sql](sample.sql) 和 [receipt_browser.sql](receipt_browser.sql)。沿用非管理员 reader 的 v_ab/A，仅可见自己创建的单据，无 AA 授权。不要对共享库执行。

浏览器单据注册要求隔离草稿和过账配置。仅在一次性实例使用，服务和验收 SQL 账号仅有 SELECT。指定独占回环端口，配置中的 listen、MySQL DSN 和验收连接与各自端口一致。设置 #35 所述 ZA35_MY_CNF、ZA35_PASSWORD 后执行以下命令。

```sh
cd tests/oit
ZA45_BROWSER_PORT=35452 python3 -B -m unittest -v test_receipt.Receipt.test_browser_receipts
```

## 隔离回读

2026-12-17，Go 1.26.6，MySQL 5.7.40，数据库回环 35451。合成数据静止，各请求独立核权和取快照。查询 20260201 至 20260203（含两端），每页两笔。第一页 AB-23、AB-22，第二页 AB-21。AB-22 属于 S2。范围外的 AB-24 不在列表中，直接读取返回 404。日期之外的 AB-20、AB-25 未出现。单独验证 supplierId 返回 400。两个错误均无业务数据。

独立 SQL 只对照已授权范围的 AB 头和行，按原值核对，不换算或合并数量和金额。来源字段仅指 AB 行上的引用，不展开 AA。

| 单号 / 行 | 商品 | inp_num | std_num | tax_amount | total_amount | 来源类型 / ID / 单号 / 行 |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| AB-23 / 1 | P2 | 3.0000 | 3.0000 | 6.00 | 6.00 | 无，存储 ID 0 对应接口 null |
| AB-21 / 1 | P1 | 1.2500 | 2.5000 | 4.25 | 4.25 | AA / 91 / AA-91 / 7 |
| AB-21 / 2 | P2 | 2.0000 | 2.0000 | 10.00 | 10.00 | AA / 91 / AA-91 / 8 |

只验证浏览器在线表示，未注册工具。未验 Agent 绑定、唤醒、并发隔离或正式业务链。[#45](https://github.com/hansonyu183/zagent/issues/45) 仍依赖 #43。
