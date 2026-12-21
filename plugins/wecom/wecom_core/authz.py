"""调用者身份与授权判定。

- 身份只取宿主可信上下文 ToolContext.identity.user_id；参数中的任何身份字段一律拒绝
- 同步权（sync_grants）与阅读权（read_grants）完全独立，互不推导
- 所有拒绝返回同一报文常量 DENIED_TEXT，不泄露目标是否存在、条数或内容
"""
from __future__ import annotations

import hashlib
import json
from typing import Optional

from .config import Dataset, Settings

DENIED_TEXT = json.dumps({"error": "access_denied"}, ensure_ascii=False)


class AccessDenied(Exception):
    pass


def caller_id(identity) -> str:
    uid = getattr(identity, "user_id", None) if identity is not None else None
    if not isinstance(uid, str) or not uid.strip():
        raise AccessDenied()
    return uid


def sync_dataset_ids(user_id: str, settings: Settings) -> list[str]:
    granted = set(settings.sync_grants.get(user_id, []))
    return [ds.id for ds in settings.datasets if ds.id in granted]


def check_sync_target(user_id: str, dataset_id: Optional[str], settings: Settings) -> list[Dataset]:
    allowed_ids = sync_dataset_ids(user_id, settings)
    if not settings.sync_grants.get(user_id):
        raise AccessDenied()
    if dataset_id is not None:
        if dataset_id not in allowed_ids:
            raise AccessDenied()  # 未授权或未配置的数据集不区分
        ds = settings.dataset(dataset_id)
        return [ds] if ds else []
    return [ds for ds in settings.datasets if ds.id in allowed_ids]


def sync_scope_key(ds: Dataset) -> str:
    """进度按来源（数据集+企业）与授权范围隔离；范围变更产生新键，不误用旧进度。"""
    canonical = json.dumps(
        [ds.id, ds.corpid, list(ds.scopes)], ensure_ascii=False, sort_keys=True
    )
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()[:32]


def read_scope_entries(user_id: str, settings: Settings) -> list[tuple[str, str, list[str]]]:
    """返回 [(dataset_id, corpid, 允许房间列表)]，并与数据集配置范围取交集。

    rooms 为空数组表示该 (dataset, corpid) 下数据集已配置 scopes 内的全部会话，
    绝不超出数据集配置范围。
    """
    raw_grants = settings.read_grants.get(user_id)
    if not raw_grants:
        raise AccessDenied()
    entries: list[tuple[str, str, list[str]]] = []
    for g in raw_grants:
        ds = settings.dataset(g["dataset_id"])
        if ds is None or ds.corpid != g["corpid"]:
            continue
        rooms = list(ds.scopes) if not g["rooms"] else [r for r in g["rooms"] if r in ds.scopes]
        if rooms:
            entries.append((ds.id, ds.corpid, rooms))
    if not entries:
        raise AccessDenied()
    return entries


def scope_fingerprint(entries: list[tuple[str, str, list[str]]]) -> str:
    canonical = json.dumps(sorted((d, c, sorted(r)) for d, c, r in entries), sort_keys=True)
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def entries_for_room(
    entries: list[tuple[str, str, list[str]]], roomid: str
) -> list[tuple[str, str]]:
    pairs = {(d, c) for d, c, rooms in entries if roomid in rooms}
    return sorted(pairs)
