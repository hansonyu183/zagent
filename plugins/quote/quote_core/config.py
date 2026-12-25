"""报价插件配置：企微群 roomid → OIT 客户映射（仅管理员配置，#215）。

未配置映射的群不允许创建报价草稿（转人工）。映射不猜测、不默认。
"""
from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Optional


@dataclass(frozen=True)
class RoomCustomer:
    roomid: str
    customer_id: str


@dataclass
class Settings:
    room_customers: tuple[RoomCustomer, ...] = ()

    def customer_for_room(self, roomid: str) -> Optional[str]:
        for m in self.room_customers:
            if m.roomid == roomid:
                return m.customer_id
        return None


def parse_settings(raw: dict[str, Any]) -> Settings:
    raw = raw if isinstance(raw, dict) else {}
    mappings: list[RoomCustomer] = []
    seen: set[str] = set()
    items = raw.get("room_customers")
    if isinstance(items, list):
        for item in items:
            if not isinstance(item, dict):
                continue
            roomid = item.get("roomid")
            customer_id = item.get("customer_id")
            if not isinstance(roomid, str) or not roomid or roomid in seen:
                continue
            if not isinstance(customer_id, str) or not customer_id:
                continue
            seen.add(roomid)
            mappings.append(RoomCustomer(roomid=roomid, customer_id=customer_id))
    return Settings(room_customers=tuple(mappings))
