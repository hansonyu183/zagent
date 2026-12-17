"""Consume immutable Git blobs only. Registration alone never enables a tool."""

import hashlib
import json
import os
import re
import subprocess
import sys
from collections import Counter


def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate contract key")
    return obj


def require(ok, detail="incompatible OIT contract"):
    if not ok:
        raise ValueError(detail)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def online(side, method, path, op, tool, headers):
    name = op["operationId"].split(".", 1)[1]
    policy = op["x-online-permissions"]
    for field in ("checks", "sources"):
        values = policy[field]
        require(isinstance(values, list) and values and all(isinstance(v, str) and v.strip() for v in values))
    if op["operationId"] == tool["operationId"]:
        require({k: v for k, v in policy.items() if k != "sources"} == {
            "action": tool["action"], "allVouchers": [tool["voucher"]], "creatorFilter": tool["voucher"],
            "objectSource": "app_voucher_type.obj_id", "checks": ["activeOperator", "objectLimit", "creatorScope"],
        }, "incompatible AB reader permissions")
        return name  # endpoint verifies the fixed reader's security and headers.
    require(op["security"] == [{"bearer": []}])
    require("X-OIT-Ledger" in headers and ("X-OIT-Client" if side == "service" else "X-OIT-Model-Version") in headers)
    if method != "get":
        require("X-CSRF-Token" in headers)
    if name.startswith("source."):
        kind = policy["kind"]
        storage = policy["storage"]
        require(name.split(".")[1] == kind and kind in path.split("/"))
        require(storage["table"] and storage["idColumn"] and storage["maxLength"] > 0)
        require("scriptEditing" in policy["requires"])
        if side == "service" and method == "put":
            require("If-Match" in headers)
    elif name.startswith("access."):
        require(path.startswith("/api/v1/mup/" + policy["object"] + "/"))
        if method == "post":
            # Compare the published action, not the spelling of the HTTP path.
            resource, verb = name.rsplit(".", 1)
            require(path.endswith("/" + verb))
            action = policy["operation"]
            if side == "service":
                require(action == verb)
            name = resource + "." + action
    return name


def inventory(index, docs, tool, report):
    mappings = {index["identityOperation"]: "identity", tool["operationId"]: "tool"}
    rows, pairs, routes, operations = {}, {}, {}, {}
    profiles = Counter()
    for side, doc in docs.items():
        other = docs["browser" if side == "service" else "service"]["paths"]
        registered = {}
        for path, methods in doc["paths"].items():
            for method, op in methods.items():
                route = side + " " + method.upper() + " " + path
                pattern = op.get("x-registered-pattern", path)
                parts = pattern.split("/")
                require(len(parts) == len(path.split("/")) and all(
                    a == b or re.fullmatch(r"\{[^{}]+\}", a) for a, b in zip(parts, path.split("/"))))
                key = method.upper() + " " + pattern
                profile = op["x-registration"]
                require(registered.setdefault(key, profile) == profile)
                overlap = method in other.get(path, {})
                require(op.get("x-overlap", False) is overlap, route + ": x-overlap")
                if side == "browser" and path != "/healthz":
                    models = [p["schema"]["enum"] for p in op["parameters"]
                              if p["in"] == "header" and p["name"] == "X-OIT-Model-Version"]
                    require(models == [[index["browserModelVersion"]]])
                name = op.get("operationId")
                if "operationId" in op:
                    require(name.startswith(side + ".") and name not in operations, route + ": ambiguous operationId")
                    operations[name] = side, method, path, op
                mapping = op["x-mapping"]
                require(mapping == mappings.get(name, "unmapped"), route + ": x-mapping")
                require(method.islower())
                headers = sorted(p["name"] for p in op.get("parameters", [])
                                 if p["in"] == "header" and p.get("required") is True)
                if "x-online-permissions" in op:
                    capability = online(side, method, path, op, tool, headers)
                    pair = pairs.setdefault(capability, {})
                    require(side not in pair, route + ": ambiguous capability")
                    pair[side] = route
                else:
                    require(not name or name in mappings, route + ": missing online permissions")
                if report is not None:
                    rows[route] = dict(operationId=name, registration=profile, pattern=pattern,
                                       mapping=mapping, overlap=overlap, requiredHeaders=headers,
                                       permissions=op.get("x-online-permissions"),
                                       digest=digest(json.dumps(op, sort_keys=True).encode()))
        routes[side] = set(registered)
        profiles.update(registered.values())
    require(index["profiles"] == profiles)
    require(index["registrations"] == {s: len(r) for s, r in routes.items()})
    shared = routes["service"] & routes["browser"]
    require(index["exactOverlaps"] == len(shared))
    # The initial identity-ab-v1 release predates the online extension.
    require(not pairs or "x-online-permissions" in operations[tool["operationId"]][3])
    if report is None:
        return operations
    for pair in pairs.values():
        if len(pair) == 2:
            a, b = (rows[r]["permissions"] for r in pair.values())
            pair["differentRules"] = sorted(k for k in (a.keys() | b.keys()) - {"sources"} if a.get(k) != b.get(k))
    missing = {"registrationOnly": [], "onlineOnly": []}
    for route, row in rows.items():
        if row["mapping"] == "unmapped":
            missing["onlineOnly" if row["permissions"] else "registrationOnly"].append(route)
    report.update(index, operations=rows, capabilities=pairs, unmapped=missing, templateOverlaps=sorted(shared),
                  pathOverlaps=sorted(k.split(" ", 1)[1] for k, row in rows.items()
                                      if k.startswith("service ") and row["overlap"]))
    return operations


def verify(index, docs, report):
    version = index.pop("version")
    require(type(index["formatVersion"]) is int and index["formatVersion"] == 1 and index["scope"] == "identity-ab-v1")
    require(index["browserModelVersion"] and index["identityOperation"] == "service.identity")
    for doc in docs.values():
        require(doc["openapi"] == "3.0.3" and doc["info"].pop("version") == version)
    require(version == digest(json.dumps([index, docs], sort_keys=True, separators=(",", ":")).encode()))

    # Only the fixed reader implemented by oit.Service is supported. Unknown
    # tools, including browser overlaps, cannot change its method or destination.
    (tool,) = index["tools"]
    require((tool["tool"], tool["module"], tool["object"], tool["action"], tool["voucher"],
             tool["permission"], tool["operationId"]) ==
            ("sup.v_ab.by-number", "sup", "v_ab", "A", "AB", "permissions.canReadAB", "service.sup.v_ab.by-number"))
    require(set(tool["checks"]) == {"binding", "activeOperator", "voucherDefinition", "objectLimit", "creatorScope"})
    operations = inventory(index, docs, tool, report)
    components = docs["service"]["components"]
    require(components["securitySchemes"]["bearer"] == {"type": "http", "scheme": "bearer"})

    def endpoint(name, path, response, fields):
        side, method, actual, op = operations[name]
        require((side, method, actual) == ("service", "get", path))
        require(op["security"] == [{"bearer": []}] and "requestBody" not in op)
        params = {(p["in"], p["name"]): p["schema"] for p in op["parameters"] if p["required"] is True}
        require(len(params) == len(op["parameters"]) and all(v["type"] == "string" for v in params.values()))
        require(params.pop(("header", "X-OIT-Client"))["enum"] == ["service"])
        params.pop(("header", "X-OIT-Ledger"))
        schema = op["responses"]["200"]["content"]["application/json"]["schema"]
        require(schema == {"$ref": "#/components/schemas/" + response})
        model = components["schemas"][response]
        require(model["type"] == "object" and set(fields) <= set(model["required"]))
        require(all(model["properties"][f]["type"] == "string" for f in fields))
        return params

    require(not endpoint(index["identityOperation"], "/api/v1/_session", "Identity", ("ledger", "operator")))
    params = endpoint(tool["operationId"], "/api/v1/sup/v_ab/by-number/{number}",
                      "Receipt", ("number", "nativeAmount"))
    number = params.pop(("path", "number"))
    require(not params and number["minLength"] == 1 and number["maxLength"] == 20)
    summary = dict(version=version, model=index["browserModelVersion"], module=tool["module"],
                   tool=tool["tool"], limit=number["maxLength"])
    if report is None:
        root = "/api/v1/" + tool["module"] + "/" + tool["object"]
        reads = {"query": [], "get": []}
        for suffix, tail in (("list", ""), ("by-id", "/{id}"), ("by-number", "/by-number/{number}")):
            name = "browser." + tool["module"] + "." + tool["object"] + "." + suffix
            if name in operations and operations[name][:3] == ("browser", "get", root + tail):
                reads["query" if suffix == "list" else "get"].append(name)
        summary.update(object=tool["object"], voucher=tool["voucher"], browserReads=reads)
    return summary


def load(revision, report=None):
    require(re.fullmatch("[0-9a-f]{40}", revision))

    def blob(name):
        return subprocess.check_output(["git", "show", revision + ":contracts/" + name])

    index = json.loads(blob("manifest.json"), object_pairs_hook=unique)
    hashes = index.pop("sha256")
    docs = {}
    for side in ("browser", "service"):
        name = side + ".openapi.json"
        raw = blob(name)
        require(digest(raw) == hashes[name])
        docs[side] = json.loads(raw, object_pairs_hook=unique)
    summary = verify(index, docs, report)
    if report is not None:
        report.update(summary, revision=revision, readme=digest(blob("README.md")))
    return summary


def changes(before, after):
    def delta(field):
        old, new = before[field], after[field]
        result = dict(added=sorted(set(new) - set(old)), removed=sorted(set(old) - set(new)))
        if isinstance(old, dict):
            result["changed"] = {k: old[k] for k in old if k in new and old[k] != new[k]}
        return result

    return dict(base=before["revision"], version=before["version"], readmeChanged=before["readme"] != after["readme"],
                **{k: delta(k) for k in ("operations", "templateOverlaps", "pathOverlaps", "gaps")})


def report(base=None):
    os.chdir(os.environ["OIT_RELEASE_REPO"])
    os.environ.update(GIT_NO_LAZY_FETCH="1", GIT_NO_REPLACE_OBJECTS="1")
    head = subprocess.check_output(["git", "rev-parse", "--verify", "HEAD^{commit}"]).decode().strip()
    current = {}
    load(head, current)
    if base is not None:
        previous = {}
        load(base, previous)
        current["diff"] = changes(previous, current)
    return current


if __name__ == "__main__":
    result = report(*sys.argv[2:]) if sys.argv[1] == "--report" else load(sys.argv[1])
    print(json.dumps(result, sort_keys=True))
