# wecom 指定用户消息分类 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在完整收录授权消息的前提下，按指定企业微信 `userid` 为记录保存 `selected` / `other` / `unknown` 分类，并支持授权查询按分类筛选。

**Architecture:** 在数据集配置中解析 `sender_ids`，同步写库时根据消息的 `from` 计算一次分类并写入独立列；旧库通过非破坏 `ALTER TABLE` 迁移为 `unknown`。查询层增加可选分类条件和结果字段，分类进入分页条件指纹，既有权限范围与游标范围不变。

**Tech Stack:** Python 3.11、SQLite WAL、QwenPaw Plugin SDK 1.0.0、标准库 `unittest`、现有 `PluginTestHost` 端到端测试。

## Global Constraints

- 所有人的授权消息都继续收录；不得按 `sender_ids` 过滤或删除消息。
- `sender_group` 只取 `selected`、`other`、`unknown`；旧记录只能为 `unknown`，不回填。
- 旧消息重放、内容更新和名单变化不得改写既有分类。
- 不要求持久化 `from`，不扩大 `persist_fields` / `visible_fields`。
- 不改 `sync_scope_key`，不重置游标，不改变角色授权边界。
- 不引入第三方依赖，不修改 PR #203 分支，不纳入 #210 / #211。
- 测试只使用合成数据；真实环境结果单独报告，不以模拟结果替代。

---

### Task 1: 配置解析与非破坏持久化分类

**Files:**
- Modify: `plugins/wecom/wecom_core/config.py`
- Modify: `plugins/wecom/wecom_core/store.py`
- Create: `plugins/wecom/tests/unit_sender_group.py`

**Interfaces:**
- Consumes: 现有 `Dataset`、`parse_settings(raw: dict)`、`Store.commit_batch(...)`。
- Produces: `Dataset.sender_ids: tuple[str, ...]`；`records.sender_group TEXT NOT NULL DEFAULT 'unknown'`；非法名单错误码 `sender_ids_invalid`。

- [ ] **Step 1: 写配置、迁移和分类保持的失败测试**

创建 `tests/unit_sender_group.py`，使用 `unittest` 和临时 SQLite，至少包含以下断言：

```python
import json
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from wecom_core.config import parse_settings
from wecom_core.store import Store


def raw_dataset(sender_ids=None):
    ds = {
        "id": "ds-1", "corpid": "corp-1", "scopes": ["room-1"],
        "persist_body": True, "persist_fields": ["text"],
        "source": {"base_url": "http://127.0.0.1:18080"},
    }
    if sender_ids is not None:
        ds["sender_ids"] = sender_ids
    return ds


def message(msgid="m-1", sender="user-1", version="v1"):
    return {
        "msgid": msgid, "roomid": "room-1", "corpid": "corp-1",
        "msgtime": 1700000000000, "msgtype": "text", "seq": 1,
        "version": version, "from": sender, "text": {"content": "SYNTH"},
    }


class SenderGroupTests(unittest.TestCase):
    def test_parse_sender_ids(self):
        parsed = parse_settings({"datasets": [raw_dataset(["user-2", "user-1", "user-2"])]})
        self.assertEqual(parsed.datasets[0].sender_ids, ("user-1", "user-2"))
        for invalid in ("user-1", [""], ["user-1", 2], [False]):
            ds = parse_settings({"datasets": [raw_dataset(invalid)]}).datasets[0]
            self.assertEqual(ds.raw_error, "sender_ids_invalid")

    def test_insert_groups_and_preserve_history(self):
        with tempfile.TemporaryDirectory() as tmp:
            db = str(Path(tmp) / "wecom.db")
            store = Store(db)
            ds = parse_settings({"datasets": [raw_dataset(["user-1"])]}).datasets[0]
            counts = {"inserted": 0, "updated": 0, "duplicate": 0}
            store.start_run("run-1", ds.id, "scope")
            store.commit_batch(ds, "scope", "run-1", [
                message("m-selected", "user-1"),
                message("m-other", "user-2"),
                message("m-missing", ""),
            ], "1", counts)
            rows = {r["msgid"]: r for r in store.query_records(
                "SELECT msgid, sender_group, payload FROM records", ())}
            self.assertEqual(rows["m-selected"]["sender_group"], "selected")
            self.assertEqual(rows["m-other"]["sender_group"], "other")
            self.assertEqual(rows["m-missing"]["sender_group"], "other")
            self.assertNotIn("from", json.loads(rows["m-selected"]["payload"]))

            changed = parse_settings({"datasets": [raw_dataset(["user-2"])]}).datasets[0]
            store.start_run("run-2", changed.id, "scope")
            store.commit_batch(changed, "scope", "run-2", [
                message("m-selected", "user-1", "v2"),
                message("m-other", "user-2", "v2"),
            ], "2", counts)
            rows = {r["msgid"]: r["sender_group"] for r in store.query_records(
                "SELECT msgid, sender_group FROM records", ())}
            self.assertEqual(rows["m-selected"], "selected")
            self.assertEqual(rows["m-other"], "other")
            store.close()

    def test_legacy_rows_migrate_to_unknown(self):
        with tempfile.TemporaryDirectory() as tmp:
            db = str(Path(tmp) / "wecom.db")
            conn = sqlite3.connect(db)
            conn.execute("""CREATE TABLE records (
                dataset_id TEXT NOT NULL, corpid TEXT NOT NULL, msgid TEXT NOT NULL,
                seq INTEGER, roomid TEXT NOT NULL, msgtime INTEGER NOT NULL,
                msgtype TEXT NOT NULL, source_version TEXT NOT NULL,
                payload TEXT NOT NULL, updated_at INTEGER NOT NULL,
                PRIMARY KEY (dataset_id, corpid, msgid))""")
            conn.execute("INSERT INTO records VALUES (?,?,?,?,?,?,?,?,?,?)", (
                "ds-1", "corp-1", "m-old", 1, "room-1", 1, "text", "v1", "{}", 1))
            conn.commit()
            conn.close()
            store = Store(db)
            row = store.query_records("SELECT sender_group FROM records WHERE msgid='m-old'", ())[0]
            self.assertEqual(row["sender_group"], "unknown")
            store.close()


if __name__ == "__main__":
    unittest.main()
```

- [ ] **Step 2: 运行测试并确认失败**

Run: `PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sender_group.py`
Expected: FAIL，原因是 `Dataset` 没有 `sender_ids`，且数据库没有 `sender_group`。

- [ ] **Step 3: 实现严格名单解析**

在 `Dataset` 的默认值字段区增加：

```python
sender_ids: tuple[str, ...] = ()
```

在 `config.py` 增加：

```python
def _sender_ids(value) -> tuple[str, ...] | None:
    if value is None:
        return ()
    if not isinstance(value, list):
        return None
    if any(not isinstance(v, str) or not v.strip() for v in value):
        return None
    return tuple(sorted({v.strip() for v in value}))
```

在数据集解析中调用并校验：

```python
sender_ids = _sender_ids(item.get("sender_ids"))
# 在既有 scopes 校验之后加入：
elif sender_ids is None:
    error = "sender_ids_invalid"
```

构造 `Dataset` 时传入 `sender_ids=sender_ids or ()`。不得把 `sender_ids` 加入 `sync_scope_key`。

- [ ] **Step 4: 实现迁移、插入分类和历史保持**

在 `SCHEMA` 的 `records` 定义中加入：

```sql
sender_group TEXT NOT NULL DEFAULT 'unknown',
```

`Store.__init__` 执行 `SCHEMA` 后、提交前加入旧表迁移：

```python
columns = {
    row["name"] for row in self._conn.execute("PRAGMA table_info(records)").fetchall()
}
if "sender_group" not in columns:
    self._conn.execute(
        "ALTER TABLE records ADD COLUMN sender_group TEXT NOT NULL DEFAULT 'unknown'"
    )
self._conn.commit()
```

在 `commit_batch` 的插入分支计算：

```python
sender = rec.get("from")
sender_group = (
    "selected" if isinstance(sender, str) and sender in ds.sender_ids else "other"
)
```

将 `sender_group` 加入 `INSERT INTO records` 的列和值；既有 `UPDATE records` 不得修改该列。不要把它写入 `payload`。

- [ ] **Step 5: 运行聚焦测试**

Run: `PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sender_group.py`
Expected: `OK`，3 个测试方法全部通过。

- [ ] **Step 6: 提交 Task 1**

```bash
git add plugins/wecom/wecom_core/config.py plugins/wecom/wecom_core/store.py plugins/wecom/tests/unit_sender_group.py
git commit -m "Add persistent sender groups to wecom (#212)"
```

---

### Task 2: 搜索、上下文和工具 schema 的分类筛选

**Files:**
- Modify: `plugins/wecom/wecom_core/query.py`
- Modify: `plugins/wecom/main.py`
- Modify: `plugins/wecom/tests/unit_sender_group.py`

**Interfaces:**
- Consumes: Task 1 的 `records.sender_group` 与 `Dataset.sender_ids`。
- Produces: 两个查询工具的可选 `sender_group: str` 参数及结果消息元数据 `sender_group: str`。

- [ ] **Step 1: 添加查询和游标失败测试**

在 `unit_sender_group.py` 增加一个带 `read_grants` 的 `Settings`，向同一 room 写入 2 条 selected、1 条 other、1 条 unknown 记录，然后直接调用公开查询函数：

```python
from wecom_core.authz import AccessDenied
from wecom_core.query import get_messages, search

selected = search("reader", {"sender_group": "selected"}, settings, store)
self.assertEqual([i["sender_group"] for i in selected["items"]], ["selected", "selected"])
other = search("reader", {"sender_group": "other"}, settings, store)
self.assertTrue(all(i["sender_group"] == "other" for i in other["items"]))
unknown = search("reader", {"sender_group": "unknown"}, settings, store)
self.assertTrue(all(i["sender_group"] == "unknown" for i in unknown["items"]))
all_rows = search("reader", {}, settings, store)
self.assertEqual(len(all_rows["items"]), 4)

page = search("reader", {"sender_group": "selected", "page_size": 1}, settings, store)
self.assertIsNotNone(page["next_cursor"])
with self.assertRaises(AccessDenied):
    search("reader", {
        "sender_group": "other", "page_size": 1, "cursor": page["next_cursor"]
    }, settings, store)

with self.assertRaises(AccessDenied):
    search("reader", {"sender_group": "invalid"}, settings, store)
```

为 `get_messages` 断言分类条件同时约束普通分页、锚点与前后文；不属于该分类的锚点必须抛 `AccessDenied`。

- [ ] **Step 2: 运行查询测试并确认失败**

Run: `PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sender_group.py`
Expected: FAIL，原因是查询参数被拒绝且结果没有 `sender_group`。

- [ ] **Step 3: 实现查询分类条件**

在 `query.py` 增加：

```python
SENDER_GROUPS = {"selected", "other", "unknown"}


def _sender_group_arg(args: dict) -> str | None:
    value = args.get("sender_group")
    if value is None:
        return None
    if not isinstance(value, str) or value not in SENDER_GROUPS:
        raise AccessDenied()
    return value
```

在 `search` 和 `get_messages` 的参数白名单中加入 `sender_group`，解析后：

```python
if sender_group is not None:
    clauses.append("sender_group=?")
    cparams.append(sender_group)
```

把 `sender_group` 加入两个函数的 `_filter_hash` 输入、所有 `records` SELECT 列和返回消息字典。`get_messages` 的锚点查询复用同一组 `clauses`，从而同时约束锚点和前后文。

- [ ] **Step 4: 更新宿主工具 schema**

在 `main.py` 的 `wecom_search` 与 `wecom_get_messages` `properties` 中加入：

```python
"sender_group": {"type": "string", "enum": ["selected", "other", "unknown"]},
```

同步更新两个工具描述，明确省略分类参数仍返回全部有权读取的记录。

- [ ] **Step 5: 运行聚焦测试**

Run: `PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sender_group.py`
Expected: `OK`，配置、迁移、入库、三类查询、上下文和游标隔离全部通过。

- [ ] **Step 6: 提交 Task 2**

```bash
git add plugins/wecom/wecom_core/query.py plugins/wecom/main.py plugins/wecom/tests/unit_sender_group.py
git commit -m "Add sender group filtering to wecom queries (#212)"
```

---

### Task 3: 宿主端到端验收、版本与文档

**Files:**
- Modify: `plugins/wecom/tests/e2e.py`
- Modify: `plugins/wecom/tests/live_wecom.py`
- Modify: `plugins/wecom/tests/unit_sdk_source.py`
- Modify: `plugins/wecom/plugin.json`
- Modify: `plugins/wecom/README.md`

**Interfaces:**
- Consumes: Task 1–2 的完整配置、持久化与查询契约。
- Produces: 插件 `0.3.0`、公开宿主入口分类验收证据和配置／迁移文档。

- [ ] **Step 1: 扩展真实宿主公开入口测试**

在 `scenario_search_and_context` 的 `ds-c1` 配置中设置：

```python
make_ds(
    "ds-c1", "corp-1", ["room-1", "room-2"], mock.base_url("s1"),
    sender_ids=["sender-user-1"], persist_fields=["text"],
)
```

把 `m-103` 的发送人改为 `sender-user-2`，然后断言：

```python
selected = data_of(await call(host, "wecom_search", {
    "sender_group": "selected", "page_size": 50,
}, "reader-all"))
assert len(selected["items"]) == 6
assert all(i["sender_group"] == "selected" for i in selected["items"])

others = data_of(await call(host, "wecom_search", {
    "sender_group": "other", "page_size": 50,
}, "reader-all"))
assert len(others["items"]) == 4
assert all(i["sender_group"] == "other" for i in others["items"])

unknown = data_of(await call(host, "wecom_search", {
    "sender_group": "unknown", "page_size": 50,
}, "reader-all"))
assert unknown["items"] == []
```

使用 selected 查询第一页的游标改查 other，断言统一拒绝；使用 `sender_group="selected"` 和锚点 `m-103` 读取上下文，断言统一拒绝；以 `m-102` 为锚点时只返回 selected 前后文。独立只读回读确认 `payload` 不含 `from`。

在 Testing 1 新建 `s4 = mock.state("s4")`，并增加使用 `s4` 来源且 `sender_ids="not-a-list"` 的数据集，断言同步结果为：

```python
assert blocked["status"] == "blocked"
assert blocked["error_code"] == "sender_ids_invalid"
assert s4.requests == []
```

- [ ] **Step 2: 先运行端到端确认新增断言能发现回归**

Run: `PYTHONUTF8=1 python -B plugins/wecom/tests/e2e.py`
Expected: 若 Task 1–2 已正确完成则全部通过；若失败，按具体断言修复实现，不修改预期来掩盖问题。

- [ ] **Step 3: 更新版本与文档**

将 `plugin.json`、`README.md`、`tests/e2e.py`、`tests/live_wecom.py`、`tests/unit_sdk_source.py` 的插件版本统一为 `0.3.0`。

README 增加：

```json
{
  "sender_ids": ["zhangsan", "lisi"]
}
```

并明确：全部消息仍收录；`selected` / `other` / `unknown` 的含义；分类首次入库固定；历史迁移为 `unknown`；名单变化不重置游标；两个查询工具的可选 `sender_group` 条件；无需持久化 `from`；非法名单返回 `sender_ids_invalid`。

- [ ] **Step 4: 运行完整模拟层与 SDK 回归**

Run:

```bash
PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sender_group.py
PYTHONUTF8=1 python -B plugins/wecom/tests/unit_sdk_source.py
PYTHONUTF8=1 python -B plugins/wecom/tests/e2e.py
```

Expected: 三个命令均 exit 0；聚焦测试 `OK`，SDK 测试 `result: PASS`，E2E 输出 `ALL 5 SCENARIO GROUPS PASSED`。证据只含合成标识、计数与布尔结果。

- [ ] **Step 5: 检查发布包和改动范围**

Run:

```bash
python plugins/wecom/build.py
git diff --check
git status --short
```

Expected: 构建成功；仅 #212 相关文件发生变化；发布包不含测试、凭证、数据库或真实消息。

- [ ] **Step 6: 提交最终改动**

```bash
git add plugins/wecom docs/superpowers/specs/2026-12-23-wecom-sender-classification-design.md docs/superpowers/plans/2026-12-23-wecom-sender-classification.md
git commit -m "Document and verify wecom sender classification (#212)"
```

真实环境复验作为独立后续执行并记录到 #212；未执行时必须明确写「未执行」，不得声称真实环境通过。
