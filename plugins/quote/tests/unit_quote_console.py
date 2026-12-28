"""真实 Hub 控制台确认路由：登录本人显式请求才可审价。"""
from __future__ import annotations

import os
import site
import sys
import tempfile
from pathlib import Path

SOURCE = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (SOURCE / "src", SOURCE):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
sys.path.insert(0, str(PLUGIN_DIR))
sys.path.insert(0, str(PLUGIN_DIR.parent.parent / "packages"))

from fastapi.testclient import TestClient  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from quote_hub import install  # noqa: E402

ITEMS = [{"product": "合成商品", "unit": "桶", "unit_price": "10.00"}]


def main():
    with tempfile.TemporaryDirectory(prefix="quote-console-unit-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        app = install(hub, root / "quote.sock")
        with TestClient(app, client=("127.0.0.1", 1234)) as client:
            assert client.post("/quote/tool", json={}).status_code == 403
            owner = client.post("/api/auth/register", json={
                "username": "clerk-synth", "password": "test-only-password",
            }).raise_for_status().json()
            headers = {"Authorization": "Bearer " + owner["token"]}
            uid = owner["user"]["user_id"]
            created = app.state.quote_control.store.create(
                uid, "room-a", "cust-a", "msg-console", ITEMS,
                "oit:synthetic", "合成报价", "2026-12-25",
            )
            body = {
                "draft_id": created["draft_id"], "revision": created["revision"],
                "content_hash": created["content_hash"], "confirmed": True,
            }
            assert client.post("/quote/console/confirm", json=body).status_code == 401
            assert client.post(
                "/quote/console/confirm", json=body,
                headers={"Authorization": "Bearer invalid"},
            ).status_code == 401
            assert client.post(
                "/quote/console/confirm", json=dict(body, revision=2), headers=headers,
            ).status_code == 409
            response = client.post("/quote/console/confirm", json=body, headers=headers)
            assert response.status_code == 200 and response.json()["status"] == "approved"
            assert response.json()["confirmed_by"] == uid
            print("QUOTE CONSOLE CONFIRMATION: PASS")


if __name__ == "__main__":
    main()
