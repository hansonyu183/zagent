"""Synthetic release changes for TestContractSync, never run in the source repo."""

import copy
import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path


root = Path(sys.argv[1])
contracts = root / "contracts"
contracts.mkdir()


def git(*args):
    subprocess.run(["git", "-C", root, "-c", "user.name=fixture", "-c", "user.email=test@invalid",
                    "-c", "commit.gpgsign=false", *args], check=True)


def source(name):
    return json.loads(subprocess.check_output(
        ["git", "-C", os.environ["OIT_RELEASE_REPO"], "show", "HEAD:contracts/" + name]
    ))


manifest = source("manifest.json")
surfaces = {s: source(s + ".openapi.json") for s in ("browser", "service")}


def publish(tag):
    index, docs = copy.deepcopy((manifest, surfaces))
    del index["sha256"], index["version"]
    for doc in docs.values():
        del doc["info"]["version"]
    service = docs["service"]["paths"]
    path = service["/api/v1/sup/v_ab/by-number/{number}"]
    read = path["get"]
    if tag == "compatible":
        docs["browser"]["info"]["description"] += " (fixture)"
    elif tag == "missing-aa":
        next(t for t in index["onlineTools"] if t["tool"] == "sup.v_ab.source")["allPermissions"].pop(0)
    elif tag == "wrong-read":
        next(t for t in index["onlineTools"] if t["tool"] == "sup.v_ab.list")["operationPermission"] = "get"
    elif tag in ("ambiguous-payable", "wrong-init"):
        entry = next(t for t in index["onlineTools"] if t["tool"] == "rep_ds.ds_012.query")
        if tag == "ambiguous-payable":
            index["onlineTools"].append(entry)
        else:
            entry["permissionOperation"] = entry["pageOperation"]
    elif tag == "browser-model":
        index["browserModelVersion"] = "wrong"
    elif tag == "scope":
        index["scope"] = "unknown"
    elif tag == "duplicate":
        index["tools"] *= 2
    elif tag == "ambiguous":
        service["/api/v1/_session"]["get"]["operationId"] = read["operationId"]
    elif tag == "unmapped":
        read["x-mapping"] = "unmapped"
    elif tag == "extra-tool":
        docs["browser"]["paths"]["/api/v1/sup/v_ab/by-number/{number}"]["get"]["x-mapping"] = "tool"
    elif tag == "lost-overlap":
        del read["x-overlap"]
    elif tag == "online-scope":
        read.setdefault("x-online-permissions", {})["creatorFilter"] = "AA"
    elif tag == "wrong-action":
        index["tools"][0]["action"] = "write"
    elif tag == "response":
        del read["responses"]["200"]
    elif tag == "optional-amount":
        docs["service"]["components"]["schemas"]["Receipt"]["required"].remove("nativeAmount")
    elif tag == "parameter":
        read["parameters"][0]["in"] = "query"
    elif tag == "method":
        path["post"] = path.pop("get")
    data = json.dumps([index, docs], sort_keys=True, separators=(",", ":")).encode()
    index["version"] = "0" * 64 if tag == "bad-version" else hashlib.sha256(data).hexdigest()
    index["sha256"] = {}
    for side, doc in docs.items():
        doc["info"]["version"] = index["version"]
        name = side + ".openapi.json"
        raw = json.dumps(doc).encode()
        index["sha256"][name] = hashlib.sha256(raw).hexdigest()
        (contracts / name).write_bytes(raw + (b" " if side == "browser" and tag == "bad-digest" else b""))
    (contracts / "manifest.json").write_text(json.dumps(index))
    git("add", "contracts")
    git("commit", "-qm", tag)
    git("tag", tag)


git("init", "-q")
for change in ("compatible", *sys.argv[2:], "restored"):
    publish(change)
