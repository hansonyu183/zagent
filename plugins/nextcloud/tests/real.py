"""Installed plugin via two real Hub sessions and independent HTTPS clients."""
import hashlib
import json
import logging
import os
import re
import secrets
import ssl
import subprocess
from functools import partial
from io import StringIO
from pathlib import Path

import httpx
from native import native

from nextcloud_hub import install

root = Path.home()
url = os.environ["NC_URL"]
tls = ssl.create_default_context(cafile=str(root / "cert"))
password = os.environ.pop("OC_PASS")
capabilities = {"MKCOL_create", "PUT_create", "PUT_replace", "MOVE_create", "MOVE_replace"}


class Network(httpx.HTTPTransport):
    fault = None

    def handle_request(self, request):
        if self.fault == "revoked":
            return httpx.Response(403)
        if request.method in ("PUT", "MOVE") and self.fault == "race":
            ca.put(race, content=b"collaborator").raise_for_status()
        if self.fault == "offline" and request.method == "PUT":
            raise httpx.ConnectError("offline")
        response = super().handle_request(request)
        if request.method == "PUT" and self.fault in ("lost", "lost-revoked"):
            response.close()
            if self.fault == "lost-revoked":
                self.fault = "revoked"
            raise httpx.ReadError("lost")
        if self.fault == "missing" and request.method == "PROPFIND":
            try:
                return httpx.Response(
                    207, content=re.sub(b"<d:getetag>.*?</d:getetag>", b"", response.read())
                )
            finally:
                response.close()
        return response


def attach(app, hub, sock):
    return (
        install(
            hub,
            sock,
            url,
            outer=app,
            transport_factory=partial(Network, verify=tls),
            capabilities=capabilities,
        ),
        "nextcloud",
    )


def manage(user, action, **data):
    response = user.client.post(
        "/nextcloud/manage", headers=user.headers, json=dict(action=action, **data)
    )
    response.raise_for_status()
    assert password not in response.text
    return response.json()


logs = StringIO()
logging.getLogger("nextcloud.audit").addHandler(logging.StreamHandler(logs))
with native(root, Path(os.environ["PACKAGE"]), Path(os.environ["CONTRACTS"]), extension=attach) as (
    admin,
    a,
    b,
    model,
):

    def tool(user, action, **args):
        result = user.chat(
            model,
            "nextcloud_" + action,
            args,
            b.uid,
            session="console:" + user.uid if args.get("path") == "/团队 文件/文档.txt" else None,
        )
        assert password not in result
        result = json.loads(result)
        print(action, result.get("status"), result.get("reason"), flush=True)
        return result

    assert tool(a, "list", path="/")["status"] == "unbound"
    for user, account in [(a, "alice"), (b, "bob")]:
        assert manage(user, "bind", account=account, password=password)["account"] == account
        assert manage(user, "show") == {"service": url, "account": account, "pending": []}
        assert tool(user, "list", path="/")["entries"] == []

    def client(account):
        return httpx.Client(
            base_url=url + "/remote.php/dav/files/" + account + "/",
            auth=(account, password),
            verify=tls,
            trust_env=False,
        )

    with client("alice") as ca, client("bob") as cb:
        assert ca.request("MKCOL", "团队 文件").status_code == 201
        assert ca.put("团队 文件/文档.txt", content="合成").status_code == 201
        assert tool(a, "read", path="/团队 文件/文档.txt")["text"] == "合成"
        assert tool(a, "search", path="/", query="文档")["entries"][0]["size"] == 6
        assert tool(b, "search", path="/", query="文档")["entries"] == []
        assert tool(a, "mkdir", path="/成果")["status"] == "success"
        dest = "/成果/初稿.txt"
        create = {"path": dest, "text": "新版", "mode": "create"}
        assert tool(a, "write", **create)["status"] == "success"
        assert ca.get(dest).content == "新版".encode()
        change = dict(create, text="批准", mode="update")

        def pending_write(args):
            req = tool(a, "write", **args)
            assert req["status"] == "pending"
            assert req["action"] == "write" and req["mode"] == args["mode"]
            assert (
                req["source"] == "文本"
                and req["sha256"] == hashlib.sha256(args["text"].encode()).hexdigest()
            )
            assert req["target"] == dest and req["version"] == ca.get(dest).headers["etag"]
            assert req["impact"] == "覆盖文件"
            return req

        req = pending_write(change)
        assert manage(b, "approve", approval=req["approval"])["status"] == "denied"
        assert ca.get(dest).content == "新版".encode()
        manage(a, "approve", approval=req["approval"])
        assert tool(a, "write", **change, approval=req["approval"])["status"] == "success"
        assert ca.get(dest).content == "批准".encode()
        assert tool(a, "write", **change, approval=req["approval"])["status"] == "denied"
        req = pending_write(create)
        manage(a, "reject", approval=req["approval"])
        assert tool(a, "write", **create, approval=req["approval"])["status"] == "denied"
        req = pending_write(create)
        manage(a, "approve", approval=req["approval"])
        assert ca.put(dest, content=b"other").is_success
        new = tool(a, "write", **create, approval=req["approval"])
        assert new["conflict"] and new["version"] == ca.get(dest).headers["etag"]
        assert ca.get(dest).content == b"other"
        manage(a, "approve", approval=new["approval"])
        assert tool(a, "write", **create, approval=new["approval"])["status"] == "success"
        assert ca.put("binary", content=b"\xff\x00").is_success
        assert tool(a, "read", path="/binary", local="data.bin")["status"] == "success"
        assert tool(a, "read", path="/binary", local="../other")["status"] == "failed"
        assert (
            tool(a, "write", path="/copy", local="data.bin", mode="create")["status"] == "success"
        )
        assert ca.get("copy").content == b"\xff\x00"
        assert tool(a, "move", path="/copy", target="/成果/副本")["status"] == "success"
        assert ca.get("copy").status_code == 404
        for source, target in [("/成果/副本", dest), ("/binary", dest)]:
            args = {"path": source, "target": target}
            req = tool(a, "move", **args)
            assert req["status"] == "pending"
            assert (req["action"], req["source"], req["target"], req["impact"]) == (
                "move",
                source,
                target,
                "覆盖文件",
            )
            assert req["version"] == ca.get(target).headers["etag"]
            assert manage(b, "approve", approval=req["approval"])["status"] == "denied"
            manage(a, "reject", approval=req["approval"])
            assert (
                ca.get(source).content == b"\xff\x00"
                and ca.get(target).headers["etag"] == req["version"]
            )
            req = tool(a, "move", **args)
            manage(a, "approve", approval=req["approval"])
            assert tool(a, "move", **args, approval=req["approval"])["status"] == "success"
            assert ca.get(source).status_code == 404 and ca.get(target).content == b"\xff\x00"
        assert tool(a, "read", path="/../bob/private")["status"] == "failed"
        assert (
            tool(b, "write", path="/private-copy", local="data.bin", mode="create")["status"]
            == "failed"
        )
        assert ca.request("MKCOL", "分页").is_success
        for i in range(51):
            ca.put(f"分页/sample-{i}", content=b"x").raise_for_status()
        ca.put("sample-0", content=b"outside").raise_for_status()
        first = tool(a, "search", path="/分页", query="Sample")
        last = tool(a, "search", path="/分页", query="Sample", offset=first["offset"])
        assert {r["path"] for r in first["entries"] + last["entries"]} == {
            f"/分页/sample-{i}" for i in range(51)
        }
        for folder in ("src", "dst"):
            ca.request("MKCOL", folder).raise_for_status()
            ca.put(folder + "/test", content=folder.encode()).raise_for_status()
        move = {"path": "/src", "target": "/dst"}
        req = tool(a, "move", **move)
        assert ca.get("dst/test").content == b"dst"
        manage(a, "approve", approval=req["approval"])
        assert tool(a, "move", **move, approval=req["approval"])["status"] == "unsupported"
        assert ca.get("src/test").content == b"src" and ca.get("dst/test").content == b"dst"
        assert tool(a, "move", path="/src", target="/renamed")["status"] == "success"
        assert ca.get("src/test").status_code == 404 and ca.get("renamed/test").content == b"src"
        shared = "/团队 文件/文档.txt"
        for fault, status in [("lost", "success"), ("lost-revoked", "unknown")]:
            Network.fault = fault
            result = tool(a, "write", path="/" + fault, mode="create", text="payload")
            assert result["status"] == status
            assert ca.get(fault).content == b"payload"
        Network.fault = "missing"
        assert tool(a, "write", **change)["status"] == "unsupported"
        Network.fault = None
        capabilities.remove("PUT_create")
        assert tool(a, "write", path="/stop", mode="create", text="x")["status"] == "unsupported"
        assert ca.get("stop").status_code == 404
        capabilities.add("PUT_create")
        for operation, args, capability in [
            ("write", change, "PUT_replace"),
            ("move", {"path": "/lost", "target": dest}, "MOVE_replace"),
        ]:
            capabilities.remove(capability)
            key = tool(a, operation, **args)["approval"]
            manage(a, "approve", approval=key)
            assert tool(a, operation, **args, approval=key)["status"] == "unsupported"
            capabilities.add(capability)
        same = {"path": "/lost", "text": "payload", "mode": "update"}
        key = tool(a, "write", **same)["approval"]
        manage(a, "approve", approval=key)
        Network.fault = "offline"
        assert tool(a, "write", **same, approval=key)["status"] == "unknown"
        Network.fault = None
        for op, args in [
            ("write", {"path": "/race", "mode": "create", "text": "x"}),
            ("move", {"path": "/lost", "target": "/move-race"}),
            ("write", change),
            ("move", {"path": "/lost", "target": dest}),
        ]:
            race = args.get("target", args["path"])
            if race == dest:
                ca.put(dest, content=b"before").raise_for_status()
                key = tool(a, op, **args)["approval"]
                manage(a, "approve", approval=key)
                args["approval"] = key
            Network.fault = "race"
            result = tool(a, op, **args)
            Network.fault = None
            assert result["status"] == "pending" and result["conflict"]
            assert ca.get(race).content == b"collaborator"
            assert ca.get("lost").content == b"payload"
        assert cb.get(shared).status_code == 404
        assert tool(b, "read", path=shared)["status"] == "failed"

        def share(method, suffix="", **data):
            r = ca.request(
                method,
                url + "/ocs/v2.php/apps/files_sharing/api/v1/shares" + suffix,
                params={"format": "json"},
                headers={"OCS-APIRequest": "true"},
                data=data,
            )
            r.raise_for_status()
            return r.json()["ocs"]["data"]

        sid = "/" + share("POST", path="/团队 文件", shareType=0, shareWith="bob", permissions=1)["id"]
        assert cb.get(shared).content == "合成".encode()
        assert tool(b, "read", path=shared)["text"] == "合成"
        assert tool(b, "read", path=shared, local="shared.txt")["status"] == "success"
        assert tool(b, "list", path="/团队 文件")["entries"][0]["path"] == shared
        assert tool(b, "search", path="/团队 文件", query="文档")["entries"][0]["modified"]
        assert cb.put(shared, content=b"denied").status_code == 403
        update = {"path": shared, "mode": "update", "text": "denied"}
        req = tool(b, "write", **update)
        manage(b, "approve", approval=req["approval"])
        assert tool(b, "write", **update, approval=req["approval"])["status"] == "denied"
        assert ca.get(shared).content == "合成".encode()
        assert (
            tool(b, "write", path="/private", local="shared.txt", mode="create")["status"]
            == "success"
        )
        assert cb.get("private").content == "合成".encode() and ca.get("private").status_code == 404
        assert tool(a, "search", path="/", query="private")["entries"] == []
        share("PUT", sid, permissions=15)
        assert cb.put("团队 文件/native", content=b"ok").is_success
        assert tool(b, "write", path="/团队 文件/test", mode="create", text="ok")["status"] == "success"
        share("DELETE", sid)
        assert cb.get(shared).status_code == 404
        assert tool(b, "read", path=shared)["status"] == "failed"
        subprocess.run(
            [
                "docker",
                "exec",
                "-u",
                "www-data",
                "-e",
                "OC_PASS",
                os.environ["NC_LAB"],
                "php",
                "occ",
                "user:resetpassword",
                "--password-from-env",
                "bob",
            ],
            env={**os.environ, "OC_PASS": secrets.token_hex(24)},
            check=True,
        )
        assert tool(b, "list", path="/")["status"] == "denied"
        manage(b, "unbind")
        assert tool(b, "list", path="/")["status"] == "unbound"
        manage(b, "bind", account="alice", password=password)
        assert tool(b, "read", path=shared)["text"] == "合成"
        a.call("plugins/nextcloud/enabled", {"enabled": False})
        a.chat(model, "nextcloud_list", {"path": "/"}, a.uid)
        assert "oit_apis" in model.tools and not any(
            t.startswith("nextcloud_") for t in model.tools
        )
        audit = logs.getvalue()
        target_digest = hashlib.sha256(dest.encode()).hexdigest()[:16]
        assert f"action=approve target={target_digest} status=approved" in audit
        assert f"action=reject target={target_digest} status=denied" in audit
        assert all(value in audit for value in (a.uid, b.uid, "status=unknown", "status=denied"))
        assert all(
            value not in audit for value in ("团队", "合成", "Basic ", password, "collaborator", url)
        )
        print("PASS")
