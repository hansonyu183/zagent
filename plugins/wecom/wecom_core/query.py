"""只读查询：wecom_search 与 wecom_get_messages。

- 先限定授权范围（dataset/corpid/roomid 白名单），再过滤和分页
- 统一 AccessDenied 异常，由入口映射为同一 DENIED_TEXT
- 游标带 HMAC 签名，绑定 user_id、当前授权范围指纹与筛选条件；翻页复核权限与条件
"""
from __future__ import annotations

import base64
import hashlib
import hmac
import json
from typing import Optional

from .authz import (
    AccessDenied,
    entries_for_room,
    read_scope_entries,
    scope_fingerprint,
)
from .config import Settings
from .store import Store

MAX_PAGE_SIZE = 50
DEFAULT_PAGE_SIZE = 20
MAX_ANCHOR_CTX = 20
SENDER_GROUPS = {"selected", "other", "unknown"}


def _int_arg(args: dict, key: str, default: Optional[int] = None,
             lo: Optional[int] = None, hi: Optional[int] = None) -> Optional[int]:
    v = args.get(key, default)
    if v is None:
        return None
    if isinstance(v, bool) or not isinstance(v, int):
        raise AccessDenied()
    if (lo is not None and v < lo) or (hi is not None and v > hi):
        raise AccessDenied()
    return v


def _str_arg(args: dict, key: str) -> Optional[str]:
    v = args.get(key)
    if v is None:
        return None
    if not isinstance(v, str):
        raise AccessDenied()
    return v


def _sender_group_arg(args: dict) -> str | None:
    value = args.get("sender_group")
    if value is None:
        return None
    if not isinstance(value, str) or value not in SENDER_GROUPS:
        raise AccessDenied()
    return value


def _check_keys(args: dict, allowed: set[str]) -> None:
    if not isinstance(args, dict) or any(k not in allowed for k in args):
        raise AccessDenied()


def _scope_where(entries: list[tuple[str, str, list[str]]],
                 roomid: Optional[str] = None,
                 corpid: Optional[str] = None) -> tuple[str, list]:
    """构造白名单范围约束。显式指定的 roomid/corpid 越界直接抛 AccessDenied。"""
    if corpid is not None and not any(c == corpid for _, c, _ in entries):
        raise AccessDenied()
    if roomid is not None and not entries_for_room(entries, roomid):
        raise AccessDenied()

    branches, params = [], []
    for ds_id, c, rooms in entries:
        if corpid is not None and c != corpid:
            continue
        use_rooms = [r for r in rooms if r == roomid] if roomid is not None else rooms
        if not use_rooms:
            continue
        marks = ",".join("?" for _ in use_rooms)
        branches.append(f"(dataset_id=? AND corpid=? AND roomid IN ({marks}))")
        params.extend([ds_id, c, *use_rooms])
    if not branches:
        raise AccessDenied()
    return "(" + " OR ".join(branches) + ")", params


def _filter_hash(obj) -> str:
    raw = json.dumps(obj, ensure_ascii=False, sort_keys=True)
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def _encode_cursor(store: Store, payload: dict) -> str:
    canonical = json.dumps(payload, sort_keys=True, separators=(",", ":")).encode("utf-8")
    sig = hmac.new(store.cursor_secret(), canonical, hashlib.sha256).hexdigest()
    wrapped = json.dumps({"p": payload, "s": sig}, sort_keys=True).encode("utf-8")
    return base64.urlsafe_b64encode(wrapped).decode("ascii")


def _decode_cursor(store: Store, token: str, user_id: str, fp: str, fhash: str) -> dict:
    try:
        wrapped = json.loads(base64.urlsafe_b64decode(token.encode("ascii")))
        payload, sig = wrapped["p"], wrapped["s"]
        canonical = json.dumps(payload, sort_keys=True, separators=(",", ":")).encode("utf-8")
        expect = hmac.new(store.cursor_secret(), canonical, hashlib.sha256).hexdigest()
        if not hmac.compare_digest(sig, expect):
            raise AccessDenied()
        if payload.get("u") != user_id or payload.get("s") != fp or payload.get("f") != fhash:
            raise AccessDenied()
        if not isinstance(payload.get("t"), int) or not isinstance(payload.get("m"), str):
            raise AccessDenied()
        return payload
    except AccessDenied:
        raise
    except Exception:
        raise AccessDenied() from None


def _summary(payload_json: str, msgtype: str) -> str:
    try:
        data = json.loads(payload_json)
    except Exception:
        data = {}
    text = data.get("text", "")
    if not isinstance(text, str):
        text = json.dumps(text, ensure_ascii=False) if text else ""
    if text:
        return text[:80]
    return f"[{msgtype}]" if msgtype else ""


def search(user_id: str, args: dict, settings: Settings, store: Store) -> dict:
    _check_keys(args, {
        "keyword", "roomid", "corpid", "start", "end", "page_size", "cursor", "sender_group",
    })
    keyword = _str_arg(args, "keyword")
    roomid = _str_arg(args, "roomid")
    corpid = _str_arg(args, "corpid")
    sender_group = _sender_group_arg(args)
    start = _int_arg(args, "start", None, 0)
    end = _int_arg(args, "end", None, 0)
    page_size = _int_arg(args, "page_size", DEFAULT_PAGE_SIZE, 1, MAX_PAGE_SIZE)
    cursor_token = _str_arg(args, "cursor")

    entries = read_scope_entries(user_id, settings)
    where_scope, params = _scope_where(entries, roomid, corpid)
    fp = scope_fingerprint(entries)
    fhash = _filter_hash({
        "keyword": keyword, "roomid": roomid, "corpid": corpid, "start": start, "end": end,
        "sender_group": sender_group,
    })

    clauses, cparams = [where_scope], list(params)
    if keyword:
        clauses.append("payload LIKE ? ESCAPE '\\'")
        esc = keyword.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")
        cparams.append(f"%{esc}%")
    if start is not None:
        clauses.append("msgtime>=?")
        cparams.append(start)
    if end is not None:
        clauses.append("msgtime<=?")
        cparams.append(end)
    if sender_group is not None:
        clauses.append("sender_group=?")
        cparams.append(sender_group)

    if cursor_token:
        cur = _decode_cursor(store, cursor_token, user_id, fp, fhash)
        clauses.append("(msgtime>? OR (msgtime=? AND msgid>?))")
        cparams.extend([cur["t"], cur["t"], cur["m"]])

    sql = (
        "SELECT dataset_id, corpid, msgid, roomid, msgtime, msgtype, sender_group, payload "
        f"FROM records WHERE {' AND '.join(clauses)} "
        "ORDER BY msgtime ASC, msgid ASC LIMIT ?"
    )
    rows = store.query_records(sql, (*cparams, page_size + 1))
    has_more = len(rows) > page_size
    page_rows = rows[:page_size]
    next_cursor = None
    if has_more and page_rows:
        last = page_rows[-1]
        next_cursor = _encode_cursor(store, {
            "u": user_id, "s": fp, "f": fhash, "t": last["msgtime"], "m": last["msgid"],
        })
    return {
        "items": [
            {
                "dataset_id": r["dataset_id"],
                "corpid": r["corpid"],
                "roomid": r["roomid"],
                "msgid": r["msgid"],
                "msgtime": r["msgtime"],
                "sender_group": r["sender_group"],
                "summary": _summary(r["payload"], r["msgtype"]),
            }
            for r in page_rows
        ],
        "next_cursor": next_cursor,
    }


def get_messages(user_id: str, args: dict, settings: Settings, store: Store) -> dict:
    _check_keys(args, {
        "roomid", "anchor_msgid", "context_before", "context_after",
        "page_size", "cursor", "start", "end", "sender_group",
    })
    roomid = _str_arg(args, "roomid")
    sender_group = _sender_group_arg(args)
    if not roomid:
        raise AccessDenied()
    anchor = _str_arg(args, "anchor_msgid")
    before = _int_arg(args, "context_before", 2, 0, MAX_ANCHOR_CTX)
    after = _int_arg(args, "context_after", 2, 0, MAX_ANCHOR_CTX)
    page_size = _int_arg(args, "page_size", DEFAULT_PAGE_SIZE, 1, MAX_PAGE_SIZE)
    start = _int_arg(args, "start", None, 0)
    end = _int_arg(args, "end", None, 0)
    cursor_token = _str_arg(args, "cursor")

    entries = read_scope_entries(user_id, settings)
    where_scope, params = _scope_where(entries, roomid=roomid)
    fp = scope_fingerprint(entries)
    fhash = _filter_hash({
        "roomid": roomid, "anchor": anchor, "before": before, "after": after,
        "start": start, "end": end, "sender_group": sender_group,
    })

    clauses = [where_scope]
    cparams = list(params)
    if start is not None:
        clauses.append("msgtime>=?")
        cparams.append(start)
    if end is not None:
        clauses.append("msgtime<=?")
        cparams.append(end)
    if sender_group is not None:
        clauses.append("sender_group=?")
        cparams.append(sender_group)

    if cursor_token:
        cur = _decode_cursor(store, cursor_token, user_id, fp, fhash)
        clauses.append("(msgtime>? OR (msgtime=? AND msgid>?))")
        cparams.extend([cur["t"], cur["t"], cur["m"]])
        sql = (
            "SELECT dataset_id, corpid, msgid, roomid, msgtime, msgtype, sender_group, payload "
            f"FROM records WHERE {' AND '.join(clauses)} "
            "ORDER BY msgtime ASC, msgid ASC LIMIT ?"
        )
        rows = store.query_records(sql, (*cparams, page_size + 1))
        has_more = len(rows) > page_size
        page_rows = rows[:page_size]
    elif anchor:
        # 定位同一会话内的锚点消息（显式限定在本会话已授权记录内）
        anchor_rows = store.query_records(
            f"SELECT msgid, msgtime FROM records WHERE {' AND '.join(clauses)} "
            "AND msgid=? ORDER BY msgtime ASC, msgid ASC LIMIT 1",
            (*cparams, anchor),
        )
        if not anchor_rows:
            raise AccessDenied()  # 跨会话锚点/不存在锚点统一拒绝，不泄露目标信息
        a_t = anchor_rows[0]["msgtime"]
        forward_sql = (
            "SELECT dataset_id, corpid, msgid, roomid, msgtime, msgtype, sender_group, payload "
            f"FROM records WHERE {' AND '.join(clauses)} "
            "AND (msgtime>? OR (msgtime=? AND msgid>=?)) "
            "ORDER BY msgtime ASC, msgid ASC LIMIT ?"
        )
        forward = store.query_records(
            forward_sql,
            (*cparams, a_t, a_t, anchor, after + 1 + 1),  # after 条正文后 + 探测下一条
        )
        # 分离：窗口内最后一条用于判断是否还有更多
        take_after = min(after + 1, len(forward))
        has_more = len(forward) > after + 1
        forward_page = forward[: take_after]
        before_rows = store.query_records(
            f"SELECT dataset_id, corpid, msgid, roomid, msgtime, msgtype, sender_group, payload "
            f"FROM records WHERE {' AND '.join(clauses)} "
            "AND (msgtime<? OR (msgtime=? AND msgid<?)) "
            "ORDER BY msgtime DESC, msgid DESC LIMIT ?",
            (*cparams, a_t, a_t, anchor, before),
        )
        page_rows = list(reversed(before_rows)) + forward_page
    else:
        sql = (
            "SELECT dataset_id, corpid, msgid, roomid, msgtime, msgtype, sender_group, payload "
            f"FROM records WHERE {' AND '.join(clauses)} "
            "ORDER BY msgtime ASC, msgid ASC LIMIT ?"
        )
        rows = store.query_records(sql, (*cparams, page_size + 1))
        has_more = len(rows) > page_size
        page_rows = rows[:page_size]

    next_cursor = None
    if has_more and page_rows:
        last = page_rows[-1]
        next_cursor = _encode_cursor(store, {
            "u": user_id, "s": fp, "f": fhash, "t": last["msgtime"], "m": last["msgid"],
        })

    items = []
    for r in page_rows:
        try:
            payload = json.loads(r["payload"])
        except Exception:
            payload = {}
        # 只返回数据集配置的可见字段（授权摘要/正文受 visible_fields 约束）
        ds = settings.dataset(r["dataset_id"])
        visible = ds.visible_fields if ds else ("text",)
        items.append({
            "dataset_id": r["dataset_id"],
            "corpid": r["corpid"],
            "roomid": r["roomid"],
            "msgid": r["msgid"],
            "msgtime": r["msgtime"],
            "msgtype": r["msgtype"],
            "sender_group": r["sender_group"],
            "fields": {k: payload[k] for k in visible if k in payload},
        })
    return {"items": items, "next_cursor": next_cursor}
