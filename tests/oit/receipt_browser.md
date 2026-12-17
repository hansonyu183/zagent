# #45 业务 1 · 浏览器收货查询独立验收

[业务 1](https://github.com/hansonyu183/zagent/issues/29) 的在线读取部分。按 [oit-go #240 浏览器契约](https://github.com/hansonyu183/oit-go/blob/f537c7f765827e843c0b9e0d7ce4e5c77623d227/contracts/README.md#浏览器-aaab-查询) 使用登录给出的 voucher:AB 路由、同账套在线身份和模型版本，省略 X-OIT-Client。列表没有供应商和商品行。保留单据日期条件，以 next 续传 before，逐单按 ID 取详情。按标题读取通用头和物资头，核对单据类型、ID、单号、日期、状态，再按 eba_type=B、eba_id=S1 选取行。缺失详情或供应商不明会使验收失败。

## 复跑

准备 [#43 的专用 Docker 引擎及 za43:freehand 镜像](../../docs/oit-tools.md)，设置 ZA43_SOCKET、MYSQL_HOME、OIT_SRC。使用干净的 [oit-go #258](https://github.com/hansonyu183/oit-go/tree/7c31386c0200c1d895a436dac12e310b9c5b155e)。运行 `tests/oit/receipt_freehand.sh`。入口从上游三份合成夹具只取建表与增列语句，复用 [sample.sql](sample.sql) 和 [online_ab.sql](online_ab.sql)。浏览器单据注册要求隔离草稿和过账配置。私有 MySQL 业务库的服务账号和独立 SQL 账号均为只读 probe。验收后回收容器和两种临时数据库。

## 隔离回读

2026-12-17，Go 1.26.6、MySQL 8.0.41、PostgreSQL 18.4、回环 39496、模型版本 oit-application-model-27。合成 reader 绑定 za35，本人创建范围，只有 AB 读权。断网 Freehand 0.1.5 用回环脚本模型调用真实在线工具，按号来源仅保留 AB 的引用字段。受信工具对列表和详情取交集。另一次同身份登录独立请求浏览器 API，逐行与 Freehand 和 SQL 比较。查询 20260201 至 20260203（含两端），每页两笔。第一页 AB-23、AB-22，第二页 AB-21。AB-22 属于 S2。范围外的 AB-24 不在列表中，直接读取返回 404。日期之外的 AB-20、AB-25 未出现。单独验证 supplierId 返回 400。两个错误均无业务数据。

独立 SQL 只对照已授权范围的 AB 头和行，按原值核对，不换算或合并数量和金额。来源字段仅指 AB 行上的引用，不展开 AA。

| 单号 / 行 | 商品 | inp_num | std_num | tax_amount | total_amount | 来源类型 / ID / 单号 / 行 |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| AB-23 / 1 | P2 | 3.0000 | 3.0000 | 6.00 | 6.00 | 无，存储 ID 0 对应接口 null |
| AB-21 / 1 | P1 | 1.2500 | 2.5000 | 4.25 | 4.25 | AA / 91 / AA-91 / 7 |
| AB-21 / 2 | P2 | 2.0000 | 2.0000 | 10.00 | 10.00 | AA / 91 / AA-91 / 8 |

使用验收宿主建立绑定和调用，未验从 OIT 页面唤醒、多人并发或付费模型。采购与财务样本各用新容器和新数据库。
