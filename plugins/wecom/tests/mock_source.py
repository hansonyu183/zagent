"""可控的模拟企微来源 HTTP 服务（仅合成数据，纯标准库）。

游标语义：游标为分页序号字符串。空串或 "0" 从第 0 页开始；"k" 从第 k 页开始。
当 k == len(pages) 时返回空页与 has_more=False（已追平来源，不报错）；
当游标不在合法序号集合中或被显式列入 rejected_cursors 时返回 HTTP 409（模拟旧位置不可用）。
"""
from __future__ import annotations

import json
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class SourceState:
    def __init__(self, expected_token: str | None = None):
        self.pages: list[dict] = []
        self.expected_token = expected_token
        self.auth_revoked = False
        self.rejected_cursors: set[str] = set()
        self.http_failures: dict[int, int] = {}  # page_index -> HTTP status
        self.auth_revoke_at_index: set[int] = set()
        self.hold_cursors: set[str] = set()
        self.hold_event: threading.Event | None = None
        self.requests: list[dict] = []


class MockWeComServer:
    def __init__(self):
        self.sources: dict[str, SourceState] = {"default": SourceState()}
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):  # 静默，不输出 URL/参数
                return

            def do_GET(self):
                parsed = urllib.parse.urlparse(self.path)
                if not parsed.path.endswith("/messages"):
                    self._send(404, {"errcode": 40404})
                    return
                prefix = parsed.path[: -len("/messages")].strip("/") or "default"
                state = outer.sources.get(prefix)
                if state is None:
                    self._send(404, {"errcode": 40404})
                    return

                query = urllib.parse.parse_qs(parsed.query)
                cursor = query.get("cursor", [""])[0]
                limit = int(query.get("limit", ["100"])[0])
                scopes = query.get("scope", [])
                state.requests.append({"cursor": cursor, "limit": limit, "scopes": scopes})

                if cursor in state.hold_cursors and state.hold_event is not None:
                    state.hold_event.wait(timeout=10)

                auth = self.headers.get("Authorization", "")
                if state.auth_revoked:
                    self._send(401, {"errcode": 40001})
                    return
                if state.expected_token is not None and auth != f"Bearer {state.expected_token}":
                    self._send(401, {"errcode": 40001})
                    return
                if cursor in state.rejected_cursors:
                    self._send(409, {"errcode": 40901})
                    return

                idx = 0 if cursor == "" else (int(cursor) if cursor.lstrip("-").isdigit() else -1)
                if idx < 0 or idx > len(state.pages):
                    self._send(409, {"errcode": 40901})
                    return
                if idx in state.auth_revoke_at_index:
                    self._send(401, {"errcode": 40001})
                    return
                if idx in state.http_failures:
                    self._send(state.http_failures[idx], {"errcode": -1})
                    return
                if idx == len(state.pages):
                    self._send(200, {
                        "errcode": 0, "chatdata": [], "next_cursor": str(idx), "has_more": False,
                    })
                    return

                page = state.pages[idx]
                items = page["items"]
                has_more = page.get("has_more")
                if has_more is None:
                    has_more = idx < len(state.pages) - 1
                next_cursor = page.get("next_cursor", str(idx + 1))
                self._send(200, {
                    "errcode": 0,
                    "chatdata": items,
                    "next_cursor": next_cursor,
                    "has_more": has_more,
                })

            def _send(self, code: int, body: dict):
                payload = json.dumps(body).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

        self._httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._httpd.daemon_threads = True
        self._thread: threading.Thread | None = None

    @property
    def url(self) -> str:
        host, port = self._httpd.server_address[:2]
        return f"http://{host}:{port}"

    def base_url(self, source_key: str = "default") -> str:
        return f"{self.url}/{source_key}"

    def state(self, source_key: str = "default") -> SourceState:
        if source_key not in self.sources:
            self.sources[source_key] = SourceState()
        return self.sources[source_key]

    def start(self) -> None:
        self._thread = threading.Thread(target=self._httpd.serve_forever, daemon=True)
        self._thread.start()

    def stop(self) -> None:
        self._httpd.shutdown()
        self._httpd.server_close()
        if self._thread is not None:
            self._thread.join(timeout=5)
            self._thread = None
