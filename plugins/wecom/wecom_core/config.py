"""配置解析与校验。

配置仅来自管理员保存的插件配置（PluginConfig），工具入参不接受连接串、凭证或 SQL。
凭证通过 sdk.secrets 声明的 source_token 或 dataset.source.token_env 环境变量提供。
"""
from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Optional


@dataclass(frozen=True)
class Dataset:
    id: str
    corpid: str
    scopes: tuple[str, ...]
    start_cursor: str
    persist_body: bool
    persist_fields: tuple[str, ...]
    visible_fields: tuple[str, ...]
    base_url: str
    token_env: str
    timeout_seconds: float
    page_limit: int
    source_type: str = "http"
    library_path: str = ""
    secret_env: str = ""
    private_key_path: str = ""
    private_keys: tuple[tuple[str, str], ...] = ()
    cert_path: str = ""
    proxy: str = ""
    raw_error: Optional[str] = None  # 配置非法时的错误码（不含敏感内容）


@dataclass(frozen=True)
class Schedule:
    """可选近实时调度（#210）；缺省关闭，行为与按需触发完全一致。"""
    enabled: bool = False
    interval_seconds: int = 15
    max_backoff_seconds: int = 300


@dataclass(frozen=True)
class OutboundTarget:
    roomid: str
    secret_ref: str  # webhook 密钥引用（secrets 名称或环境变量名），URL 本体不入配置明文


@dataclass(frozen=True)
class Outbound:
    """群机器人 webhook 出站（#211）；缺省关闭。targets 必须是收录 scopes 的子集。"""
    enabled: bool = False
    auto_ack: bool = False
    targets: tuple[OutboundTarget, ...] = ()

    def target_for(self, roomid: str) -> Optional[OutboundTarget]:
        for t in self.targets:
            if t.roomid == roomid:
                return t
        return None


@dataclass
class Settings:
    datasets: list[Dataset] = field(default_factory=list)
    sync_grants: dict[str, list[str]] = field(default_factory=dict)
    read_grants: dict[str, list[dict]] = field(default_factory=dict)
    send_grants: dict[str, list[str]] = field(default_factory=dict)
    schedule: Schedule = field(default_factory=Schedule)
    outbound: Outbound = field(default_factory=Outbound)

    def dataset(self, dataset_id: str) -> Optional[Dataset]:
        for ds in self.datasets:
            if ds.id == dataset_id:
                return ds
        return None


def _str_list(value) -> tuple[str, ...]:
    if not isinstance(value, list):
        return ()
    return tuple(sorted({v for v in value if isinstance(v, str) and v}))


def parse_settings(raw: dict[str, Any]) -> Settings:
    raw = raw if isinstance(raw, dict) else {}
    datasets: list[Dataset] = []
    seen: set[str] = set()
    raw_datasets = raw.get("datasets")
    if isinstance(raw_datasets, list):
        for item in raw_datasets:
            if not isinstance(item, dict):
                continue
            ds_id = item.get("id")
            corpid = item.get("corpid")
            scopes = _str_list(item.get("scopes"))
            persist_body = item.get("persist_body") is True
            persist_fields = _str_list(item.get("persist_fields"))
            visible_fields = _str_list(item.get("visible_fields")) or ("text",)
            source = item.get("source") if isinstance(item.get("source"), dict) else {}
            source_type = source.get("type", "http")
            base_url = source.get("base_url") if isinstance(source.get("base_url"), str) else ""
            token_env = source.get("token_env") if isinstance(source.get("token_env"), str) else ""
            library_path = source.get("library_path") if isinstance(source.get("library_path"), str) else ""
            secret_env = source.get("secret_env") if isinstance(source.get("secret_env"), str) else ""
            if not secret_env and source_type == "sdk":
                secret_env = "WECOM_ARCHIVE_SECRET"
            private_key_path = (
                source.get("private_key_path")
                if isinstance(source.get("private_key_path"), str) else ""
            )
            raw_keys = source.get("private_keys")
            private_keys = ()
            if isinstance(raw_keys, dict):
                private_keys = tuple(sorted(
                    (str(k), v) for k, v in raw_keys.items()
                    if str(k) and isinstance(v, str) and v
                ))
            cert_path = source.get("cert_path") if isinstance(source.get("cert_path"), str) else ""
            proxy = source.get("proxy") if isinstance(source.get("proxy"), str) else ""
            timeout = source.get("timeout_seconds", 15)
            page_limit = item.get("page_limit", 100)
            error = None
            if not isinstance(ds_id, str) or not ds_id or ds_id in seen:
                error = "dataset_id_invalid"
            elif not isinstance(corpid, str) or not corpid:
                error = "corpid_missing"
            elif not scopes:
                error = "scopes_missing"  # 禁止默认全企业数据
            elif not persist_body or "text" not in persist_fields:
                error = "body_persistence_unconfirmed"  # 未获准保存正文则不接入
            elif not persist_fields:
                error = "persist_fields_missing"
            elif source_type not in ("http", "sdk"):
                error = "source_type_invalid"
            elif source_type == "http" and not base_url.startswith(("http://", "https://")):
                error = "source_url_missing"
            elif source_type == "sdk" and not library_path:
                error = "source_library_missing"
            elif source_type == "sdk" and not (private_keys or private_key_path):
                error = "private_key_missing"
            if not isinstance(timeout, (int, float)) or timeout <= 0 or timeout > 120:
                timeout = 15
            if not isinstance(page_limit, int) or page_limit < 1:
                page_limit = 100
            page_limit = min(page_limit, 1000)
            if ds_id and isinstance(ds_id, str) and ds_id not in seen:
                seen.add(ds_id)
                datasets.append(Dataset(
                    id=ds_id,
                    corpid=corpid if isinstance(corpid, str) else "",
                    scopes=scopes,
                    start_cursor=str(item.get("start_cursor", "")),
                    persist_body=persist_body,
                    persist_fields=persist_fields,
                    visible_fields=visible_fields,
                    base_url=base_url,
                    token_env=token_env,
                    timeout_seconds=float(timeout),
                    page_limit=page_limit,
                    source_type=source_type if isinstance(source_type, str) else "",
                    library_path=library_path,
                    secret_env=secret_env,
                    private_key_path=private_key_path,
                    private_keys=private_keys,
                    cert_path=cert_path,
                    proxy=proxy,
                    raw_error=error,
                ))

    sync_grants: dict[str, list[str]] = {}
    raw_sync = raw.get("sync_grants")
    if isinstance(raw_sync, dict):
        for uid, ds_ids in raw_sync.items():
            if isinstance(uid, str) and uid and isinstance(ds_ids, list):
                sync_grants[uid] = [d for d in ds_ids if isinstance(d, str)]

    read_grants: dict[str, list[dict]] = {}
    raw_read = raw.get("read_grants")
    if isinstance(raw_read, dict):
        for uid, grants in raw_read.items():
            if not isinstance(uid, str) or not uid or not isinstance(grants, list):
                continue
            cleaned = []
            for g in grants:
                if not isinstance(g, dict):
                    continue
                ds_id = g.get("dataset_id")
                corpid = g.get("corpid")
                rooms = g.get("rooms")
                rooms_valid = (
                    isinstance(rooms, list)
                    and all(isinstance(room, str) and room for room in rooms)
                )
                if (
                    isinstance(ds_id, str) and ds_id
                    and isinstance(corpid, str) and corpid and rooms_valid
                ):
                    cleaned.append({
                        "dataset_id": ds_id,
                        "corpid": corpid,
                        "rooms": list(_str_list(rooms)),
                    })
            read_grants[uid] = cleaned

    send_grants: dict[str, list[str]] = {}
    raw_send = raw.get("send_grants")
    if isinstance(raw_send, dict):
        for uid, rooms in raw_send.items():
            if isinstance(uid, str) and uid and isinstance(rooms, list):
                send_grants[uid] = list(_str_list(rooms))

    raw_schedule = raw.get("schedule") if isinstance(raw.get("schedule"), dict) else {}
    interval = raw_schedule.get("interval_seconds", 15)
    if isinstance(interval, bool) or not isinstance(interval, int) or interval < 5 or interval > 300:
        interval = 15
    max_backoff = raw_schedule.get("max_backoff_seconds", 300)
    if isinstance(max_backoff, bool) or not isinstance(max_backoff, int) or max_backoff < 15 or max_backoff > 3600:
        max_backoff = 300
    schedule = Schedule(
        enabled=raw_schedule.get("enabled") is True,
        interval_seconds=interval,
        max_backoff_seconds=max_backoff,
    )

    # 出站目标必须是已配置收录 scopes 的子集：未纳入收录范围的群不允许出站
    scoped_rooms = {room for ds in datasets for room in ds.scopes}
    raw_outbound = raw.get("outbound") if isinstance(raw.get("outbound"), dict) else {}
    targets: list[OutboundTarget] = []
    seen_rooms: set[str] = set()
    raw_targets = raw_outbound.get("targets")
    if isinstance(raw_targets, list):
        for item in raw_targets:
            if not isinstance(item, dict):
                continue
            roomid = item.get("roomid")
            secret_ref = item.get("secret_ref")
            if not isinstance(roomid, str) or not roomid or roomid in seen_rooms:
                continue
            if roomid not in scoped_rooms:
                continue
            if not isinstance(secret_ref, str) or not secret_ref:
                continue
            seen_rooms.add(roomid)
            targets.append(OutboundTarget(roomid=roomid, secret_ref=secret_ref))
    outbound = Outbound(
        enabled=raw_outbound.get("enabled") is True,
        auto_ack=raw_outbound.get("auto_ack") is True,
        targets=tuple(targets),
    )

    return Settings(datasets=datasets, sync_grants=sync_grants, read_grants=read_grants,
                    send_grants=send_grants, schedule=schedule, outbound=outbound)
