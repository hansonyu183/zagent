"""Install the personal package into a disposable platform inventory."""

import os
from pathlib import Path

from qwenpaw.hub.capabilities import package
from qwenpaw.hub.database import connect_hub_database
from qwenpaw.hub.resource_plugins import add_plugin


def publish(root):
    source = Path(os.environ["OIT_PACKAGE"]) / "oit"
    with connect_hub_database(root / "control.db") as db:
        if not db.execute("SELECT 1 FROM hub_resources WHERE key='plugin/oit'").fetchone():
            add_plugin(db, "plugin/oit", package(source))


def endpoint(client, headers=None, *, page=False):
    base = "/api/hub/admin/resources"
    rows = client.get(base, headers=headers).raise_for_status().json()
    row = next(r for r in rows if r["key"] == "plugin/oit")
    assert row["admin_page"]
    path = "/page" if page else ""
    return f"{base}/{row['id']}/admin{path}?revision={row['revision']}"
