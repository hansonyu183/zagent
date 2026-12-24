"""可选近实时调度（#210）：复用 SyncManager 全链路，配置热读、失败退避、停用即停。

- 每轮重新 parse_settings，管理员修改 enabled / interval 下一轮生效，无需重启插件
- 防重入复用 SyncManager 的 per-scope 锁：撞车返回 busy，跳过本轮不排队
- 瞬时失败指数退避并封顶；硬失败（授权/游标/配置）暂停该数据集，配置变更或手动同步成功后恢复
"""
from __future__ import annotations

import asyncio
import time
from typing import Optional

from .authz import sync_scope_key

HARD_STAGES = {"source_auth", "source_cursor", "config"}
OK_STATUSES = {"succeeded", "no_change"}


class Scheduler:
    def __init__(self, sync_manager, settings_fn, store_fn, resolve_token, on_run=None):
        self._sync = sync_manager
        self._settings_fn = settings_fn
        self._store_fn = store_fn
        self._resolve_token = resolve_token
        self._on_run = on_run  # async callback(ds, result)，供出站等下游联动
        self._task: Optional[asyncio.Task] = None
        self._stopping = False
        self._state: dict[str, dict] = {}

    def start(self) -> None:
        if self._task is None:
            self._task = asyncio.create_task(self._loop())

    def stop(self) -> None:
        self._stopping = True
        if self._task is not None:
            self._task.cancel()
            self._task = None

    def _ds_state(self, ds_id: str) -> dict:
        return self._state.setdefault(ds_id, {
            "last_run_id": None, "last_status": None,
            "consecutive_failures": 0, "paused": False, "next_run_at": 0,
            "config_key": None,
        })

    def snapshot(self, settings) -> dict:
        datasets = []
        for ds in settings.datasets:
            st = self._state.get(ds.id)
            datasets.append({
                "dataset_id": ds.id,
                "last_run_id": st["last_run_id"] if st else None,
                "last_status": st["last_status"] if st else None,
                "consecutive_failures": st["consecutive_failures"] if st else 0,
                "paused": st["paused"] if st else False,
                "next_run_at": st["next_run_at"] if st else None,
            })
        return {
            "enabled": settings.schedule.enabled,
            "interval_seconds": settings.schedule.interval_seconds,
            "datasets": datasets,
        }

    async def _loop(self) -> None:
        while not self._stopping:
            try:
                await self._tick()
            except asyncio.CancelledError:
                raise
            except Exception:
                pass  # 单轮异常不终止调度
            await asyncio.sleep(1)

    async def _tick(self) -> None:
        settings = self._settings_fn()
        store = self._store_fn()
        if not settings.schedule.enabled or store is None or self._sync.stopping:
            return
        now = int(time.time() * 1000)
        for ds in settings.datasets:
            if self._stopping or self._sync.stopping:
                return
            st = self._ds_state(ds.id)
            config_key = sync_scope_key(ds) + ":" + (ds.raw_error or "")
            if st["config_key"] != config_key:
                # 配置/范围变化：重新评估硬失败暂停并重置退避
                st["config_key"] = config_key
                st["paused"] = False
                st["consecutive_failures"] = 0
                st["next_run_at"] = 0
            if st["paused"]:
                # 管理员修复后手动 wecom_sync 成功即恢复调度
                latest = store.latest_run([ds.id])
                if latest and latest["trigger"] == "manual" and latest["status"] in OK_STATUSES:
                    st["paused"] = False
                    st["consecutive_failures"] = 0
                else:
                    continue
            if ds.raw_error:
                continue
            if now < st["next_run_at"]:
                continue
            result = (await self._sync.run(
                [ds], store, self._resolve_token, trigger="schedule"
            ))[0]
            st["last_run_id"] = result.get("run_id")
            st["last_status"] = result.get("status")
            status = result.get("status")
            if status in OK_STATUSES:
                st["consecutive_failures"] = 0
                st["next_run_at"] = now + settings.schedule.interval_seconds * 1000
            elif status in ("busy", "stopped"):
                # 与手动同步撞车或正在停用：跳过本轮，不排队、不计失败
                st["next_run_at"] = now + settings.schedule.interval_seconds * 1000
            else:
                st["consecutive_failures"] += 1
                if result.get("failed_stage") in HARD_STAGES or status == "blocked":
                    st["paused"] = True
                    st["next_run_at"] = 0
                else:
                    delay = min(
                        settings.schedule.interval_seconds * (2 ** st["consecutive_failures"]),
                        settings.schedule.max_backoff_seconds,
                    )
                    st["next_run_at"] = now + delay * 1000
            if self._on_run is not None:
                await self._on_run(ds, result)
