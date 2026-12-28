"""#221 真实 Hub 登录路由与本人审单页（合成数据）。"""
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
from order_hub import install  # noqa: E402

ITEMS = [{"product_id": "P1", "product": "合成商品", "unit": "桶",
          "quantity": 1, "unit_price": "10.000000"}]


def main():
    with tempfile.TemporaryDirectory(prefix="order-console-unit-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        app = install(hub, root / "order.sock")
        with TestClient(app, client=("127.0.0.1", 1234)) as client:
            page = client.get("/order/review")
            assert page.status_code == 200
            assert "qwenpaw_auth_token" in page.text
            assert "/order/console/confirm" in page.text
            assert "/order/console/mark-written" in page.text
            assert client.post("/order/tool", json={}).status_code == 403
            assert client.get("/order/console/list").status_code == 401

            owner = client.post("/api/auth/register", json={
                "username": "clerk-synth", "password": "test-only-password",
            }).raise_for_status().json()
            headers = {"Authorization": "Bearer " + owner["token"]}
            uid = owner["user"]["user_id"]
            created = app.state.order_control.store.create(
                uid, "room-a", "msg-console", "cust-a", ITEMS, "oit:synth", "合成",
            )
            body = {"draft_id": created["draft_id"], "revision": created["revision"],
                    "content_hash": created["content_hash"], "confirmed": True}
            assert client.post("/order/console/confirm", json=body).status_code == 401
            assert client.post("/order/console/confirm", json=dict(body, revision=2),
                               headers=headers).status_code == 409
            confirmed = client.post("/order/console/confirm", json=body, headers=headers)
            assert confirmed.status_code == 200 and confirmed.json()["status"] == "approved"
            assert confirmed.json()["confirmed_by"] == uid

            listed = client.get("/order/console/list?status=approved", headers=headers)
            assert listed.status_code == 200 and len(listed.json()["drafts"]) == 1
            fetched = client.get(f"/order/console/get?draft_id={created['draft_id']}", headers=headers)
            assert fetched.status_code == 200 and fetched.json()["draft"]["confirmed_by"] == uid
            assert client.get(f"/order/console/get?draft_id={created['draft_id']}").status_code == 401

            write = {"draft_id": created["draft_id"], "revision": created["revision"],
                     "content_hash": created["content_hash"], "order_no": "SO-SYNTH-1",
                     "verification": "oit_readback", "record_id": "oit-record-synth-1"}
            assert client.post("/order/console/mark-written", json=write).status_code == 401
            done = client.post("/order/console/mark-written", json=write, headers=headers)
            assert done.status_code == 200 and done.json()["status"] == "done"
            assert done.json()["verified_by"] == uid
            print("ORDER CONSOLE REVIEW PAGE: PASS")


if __name__ == "__main__":
    main()
