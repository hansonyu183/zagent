"""群机器人 webhook 出站（#211）：白名单、outbox 去重、合并应答、失败退避与脱敏。

webhook URL 含 key 属敏感凭证，仅经 secrets / 环境变量读取，不入库、不进日志。
结果不明（如超时）标 unknown，不自动重发，人工核实后处理。
"""
from __future__ import annotations

import asyncio
import json
import socket
import time
import urllib.error
import urllib.request
from typing import Optional

ACK_TEXT = "收到"
MAX_TEXT_BYTES = 1800  # 企微 text 上限约 2048 字节，留余量
MAX_ATTEMPTS = 5


class OutboundSender:
    def __init__(self, store_fn, settings_fn, secret_fn, http_post=None):
        self._store_fn = store_fn
        self._settings_fn = settings_fn
        self._secret_fn = secret_fn  # (secret_ref) -> Optional[str]
        self._http_post = http_post or _http_post
        self._task: Optional[asyncio.Task] = None
        self._stopping = False

    def start(self) -> None:
        if self._task is None:
            store = self._store_fn()
            if store is not None:
                store.recover_outbox()
            self._task = asyncio.create_task(self._loop())

    def stop(self) -> None:
        self._stopping = True
        if self._task is not None:
            self._task.cancel()
            self._task = None

    async def _loop(self) -> None:
        while not self._stopping:
            try:
                await self.flush()
            except asyncio.CancelledError:
                raise
            except Exception:
                pass  # 单轮异常不终止出站
            await asyncio.sleep(2)

    async def flush(self) -> None:
        settings = self._settings_fn()
        store = self._store_fn()
        if store is None or not settings.outbound.enabled:
            return
        now = int(time.time() * 1000)
        entries = store.due_outbox(now)
        if not entries:
            return
        # 自动应答按群合并为一条；业务消息（报价/回执等）逐条发送
        jobs: list[tuple[list[dict], str]] = []
        acks: dict[str, list[dict]] = {}
        for e in entries:
            if e["kind"] == "ack":
                acks.setdefault(e["roomid"], []).append(e)
        for roomid in sorted(acks):
            jobs.append((acks[roomid], ACK_TEXT))
        for e in entries:
            if e["kind"] != "ack":
                jobs.append(([e], e["body"]))
        for group, text in jobs:
            if self._stopping:
                return
            roomid = group[0]["roomid"]
            ids = [e["id"] for e in group]
            target = settings.outbound.target_for(roomid)
            if target is None:
                store.mark_outbox(ids, "failed", "target_not_configured")
                continue
            url = self._secret_fn(target.secret_ref)
            if not url:
                store.mark_outbox(ids, "failed", "webhook_secret_missing")
                continue
            # 发送中与 pending 区分；进程中断后只能恢复为 unknown，不能重放。
            store.mark_outbox(ids, "sending")
            outcome = await asyncio.to_thread(self._send, url, text)
            if outcome == "sent":
                store.mark_outbox(ids, "sent")
            elif outcome == "unknown":
                # 结果不明不自动重发（重发可能造成重复报价/回执）
                store.mark_outbox(ids, "unknown", "send_result_unknown")
            else:
                attempts = max(e["attempts"] for e in group) + 1
                if group[0]["kind"] != "ack" or attempts >= MAX_ATTEMPTS:
                    # 报价与回执失败直接转人工；只有自动应答允许退避重试。
                    store.mark_outbox(ids, "failed", outcome, attempts=attempts)
                else:
                    delay = min(5 * (2 ** attempts), settings.schedule.max_backoff_seconds)
                    store.mark_outbox(ids, "pending", outcome,
                                      next_retry_at=now + delay * 1000, attempts=attempts)

    def _send(self, url: str, text: str) -> str:
        payload = json.dumps(
            {"msgtype": "text", "text": {"content": text}}, ensure_ascii=False
        ).encode("utf-8")
        try:
            status, body = self._http_post(url, payload, 10)
        except Exception:
            return "unknown"
        if status is None:
            return "unknown"
        if status == -1:
            return "connect_failed"
        if status != 200:
            return f"http_{status}"
        try:
            errcode = json.loads(body).get("errcode", -1)
        except Exception:
            return "response_invalid"
        return "sent" if errcode == 0 else f"errcode_{errcode}"


def _http_post(url: str, payload: bytes, timeout: float) -> tuple[Optional[int], str]:
    """返回 (HTTP 状态, 响应体)；None 表示结果不明（超时），-1 表示明确连接失败。"""
    req = urllib.request.Request(
        url, data=payload, headers={"Content-Type": "application/json"}
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as exc:
        return exc.code, ""
    except urllib.error.URLError as exc:
        reason = getattr(exc, "reason", None)
        if isinstance(reason, (socket.timeout, TimeoutError)):
            return None, ""
        return -1, ""
    except (socket.timeout, TimeoutError):
        return None, ""
    except OSError:
        return -1, ""
