"""#221 真实浏览器点击审单页：确认当前版本、回读补录、页面状态更新。

全程 127.0.0.1 临时 Hub 与合成数据，结束时停止服务器和浏览器。
"""
from __future__ import annotations

import os
import site
import socket
import sys
import tempfile
import threading
import time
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

import httpx  # noqa: E402
import uvicorn  # noqa: E402
from playwright.sync_api import sync_playwright  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from order_hub import install  # noqa: E402

ITEMS = [{"product_id": "P1", "product": "合成商品", "unit": "桶",
          "quantity": 1, "unit_price": "10.000000"}]


def main():
    with tempfile.TemporaryDirectory(prefix="order-browser-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        app = install(hub, root / "order.sock")
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        config = uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error")
        server = uvicorn.Server(config)
        thread = threading.Thread(target=server.run, daemon=True)
        thread.start()
        try:
            deadline = time.monotonic() + 15
            while not server.started and time.monotonic() < deadline:
                time.sleep(0.05)
            assert server.started, "temporary hub did not start"
            base = f"http://127.0.0.1:{port}"
            owner = httpx.post(base + "/api/auth/register", json={
                "username": "clerk-browser", "password": "test-only-password",
            }).raise_for_status().json()
            token = owner["token"]
            uid = owner["user"]["user_id"]
            created = app.state.order_control.store.create(
                uid, "room-a", "msg-browser", "cust-a", ITEMS, "oit:synth", "合成",
            )
            with sync_playwright() as pw:
                browser = None
                executable = os.environ.get("ORDER_BROWSER_EXECUTABLE")
                if executable:
                    browser = pw.chromium.launch(headless=True, executable_path=executable)
                else:
                    for channel in ("msedge", "chrome"):
                        try:
                            browser = pw.chromium.launch(headless=True, channel=channel)
                            break
                        except Exception:
                            continue
                assert browser is not None, "system Edge/Chrome not found"
                try:
                    context = browser.new_context()
                    context.add_init_script(f"localStorage.setItem('qwenpaw_auth_token', '{token}')")
                    page = context.new_page()
                    diagnostics = []
                    page.on("console", lambda msg: diagnostics.append(f"console:{msg.type}:{msg.text}"))
                    page.on("pageerror", lambda err: diagnostics.append(f"pageerror:{err}"))
                    page.on("response", lambda res: diagnostics.append(f"{res.status} {res.url}"))
                    page.on("dialog", lambda dialog: dialog.accept())
                    page.goto(base + "/order/review")
                    try:
                        page.get_by_role("button", name="本人确认此版本（仅确认，未写 OIT）").wait_for(timeout=10000)
                    except Exception:
                        print("NOTICE:", page.locator("#notice").inner_text())
                        print("BODY:", page.locator("body").inner_text()[:1500])
                        print("DIAGNOSTICS:", diagnostics)
                        raise
                    page.get_by_role("button", name="本人确认此版本（仅确认，未写 OIT）").click()
                    page.locator("#notice").filter(has_text="已确认版本 1").wait_for(timeout=10000)
                    assert app.state.order_control.store.get(uid, created["draft_id"])["status"] == "approved"

                    page.locator("#status").select_option("approved")
                    page.get_by_placeholder("回读或核实得到的 OIT 单号").fill("SO-BROWSER-1")
                    page.get_by_placeholder("OIT 记录 id / 核实依据标识").fill("record-browser-1")
                    page.get_by_role("button", name="OIT 回读确证并记录单号（不发送回执）").click()
                    page.locator("#notice").filter(has_text="单号已记录").wait_for(timeout=10000)
                    detail = app.state.order_control.store.get(uid, created["draft_id"])
                    assert detail["status"] == "done" and detail["order_no"] == "SO-BROWSER-1"
                    assert detail["verification"] == "oit_readback"
                finally:
                    browser.close()
        finally:
            server.should_exit = True
            thread.join(timeout=10)
            assert not thread.is_alive(), "temporary hub did not stop"
    print("ORDER REVIEW BROWSER FLOW: PASS")


if __name__ == "__main__":
    main()
