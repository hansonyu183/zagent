"""Consume immutable Git blobs only. Registration alone never enables a tool."""

import hashlib
import json
import subprocess
import sys
from collections import Counter


def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate contract key")
    return obj


def require(ok):
    if not ok:
        raise ValueError("incompatible OIT contract")


def digest(data):
    return hashlib.sha256(data).hexdigest()


def verify(index, docs):
    version = index.pop("version")
    require(type(index["formatVersion"]) is int and index["formatVersion"] == 1 and index["scope"] == "identity-ab-v1")
    require(index["browserModelVersion"] and index["identityOperation"] == "service.identity")
    profiles = Counter()
    routes = {}
    operations = {}
    for side, doc in docs.items():
        require(doc["openapi"] == "3.0.3" and doc["info"].pop("version") == version)
        registered = {}
        for path, methods in doc["paths"].items():
            for method, op in methods.items():
                key = method, op.get("x-registered-pattern", path)
                profile = op["x-registration"]
                require(registered.setdefault(key, profile) == profile)
                if side == "browser" and path != "/healthz":
                    models = [p["schema"]["enum"] for p in op["parameters"]
                              if p["in"] == "header" and p["name"] == "X-OIT-Model-Version"]
                    require(models == [[index["browserModelVersion"]]])
                if "operationId" in op:
                    name = op["operationId"]
                    require(name not in operations)
                    operations[name] = side, method, path, op
        routes[side] = set(registered)
        profiles.update(registered.values())
    require(index["profiles"] == profiles)
    require(index["registrations"] == {s: len(r) for s, r in routes.items()})
    require(index["exactOverlaps"] == len(routes["service"] & routes["browser"]))
    require(version == digest(json.dumps([index, docs], sort_keys=True, separators=(",", ":")).encode()))

    # Only the fixed reader implemented by oit.Service is supported. Unknown
    # tools, including browser overlaps, cannot change its method or destination.
    (tool,) = index["tools"]
    require((tool["tool"], tool["module"], tool["object"], tool["action"], tool["voucher"],
             tool["permission"], tool["operationId"]) ==
            ("sup.v_ab.by-number", "sup", "v_ab", "A", "AB", "permissions.canReadAB", "service.sup.v_ab.by-number"))
    require(set(tool["checks"]) == {"binding", "activeOperator", "voucherDefinition", "objectLimit", "creatorScope"})
    components = docs["service"]["components"]
    require(components["securitySchemes"]["bearer"] == {"type": "http", "scheme": "bearer"})

    def endpoint(name, path, mapping, response, fields):
        side, method, actual, op = operations[name]
        require((side, method, actual, op["x-mapping"]) == ("service", "get", path, mapping))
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

    require(not endpoint(index["identityOperation"], "/api/v1/_session", "identity", "Identity", ("ledger", "operator")))
    params = endpoint(tool["operationId"], "/api/v1/sup/v_ab/by-number/{number}", "tool",
                      "Receipt", ("number", "nativeAmount"))
    number = params.pop(("path", "number"))
    require(not params and number["minLength"] == 1 and number["maxLength"] == 20)
    return dict(version=version, model=index["browserModelVersion"], module=tool["module"],
                tool=tool["tool"], limit=number["maxLength"])


def load(revision):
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
    return verify(index, docs)


if __name__ == "__main__":
    print(json.dumps(load(sys.argv[1])))
