"""真实 Hub 管理通道：中心配置仅管理员可写，秘密不回显。"""
from __future__ import annotations

import json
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
sys.path.insert(0, str(PLUGIN_DIR.parent))
sys.path.insert(0, str(PLUGIN_DIR.parent.parent / "packages"))

from fastapi.testclient import TestClient  # noqa: E402
from qwenpaw.hub.capabilities import package  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from qwenpaw.hub.database import connect_hub_database  # noqa: E402
from qwenpaw.hub.resource_plugins import add_plugin  # noqa: E402
from wecom_hub import install  # noqa: E402


def main():
    with tempfile.TemporaryDirectory(prefix="wecom-hub-admin-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        app = install(hub, root / "wecom.sock")
        with TestClient(app, client=("127.0.0.1", 1234)) as client:
            # 真实路由必须进入桥接鉴权；延迟注解缺失时会在这里错误返回 422。
            assert client.post("/wecom/tool", json={}).status_code == 403
            owner = client.post("/api/auth/register", json={
                "username": "owner-synth", "password": "test-only-password",
            }).raise_for_status().json()
            headers = {"Authorization": "Bearer " + owner["token"]}
            with connect_hub_database(root / "hub" / "control.db") as db:
                add_plugin(db, "plugin/wecom", package(PLUGIN_DIR))
            rows = client.get("/api/hub/admin/resources", headers=headers).raise_for_status().json()
            resource = next(row for row in rows if row["key"] == "plugin/wecom")
            assert resource["admin_page"]
            url = f"/api/hub/admin/resources/{resource['id']}/admin?revision={resource['revision']}"
            config = {
                "datasets": [], "sync_grants": {"hub-a": ["ds-synth"]},
                "read_grants": {}, "send_grants": {"hub-sender": ["room-a"]},
                "schedule": {"enabled": False},
                "outbound": {"enabled": False, "targets": []},
                "outbound_secrets": {"WH_A": "http://127.0.0.1/synthetic-webhook"},
                "source_token": "synthetic-secret",
            }
            saved = client.post(url, headers=headers, json={
                "action": "configure", "config": config,
            }).raise_for_status().json()
            assert saved["configured"] is False
            assert "synthetic-secret" not in json.dumps(saved)
            assert "synthetic-webhook" not in json.dumps(saved)
            overview = client.get(url, headers=headers).raise_for_status().json()
            assert overview["config"]["sync_grants"] == config["sync_grants"]
            assert overview["config"]["send_grants"] == config["send_grants"]
            assert "source_token" not in overview["config"]
            assert "outbound_secrets" not in overview["config"]
            client.post(url, headers=headers, json={"action": "configure", "config": {
                "datasets": [], "sync_grants": {}, "read_grants": {},
            }}).raise_for_status()
            assert app.state.wecom_control.raw["outbound_secrets"] == config["outbound_secrets"]
            assert client.post(url, json={"action": "configure", "config": {}}).status_code in {401, 403}
            assert client.post(url, headers=headers, json={
                "action": "configure", "config": {"unknown": True},
            }).status_code == 400
        print("HUB ADMIN CHANNEL: PASS")


if __name__ == "__main__":
    main()
