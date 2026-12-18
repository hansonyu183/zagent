"""Consume immutable Git blobs only. Registration alone never enables a tool."""

import hashlib
import json
import os
import re
import subprocess
import sys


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


def verify(index, docs):
    version = index.pop("version")
    require(index["formatVersion"] == 1 and index["scope"] == "identity-ab-v1")
    require(index["browserModelVersion"].startswith("oit-application-model-"))
    require(index["identityOperation"] == "service.identity")
    for doc in docs.values():
        require(doc["openapi"] == "3.0.3" and doc["info"].pop("version") == version)
    require(version == digest(json.dumps([index, docs], sort_keys=True, separators=(",", ":")).encode()))

    # Validate only the native operations selected locally. No manifest field
    # can publish tools or expand a caller's authority.
    service = docs["service"]
    def native(method, path, name):
        op = service["paths"]["/api/v1/" + path][method]
        require(op["operationId"] == "service." + name and op["security"] == [{"bearer": []}])
        require("200" in op["responses"])
        return op

    native("get", "_session", "identity")
    bills = native("get", "ebm/ebm_rep.pay/C/open", "ebm.pay.C.open")
    query = {p["name"]: p["schema"] for p in bills["parameters"] if p["in"] == "query"}
    require(query["partyId"]["maxLength"] == 16 and query["brandId"]["maxLength"] == 8)
    require(query["limit"]["maximum"] == 100 and query["afterId"]["maximum"] == 2147483647)
    require(query["through"]["type"] == "string")
    require(bills["responses"]["200"]["content"]["application/json"]["schema"] ==
            {"$ref": "#/components/schemas/BillPage"})
    read = native("get", "sup/v_ab/by-number/{number}", "sup.v_ab.by-number")
    number, = [p for p in read["parameters"] if p["in"] == "path"]
    require(number["name"] == "number" and number["required"] and number["schema"]["type"] == "string")
    require(number["schema"]["maxLength"] == 20)
    require(read["responses"]["200"]["content"]["application/json"]["schema"] ==
            {"$ref": "#/components/schemas/Receipt"})
    require({"number", "nativeAmount"} <= set(service["components"]["schemas"]["Receipt"]["required"]))
    require(read["x-online-permissions"]["creatorFilter"] == "AB")
    for suffix, name in (("definition", "definition"), ("numbering/{date}", "numbering"),
                         ("sources/{number}/{item}", "source"), ("{id}/posting", "posting")):
        native("get", "sup/v_ab/" + suffix, "sup.v_ab." + name)

    def check_body(path, name, required, method="post"):
        op = native(method, "sup/v_ab" + path, "sup.v_ab." + name)
        body = op["requestBody"]["content"]["application/json"]["schema"]
        require(set(body["required"]) == set(required.split()))
        require(body["additionalProperties"] is False)
        for field in body["required"]:
            expected = "integer" if field in ("sourceId", "sourceItemId") else "string"
            require(body["properties"][field]["type"] == expected)

    for phase in ("permissions", "results"):
        check_body("/" + phase, phase, "action number sourceNumber sourceId sourceItemId")
    check_body("", "create-from-aa", "number date sourceNumber sourceItemId quantity")
    check_body("/{id}", "edit", "baseline quantity", "put")
    for action in ("send", "withdraw", "approve", "unapprove"):
        check_body("/{id}/" + action, action, "baseline")
    return dict(version=version, model=index["browserModelVersion"], limit=number["schema"]["maxLength"])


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
    summary = verify(index, docs)
    if report is not None:
        report.update(summary, revision=revision, readme=digest(blob("README.md")))
    return summary


if __name__ == "__main__":
    if sys.argv[1] == "--report":
        os.chdir(os.environ["OIT_RELEASE_REPO"])
        os.environ.update(GIT_NO_LAZY_FETCH="1", GIT_NO_REPLACE_OBJECTS="1")
        revision = subprocess.check_output(["git", "rev-parse", "--verify", "HEAD^{commit}"]).decode().strip()
        result = {}
        load(revision, result)
    else:
        result = load(sys.argv[1])
    print(json.dumps(result, sort_keys=True))
