"""Run against a trusted oit-go checkout at #242 or later with #235 history."""

import json
import os
import subprocess
import sys
from pathlib import Path


consumer = Path(__file__).resolve().parents[2] / "cmd/oit-tools/contracts.py"
base = "4181f3b963088252f5335a558aba689286772676"
report = json.loads(subprocess.check_output([sys.executable, "-I", consumer, "--report", base]))
rows = report["operations"]
pairs = report["capabilities"]
assert report["revision"] == subprocess.check_output(
    ["git", "-C", os.environ["OIT_RELEASE_REPO"], "rev-parse", "HEAD"], text=True).strip()
assert [row["operationId"] for row in rows.values() if row["mapping"] == "tool"] == ["service.sup.v_ab.by-number"]
assert set(sum(report["unmapped"].values(), [])) == {k for k, v in rows.items() if v["mapping"] == "unmapped"}

role = pairs["access.roles.add"]
assert role["service"].endswith("/roles/add") and role["browser"].endswith("/roles/create")
assert role["differentRules"] == ["checks", "requires"]
assert "POST /api/v1/mup/mup_role/roles/{action}" in report["templateOverlaps"]
assert all(not rows[role[s]]["overlap"] for s in ("service", "browser"))
assert "GET /api/v1/mup/mup_role/roles" in report["pathOverlaps"]
for group in ("access.", "source."):
    for key, pair in pairs.items():
        if key.startswith(group):
            for side in ("service", "browser"):
                if side in pair:
                    assert pair[side] in report["unmapped"]["onlineOnly"]
script = pairs["source.ds.save"]
assert script["differentRules"] == []
assert "If-Match" in rows[script["service"]]["requiredHeaders"]
assert rows[script["browser"]]["permissions"]["storage"]["table"] == "rep_ds_source"
assert "runtime.source" in pairs and "service" not in pairs["runtime.source"]
delta = report["diff"]["operations"]
assert role["browser"] in delta["added"]
assert "browser POST /api/v1/mup/mup_role/roles/{action}" in delta["removed"]
assert delta["changed"][pairs["sup.v_ab.by-number"]["service"]]["permissions"] is None
assert "X-OIT-Client" in rows["service GET /api/v1/_session"]["requiredHeaders"]
print(report["revision"], report["version"], len(rows), "operations")
