"""企微数据拉取来源客户端。

协议采用与官方 GetChatData 对齐的分页 JSON 契约（详见 README）：
  GET {base_url}/messages?cursor=...&limit=...&scope=... (Header: Authorization: Bearer ...)
  200: {"errcode": 0, "chatdata": [...], "next_cursor": "...", "has_more": true|false}
错误映射：401/403 或鉴权 errcode -> 授权失效；409 或游标错误码 -> 旧位置不可用；
其余网络/服务错误 -> 拉取失败（可从已提交位置重试）。错误信息绝不携带 URL 或凭证。
"""
from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request

AUTH_ERRCODES = {40001, 40014, 41001, 42001}
CURSOR_ERRCODES = {40901, 85001}


class SourceAuthError(Exception):
    def __init__(self, code: str = "source_auth_failed"):
        super().__init__(code)
        self.code = code


class SourceCursorError(Exception):
    def __init__(self, code: str = "cursor_unavailable"):
        super().__init__(code)
        self.code = code


class SourceFetchError(Exception):
    def __init__(self, code: str = "source_fetch_failed"):
        super().__init__(code)
        self.code = code


class HttpWeComSource:
    def __init__(self, base_url: str, token: str | None = None, timeout: float = 15.0):
        self.base_url = base_url.rstrip("/")
        self.token = token or ""
        self.timeout = timeout

    def fetch_page(self, cursor: str, scopes: list[str], limit: int) -> dict:
        params = [("cursor", cursor), ("limit", str(limit))]
        params.extend(("scope", s) for s in scopes)
        url = f"{self.base_url}/messages?{urllib.parse.urlencode(params)}"
        headers = {"Accept": "application/json"}
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"
        req = urllib.request.Request(url, headers=headers, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                body = resp.read().decode("utf-8")
        except urllib.error.HTTPError as exc:
            if exc.code in (401, 403):
                raise SourceAuthError() from None
            if exc.code == 409:
                raise SourceCursorError() from None
            raise SourceFetchError("source_http_error") from None
        except Exception:
            raise SourceFetchError("source_unreachable") from None

        try:
            data = json.loads(body)
        except Exception:
            raise SourceFetchError("source_bad_payload") from None
        if not isinstance(data, dict):
            raise SourceFetchError("source_bad_payload")
        errcode = data.get("errcode", 0)
        if errcode != 0:
            if errcode in AUTH_ERRCODES:
                raise SourceAuthError()
            if errcode in CURSOR_ERRCODES:
                raise SourceCursorError()
            raise SourceFetchError("source_errcode")
        items = data.get("chatdata")
        if not isinstance(items, list):
            raise SourceFetchError("source_bad_payload")
        next_cursor = data.get("next_cursor")
        if next_cursor is None and items:
            seqs = [m.get("seq") for m in items if isinstance(m, dict) and m.get("seq") is not None]
            next_cursor = str(max(seqs)) if seqs else cursor
        has_more = data.get("has_more")
        if has_more is None:
            has_more = len(items) >= limit
        return {
            "items": items,
            "next_cursor": "" if next_cursor is None else str(next_cursor),
            "has_more": bool(has_more),
        }
