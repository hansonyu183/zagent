"""增量同步编排：分页拉取、范围过滤、批次事务提交、并发忙碌与停用处理。"""
from __future__ import annotations

import asyncio
import uuid
from typing import Optional

from .authz import sync_scope_key
from .config import Dataset
from .source import (
    HttpWeComSource,
    SourceAuthError,
    SourceCursorError,
    SourceFetchError,
)
from .store import Store

DECRYPT_ERRCODES = {
    "private_key_missing", "private_key_mismatch", "private_key_invalid",
    "private_key_not_found", "random_key_bad_base64", "source_decrypt_failed",
    "rsa_backend_unavailable",
}


def _source_auth_detail(code: str) -> tuple[str, str, str]:
    code = code or "source_auth_failed"
    if code == "source_ip_not_allowed":
        return (
            "source_auth", code,
            "当前调用来源 IP 不在会话存档可信 IP 白名单内；请管理员在后台更新可信 IP 后重试 wecom_sync",
        )
    if code == "source_service_inactive":
        return (
            "source_auth", code,
            "会话存档服务未开启或许可已过期；请管理员在后台核对许可状态后重试 wecom_sync",
        )
    return (
        "source_auth", code,
        "数据源授权失效已停止拉取；恢复授权后重试 wecom_sync",
    )


def _source_fetch_hint(code: str) -> str:
    if code in DECRYPT_ERRCODES:
        return "消息解密失败或私钥版本不匹配，失败批次未提交；核对公钥版本对应私钥后重试 wecom_sync"
    if code == "source_rate_limited":
        return "来源触发频率或批量限制，已提交批次保留；稍后重试 wecom_sync 可从断点续拉"
    return "拉取中断，已提交批次保留；重试 wecom_sync 可从断点续拉"


class SyncManager:
    def __init__(self):
        self.stopping = False
        self._locks: dict[str, asyncio.Lock] = {}
        self._guard = asyncio.Lock()

    def stop(self) -> None:
        self.stopping = True

    async def _lock_for(self, key: str) -> asyncio.Lock:
        async with self._guard:
            return self._locks.setdefault(key, asyncio.Lock())

    async def run(
        self,
        datasets: list[Dataset],
        store: Store,
        resolve_token,
        source_factory=None,
        trigger: str = "manual",
    ) -> list[dict]:
        results = []
        for ds in datasets:
            results.append(await self._run_one(ds, store, resolve_token(ds), source_factory, trigger))
        return results

    async def _run_one(self, ds: Dataset, store: Store, token: Optional[str],
                       source_factory, trigger: str = "manual") -> dict:
        scope_key = sync_scope_key(ds)
        base_out = {"dataset_id": ds.id}

        # 数据集配置未通过（如未确认正文落库授权）：停止该数据集接入，不拉取不写库
        if ds.raw_error:
            return {
                **base_out, "run_id": None, "status": "blocked",
                "inserted": 0, "updated": 0, "duplicate": 0,
                "failed_stage": "config", "error_code": ds.raw_error,
                "hint": "请管理员核对数据集授权范围、落库字段与正文保存授权配置",
            }

        lock = await self._lock_for(f"{ds.id}:{scope_key}")
        if lock.locked():
            return {
                **base_out, "run_id": None, "status": "busy",
                "inserted": 0, "updated": 0, "duplicate": 0,
                "failed_stage": None, "error_code": None,
                "hint": "同一范围已有同步任务运行中，请稍后通过 wecom_sync_status 查看",
            }

        async with lock:
            if self.stopping:
                return {
                    **base_out, "run_id": None, "status": "stopped",
                    "inserted": 0, "updated": 0, "duplicate": 0,
                    "failed_stage": "lifecycle", "error_code": "plugin_stopping",
                    "hint": "插件正在停用，重新启用后可再触发同步",
                }
            store.mark_interrupted_runs(ds.id, scope_key)
            run_id = uuid.uuid4().hex
            store.start_run(run_id, ds.id, scope_key, trigger)
            counts = {"inserted": 0, "updated": 0, "duplicate": 0}

            try:
                src = self._make_source(ds, token, source_factory)
            except SourceAuthError as exc:
                stage, code, hint = _source_auth_detail(getattr(exc, "code", ""))
                return self._fail(store, base_out, run_id, counts, stage, code, hint)
            except SourceCursorError as exc:
                return self._fail(
                    store, base_out, run_id, counts, "source_cursor",
                    getattr(exc, "code", None) or "cursor_unavailable",
                    "来源不再接受当前同步位置；请管理员核对起点与有效期，插件不会自动跳到最新",
                )
            except SourceFetchError as exc:
                code = getattr(exc, "code", None) or "source_fetch_failed"
                return self._fail(
                    store, base_out, run_id, counts, "source_fetch", code, _source_fetch_hint(code),
                )
            except Exception:
                return self._fail(store, base_out, run_id, counts, "source_fetch",
                                  "source_fetch_failed",
                                  "数据源初始化异常，未拉取未写库；核对来源配置后重试 wecom_sync")

            try:
                # 进度位置从持久化游标恢复；首次使用配置的 start_cursor，绝不默认拉全量
                cursor = store.get_cursor(ds.id, scope_key)
                if cursor is None:
                    cursor = ds.start_cursor

                while True:
                    if self.stopping:
                        store.finish_run(run_id, "interrupted", "lifecycle", "plugin_stopping",
                                         "插件停用导致中止；重新启用后重试 wecom_sync 可续拉")
                        return {**base_out, "run_id": run_id, **_run_summary(
                            "interrupted", counts, "lifecycle", "plugin_stopping",
                            "插件停用导致中止；重新启用后重试 wecom_sync 可续拉")}

                    try:
                        page = await asyncio.to_thread(
                            src.fetch_page, cursor, list(ds.scopes), ds.page_limit
                        )
                    except SourceAuthError as exc:
                        stage, code, hint = _source_auth_detail(getattr(exc, "code", ""))
                        return self._fail(store, base_out, run_id, counts, stage, code, hint)
                    except SourceCursorError as exc:
                        return self._fail(
                            store, base_out, run_id, counts, "source_cursor",
                            getattr(exc, "code", None) or "cursor_unavailable",
                            "来源不再接受当前同步位置；请管理员核对起点与有效期，插件不会自动跳到最新",
                        )
                    except SourceFetchError as exc:
                        code = getattr(exc, "code", None) or "source_fetch_failed"
                        return self._fail(store, base_out, run_id, counts, "source_fetch",
                                          code, _source_fetch_hint(code))

                    raw_items = page["items"]
                    # 先按配置范围过滤（企业、会话白名单），只把授权范围内的记录写入
                    scoped_items = [
                        m for m in raw_items
                        if isinstance(m, dict)
                        and str(m.get("roomid", "")) in ds.scopes
                        and (m.get("corpid") is None or str(m.get("corpid")) == ds.corpid)
                    ]
                    next_cursor = page["next_cursor"] or cursor
                    try:
                        store.commit_batch(ds, scope_key, run_id, scoped_items, next_cursor, counts)
                    except Exception:
                        return self._fail(store, base_out, run_id, counts, "persist",
                                          "persist_failed",
                                          "写库失败，失败批次未提交；恢复后重试 wecom_sync 将重拉当前批次")

                    has_more = page["has_more"]
                    if not has_more or next_cursor == cursor:
                        break
                    cursor = next_cursor

                status = "no_change" if counts["inserted"] == 0 and counts["updated"] == 0 else "succeeded"
                store.finish_run(run_id, status, None, None, None)
                return {**base_out, "run_id": run_id, **_run_summary(status, counts, None, None, None)}
            finally:
                close = getattr(src, "close", None)
                if callable(close):
                    try:
                        await asyncio.to_thread(close)
                    except Exception:
                        pass

    @staticmethod
    def _make_source(ds: Dataset, token: Optional[str], source_factory):
        if source_factory is not None:
            return source_factory(ds, token)
        if ds.source_type == "sdk":
            from .sdk_source import SdkWeComSource

            return SdkWeComSource(
                corpid=ds.corpid,
                secret=token or "",
                library_path=ds.library_path,
                private_keys=dict(ds.private_keys),
                private_key_path=ds.private_key_path,
                cert_path=ds.cert_path,
                timeout=ds.timeout_seconds,
                proxy=ds.proxy,
            )
        return HttpWeComSource(ds.base_url, token, ds.timeout_seconds)

    def _fail(self, store: Store, base_out: dict, run_id: str, counts: dict,
              stage: str, code: str, hint: str) -> dict:
        status = "partial" if (counts["inserted"] > 0 or counts["updated"] > 0) else "failed"
        store.finish_run(run_id, status, stage, code, hint)
        return {**base_out, "run_id": run_id, **_run_summary(status, counts, stage, code, hint)}


def _run_summary(status, counts, stage, code, hint) -> dict:
    return {
        "status": status,
        "inserted": counts["inserted"],
        "updated": counts["updated"],
        "duplicate": counts["duplicate"],
        "failed_stage": stage,
        "error_code": code,
        "hint": hint,
    }
