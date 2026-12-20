"""Install the personal package into a disposable platform inventory."""

import os
from pathlib import Path

from qwenpaw.hub.capabilities import package
from qwenpaw.hub.database import connect_hub_database
from qwenpaw.hub.resource_plugins import add_plugin


def publish(root, source=None):
    source = source or Path(os.environ["OIT_PACKAGE"]) / "oit"
    key = "plugin/" + source.name
    with connect_hub_database(root / "control.db") as db:
        if not db.execute("SELECT 1 FROM hub_resources WHERE key=?", (key,)).fetchone():
            add_plugin(db, key, package(source))


def admin_urls(client, headers=None):
    base = "/api/hub/admin/resources"
    rows = client.get(base, headers=headers).raise_for_status().json()
    row = next(r for r in rows if r["key"] == "plugin/oit")
    assert row["admin_page"]
    path = f"{base}/{row['id']}/admin"
    query = f"?revision={row['revision']}"
    return path + query, path + "/page" + query
