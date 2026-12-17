# P0 收货查询与 oit-go 契约差异

[验收 #35](https://github.com/hansonyu183/zagent/issues/35) · [总规格 #29](https://github.com/hansonyu183/zagent/issues/29) · [扩大接入 #25](https://github.com/hansonyu183/zagent/issues/25)

**结论**　隔离账套能用普通操作员查收货，能独立核对和拒绝无权请求。登录路由和资源标记都不足以生成按权工具。缺少长期授权及完整的机器可读操作映射，P1 不能依赖当前登录响应直接开放工具。

## 2026-12-17 实测

本地 macOS arm64、Go 1.26.6，直接构建 [oit-go 0ee2d79](https://github.com/hansonyu183/oit-go/tree/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf) 的 cmd/oit，go version -m 核实 vcs.modified=false。独立 MySQL 5.7.40 临时实例，仅复制 KY 开发库相关空表结构，账套 za35 全合成。服务仅监听回环，数据库账号仅 SELECT。直测两个 HTTP 表示，未经过 Caddy、桌面客户端、Agent、模型或正式工具服务。这里的实发指该版本实际注册及本次可调用的入口，不代表共享站点已部署该提交。

1. 两个非管理员各自登录浏览器及服务接口。reader 仅经 buyer 角色获 v_ab/A，denied 无角色。两者浏览器均返回 voucher:AB → sup/v_ab、permissions.resources={}。服务 GET /_session 分别确认账套、操作员及非管理员身份。
2. 浏览器 GET /sup/v_ab?from=20260102&to=20260102 返回 AB-12、AB-11，无下一页。AB-13 在次日被排除。列表仅支持 number、state、from、to、before、after、pageSize，未返回供应商。逐笔 GET /sup/v_ab/{id} 读取已授权的物资头，按 eba_id=S1 排除 S2 的 AB-12。只在验收进程内过滤，不能承诺服务端供应商过滤。扩大接入需支持按供应商限取，避免为选一笔而提取整日详情。
3. 另行登录服务接口，直接 GET /sup/v_ab/by-number/AB-11。验收端另用 mysql 按单据类型、日期、供应商联查 ebs_v、ebs_vr、ebs_vr_item。按单号、item_id 逐行比较十进制 inp_num 和 tax_amount，对应 quantity 和 nativeTaxAmount。该样本行金额合计等于 nativeAmount，不推广为其他税制的计算规则。

| 单号 / 行 | 浏览器数量 / 金额 | 服务 API | MySQL |
| --- | --- | --- | --- |
| AB-11 / 1 | 1.2500 / 4.25 | 1.2500 / 4.25 | 1.2500 / 4.25 |
| AB-11 / 2 | 2.0000 / 10.00 | 2.0000 / 10.00 | 2.0000 / 10.00 |

[自动验收](../../tests/oit/test_receipt.py) 三项通过。上述列表、ID 详情、按号详情在匿名时均为 401，无权时均为 403，仅有错误信息。额外在一次性实例把首行改为 4.26，正例如期失败，复原后通过。保持同一短令牌清空角色动作，GET /_session 仍为 200，按号读取从 200 变 403，恢复 A 后为 200。重启进程，原令牌按号读为 401，重新登录后三项通过。后两项是人工故障注入，未实现自动续接。

## 从迁移表到当前路由

[迁移表](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/docs/plans/mup-api.md) 的 150 组是 6a82cb6 基线。实测 GET /v1/ledgers、/api/ledgers 均 404，GET /api/v1/_session/ledgers 为 200。下表现行路径省略 /api/v1。除上文实测外均为固定版本源码核查，注册还受账套开关、对象登记和权限约束。

[路由分发](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/cmd/oit/httpapi/router.go) 用 X-OIT-Client: service 选择直连服务表示。[浏览器](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/docs/browser-integration.md) 用 X-OIT-Model-Version: oit-application-model-27，错版 409。登录后均传 X-OIT-Ledger 和 Bearer，认证非 GET 须带 X-CSRF-Token。Caddy 移除服务标头。映射键须区分表示、方法、路径、具体操作及账套。

| 旧入口或领域 | 当前入口及边界 |
| --- | --- |
| /v1/ledgers/{ledger}/session、/api/session/signin | POST /_session/signin。服务传账套头、operator/password，返回 token、csrfToken、expiresAt。浏览器传 ledgerId/identifier/password，data 中另有 ledger、operator、absoluteExpiresAt、routes、permissions 等。 |
| /api/vouchers/instances/{type}、records/{type} | 浏览器 GET /{M}/{P}、/{M}/{P}/{id}、/{M}/{P}/by-number/{number}。AB 对应 sup/v_ab。查询需 A 和创建人可见范围。 |
| /v1/ledgers/{ledger}/purchase/receipts/{number} | 服务 GET /sup/v_ab/by-number/{number} 返回原生行，与浏览器同路径不同结构。GET /sup/v_ab/sources 查 AA 候选，不能作已收货列表。 |
| 单据写入 | 两侧均注册 POST /sup/v_ab、PUT /sup/v_ab/{id}、POST /sup/v_ab/{id}/approve 等。审核需 C，反审核 D，浏览器还核对 check/uncheck 等正文动作。写入受业务条件约束，未实测。 |
| 权限管理 | [registerAccess](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/cmd/oit/httpapi/access.go) 将 roles、privileges 归 mup/mup_role，groups、members 归 mup/mup_user_group，grants 归 mup/mup_user。两侧注册 GET 和 POST /{action}，服务侧不注册 privileges 写入。服务按 E、管理员、创建人及转授权条件分流，浏览器还提供 users、conditions、限制和属性等管理读入口。不能把角色行当成本人有效权限集。 |
| 脚本 | 服务 GET/PUT /_admin/scripts/{kind}/{id} 需 scriptEditing、原生管理员或启用的 admin 编号，更新需 If-Match。浏览器 GET /_runtime/source 读已发布事件，GET /_admin/sources/{kind} 和 GET/PUT /_admin/sources/{kind}/{id} 属源码管理，浏览器更新在正文传 revision。不能从可读事件推导改源码资格。 |

[目录加载](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/internal/store/catalog.go) 启动时按 mup_priv_obj.obj_id 关联 mup_modu_obj 和 mup_modu，以启用单据定义解析对象。模块错配拒绝，重复对象加载失败。[权限检查](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/internal/store/access.go) 按当前操作员、角色动作和范围执行。不能用路由存在性授权。

## 外部依赖与关闭范围

| #25 目标 | 固定版本差异及影响 |
| --- | --- |
| OpenAPI、版本和权限映射 | 未找到随仓库交付的完整 OpenAPI 或逐操作权限清单，实测 /openapi.json、/api/v1/openapi.json 为 404。模型版本只约束浏览器表示。待 oit-go 发布可版本化的两侧清单，含动态对象、资源、动作和条件。逐操作比对变更，缺失、歧义或重叠不一致均关闭。P0 未做 P1 全量工具生成。 |
| 首次核验与长期签发 | [服务会话](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/cmd/oit/httpapi/session.go) 可复核账套和操作员，[浏览器会话](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/cmd/oit/httpapi/browser_session.go) 有资源标记。未见 Agent 绑定凭证签发。须由 oit-go 支持已核验绑定，独立服务按 Agent、账套、操作员隔离加密保管，不能缓存登录密码代替。 |
| 短令牌、权限集与续接 | 15 分钟签名令牌，cmd/oit/main.go 每次启动随机生成密钥。未见凭长期授权换短令牌并刷新完整权限集的入口。到期、重启或无法确认权限时暂停相关操作。待支持后重建工具清单并复核未决结果。 |
| 撤销、停用与转交 | 当次业务复查能拒绝失权操作。无长期授权撤销或按绑定失效接口。待 oit-go 支持独立撤销并验证已发短令牌失效、改密保留授权、停用或解绑仅影响相应账套、转交废止旧授权。ZAgent 管绑定与撤销，不能把进程重启当成单人撤销。 |
| 组织同步 | [管理员用户目录](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/internal/store/browser_system.go) GET /mup/mup_user/users 有 user_id、user_name、state、emp_id、unit_id。[资料映射](https://github.com/hansonyu183/oit-go/blob/0ee2d792d49c155eaf6ee5fc998ff091e0293fdf/internal/store/master.go) 在 masterData 和 app_dept_emp/A 下通过 /pdu/app_dept_emp/employees、departments 提供员工部门岗位、部门编号名称、父部门、公司、停用标记。待 OIT 明确无员工时归属和直属操作员或明确无上级，oit-go 提供统一查询。遵循 [#19](https://github.com/hansonyu183/zagent/issues/19)，仅主账套供组织，不能从部门或单位树推人事关系。 |

后续由 [#39](https://github.com/hansonyu183/zagent/issues/39) 验证身份和离线授权，[#43](https://github.com/hansonyu183/zagent/issues/43) 验证全量映射与按权加载。

## 复跑 #29 P0

在一次性、仅本机可达的 MySQL 5.7 实例创建空库 za35，使用 utf8mb4_unicode_ci。从获准的 KY 开发模板只取下列表的 SHOW CREATE TABLE，去掉自增起点，不复制数据、触发器和过程。此子集只覆盖查询用例，未做整库部署验收。

```text
app_para app_voucher_type ebs_vr_ctl ebs_vr_ref_set mup_user mup_user_para
mup_modu mup_modu_obj mup_priv_obj mup_priv_obj_limit mup_user_limit
mup_user_limit_val mup_user_role mup_role_priv rep_ds app_dict_def ebs_v
ebs_vr ebs_vr_item app_grid_fmt_def res edt_res ebs_vr_item_attr sup
```

在同一建样连接中将 @digest 设为该版 oit-go 的 cmd/oit/httpapi/testdata/voucher_workflow.sql 中 reader 合成摘要，然后执行 [sample.sql](../../tests/oit/sample.sql)。给服务和验收客户端仅授 za35 的 SELECT。配置文件放在仓库外，权限 0600。下例 DSN 占位符替换为临时连接参数。

```json
{"listen":"127.0.0.1:35319","ledgers":[{"id":"za35","driver":"mysql","schema":"za35",
"dsn":"<user>:<password>@tcp(127.0.0.1:35318)/za35","timeZone":"Asia/Shanghai",
"browserVouchers":true,"isolatedDrafts":true,"isolatedPosting":true}]}
```

浏览器单据注册要求上述隔离开关，测试只登录和读单。在固定版本 oit-go 根目录执行 `go build -o "$TMPDIR/oit35" ./cmd/oit`，用 `"$TMPDIR/oit35" -config "$ZA35_CONFIG"` 启动。将 ZA35_PASSWORD 设为cmd/oit/httpapi/browser_voucher_workflow_mysql_test.go 使用的合成登录口令，ZA35_MY_CNF 指向独立 mysql 客户端的绝对配置路径（[client] 下指定 host、port、user、password）。在 ZAgent 根目录执行以下命令，需 Python 3 和 mysql 在 PATH 中。

```sh
python3 -B -m unittest discover -s tests/oit -v
```

三项须全部通过。单页断言仅适用于本固定样本。验收后停止临时进程、关闭转发并销毁一次性数据和凭证。数据库连接只供验收，不进入业务服务或沙箱。
