"""Validate the two oit-go surfaces as a single release."""

import hashlib
import json
import re
from urllib.parse import quote

from jsonschema import Draft7Validator, FormatChecker
from jsonschema.exceptions import ValidationError


class Refused(Exception):
    """Only fixed, non-sensitive messages may cross the plugin boundary."""


def require(condition, message="参数不符合契约"):
    if not condition:
        raise Refused(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def load(root, version):
    try:
        index = json.loads((root / "manifest.json").read_bytes())
        sums = index.pop("sha256")
        assert_version = index.pop("version")
        if index["formatVersion"] != 2 or assert_version != version:
            raise ValueError
        docs = {}
        for side in ("service", "browser"):
            file = side + ".openapi.json"
            raw = (root / file).read_bytes()
            doc = json.loads(raw)
            if (
                digest(raw) != sums[file]
                or doc["info"].pop("version") != version
                or doc["info"]["title"] != "OIT " + side
            ):
                raise ValueError
            docs[side] = doc
        canonical = json.dumps([index, docs], sort_keys=True, separators=(",", ":")).encode()
        if digest(canonical) != version:
            raise ValueError
        return docs["service"]
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        raise Refused("契约清单、版本或摘要校验失败") from None


def permitted(path, op, session):
    # Only permission combinations proven by the published Service declarations.
    rule = op.get("x-online-permissions", {})
    codes = rule.get("allVouchers")
    if codes not in (["AB"], ["AA", "AB"]):
        return False
    route = session["routes"].get("voucher:AB")
    if route != "sup/v_ab" or not (path + "/").startswith("/" + route + "/"):
        return False
    resources = session["permissions"]["resources"]
    if not all(resources.get("voucher-type-" + c, {}).get("read") is True for c in codes):
        return False
    if (
        rule.get("action") == "A"
        and not rule.get("requiredActions")
        and not rule.get("anyOfActions")
    ):
        return True
    # Workflow names are explicit session operations. Never infer B/U from write.
    action = path.rsplit("/", 1)[-1]
    return (
        action in ("send", "withdraw")
        and op.get("operationId") == "service.sup.v_ab." + action
        and rule.get("requiredActions") == {"AA": "A", "AB": "A"}
        and rule.get("anyOfActions") == {"AB": "BU"}
        and resources["voucher-type-AB"]["operations"].get(action) is True
    )


def expand(node, schemas):
    if isinstance(node, list):
        return [expand(v, schemas) for v in node]
    if not isinstance(node, dict):
        return node
    if "$ref" in node:
        return expand(schemas[node["$ref"].split("/")[-1]], schemas)
    return {k: expand(v, schemas) for k, v in node.items()}


def validate(value, schema):
    try:
        Draft7Validator(schema, format_checker=FormatChecker()).validate(value)
    except ValidationError:
        raise Refused("参数或返回结构不符合契约") from None


class Catalog:
    def __init__(self, doc, session):
        self.schemas = doc["components"]["schemas"]
        self.entries = {}
        for url, ops in doc["paths"].items():
            path = url.removeprefix("/api/v1")
            for method, op in ops.items():
                if permitted(path, op, session):
                    self.entries[method.upper(), path] = op

    def search(self, args):
        require(args.keys() <= {"keyword", "module", "path", "detail"})
        result = []
        for (method, path), op in self.entries.items():
            entry = dict(
                method=method, path=path, protocol="service", description=op["description"]
            )
            if (
                args.get("module", path.split("/")[1]) != path.split("/")[1]
                or args.get("path", "") not in path
                or args.get("keyword", "").casefold() not in " ".join(entry.values()).casefold()
            ):
                continue
            if args.get("detail"):
                entry.update(
                    parameters=[p for p in op["parameters"] if p["in"] != "header"],
                    requestBody=op.get("requestBody"),
                    responses=op["responses"],
                )
                entry = expand(entry, self.schemas)
            result.append(entry)
        return {
            "apis": result,
            "gaps": [
                "派生会话禁止 Browser（含应付明细 POST）",
                "仅开放已映射且有权的 Service AB 操作",
            ],
        }

    def resolve(self, args):
        require(args.keys() <= {"path", "method", "query", "body", "protocol"})
        require(args.get("protocol", "service").lower() == "service", "派生会话仅支持 Service")
        path = args["path"]
        require(path.startswith("/") and not re.search(r"[?#%\\\x00-\x1f\x7f]", path))
        parts = path[1:].split("/")
        require(all(p and p == p.strip() and p not in (".", "..") for p in parts))
        matches = []
        for (method, template), op in self.entries.items():
            if method != args["method"].upper():
                continue
            segments = template[1:].split("/")
            if len(parts) == len(segments) and all(
                t.startswith("{") or t == p for t, p in zip(segments, parts)
            ):
                matches.append((template, op, dict(zip(segments, parts))))
        require(len(matches) == 1, "路径或动作未授权，或无法唯一匹配")
        template, op, values = matches[0]
        query = args.get("query", {})
        require(isinstance(query, dict))
        allowed = set()
        for param in op["parameters"]:
            name = param["name"]
            schema = param["schema"]
            if param["in"] == "path":
                value = values["{" + name + "}"]
                if schema["type"] == "integer":
                    require(re.fullmatch("[1-9][0-9]*", value))
                    value = int(value)
                validate(value, schema)
            if param["in"] == "query":
                allowed.add(name)
                if name in query:
                    validate(query[name], schema)
                else:
                    require(not param.get("required"))
        require(query.keys() <= allowed and ("afterVoucherId" in query) == ("afterItemId" in query))
        if "requestBody" in op:
            validate(
                args.get("body"),
                expand(op["requestBody"]["content"]["application/json"]["schema"], self.schemas),
            )
        else:
            require("body" not in args)
        return template, quote(path, safe="/")
