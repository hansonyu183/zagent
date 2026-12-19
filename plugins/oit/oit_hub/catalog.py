"""Validate a unified oit-go release and project its authorized operations."""

import hashlib
import json
import re
from datetime import date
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
        filename = "oit.openapi.json"
        raw = (root / filename).read_bytes()
        if (
            index["formatVersion"] != 3
            or index.pop("version") != version
            or digest(raw) != sums[filename]
        ):
            raise ValueError
        doc = json.loads(raw)
        if doc["info"].pop("version") != version or doc["info"]["title"] != "OIT":
            raise ValueError
        canonical = json.dumps([index, doc], sort_keys=True, separators=(",", ":")).encode()
        if digest(canonical) != version or not index["browserModelVersion"]:
            raise ValueError
        return doc, index["browserModelVersion"]
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        raise Refused("契约清单、版本或摘要校验失败") from None


PAYABLE_QUERIES = {
    f"/ebm/ebm_rep.pay/books/{view}/read": "party-ledgers:party:DX:" + view
    for view in ("bills", "parties", "brands")
}


def permitted(method, path, op, session):
    rule = op.get("x-online-permissions", {})
    resources = session["permissions"]["resources"]
    # oit-go dispatches these books by bill kind C, but indexes rights by opening type DX.
    if (
        method == "post"
        and path in PAYABLE_QUERIES
        and rule.get("object") == "ebm_rep.pay"
        and rule.get("billType") == "C"
        and rule.get("action") == "A"
    ):
        right = resources.get(PAYABLE_QUERIES[path], {})
        return right.get("read") is True and right["operations"].get("query") is True
    codes = rule.get("allVouchers")
    if codes not in (["AA"], ["AB"], ["AA", "AB"]):
        return False
    code = "AB" if "AB" in codes else "AA"
    route = session["routes"].get("voucher:" + code)
    if route != "sup/v_" + code.lower() or not (path + "/").startswith("/" + route + "/"):
        return False
    if not all(resources.get("voucher-type-" + c, {}).get("read") is True for c in codes):
        return False
    if (
        method == "get"
        and rule.get("action") == "A"
        and not rule.get("requiredActions")
        and not rule.get("anyOfActions")
    ):
        return True
    # Workflow names are explicit session operations. Never infer B/U from write.
    action = path.rsplit("/", 1)[-1]
    return (
        method == "post"
        and codes == ["AA", "AB"]
        and action in ("send", "withdraw")
        and path == "/sup/v_ab/{id}/" + action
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


def validate_date(value):
    # The contract checks eight digits. Check that they form a calendar date.
    try:
        date.fromisoformat(value)
    except ValueError:
        raise Refused("日期无效，请使用 YYYYMMDD") from None


class Catalog:
    def __init__(self, doc, session):
        self.schemas = doc["components"]["schemas"]
        self.entries = {}
        for url, ops in doc["paths"].items():
            path = url.removeprefix("/api/v1")
            for method, op in ops.items():
                if permitted(method, path, op, session):
                    self.entries[method.upper(), path] = op

    def search(self, args):
        require(args.keys() <= {"keyword", "module", "path", "detail"})
        result = []
        for (method, path), op in self.entries.items():
            entry = dict(method=method, path=path, description=op["description"])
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
            "gaps": ["仅开放有明确权限映射的 AA、AB 读取、AB 送审与撤回和应付账簿查询"],
        }

    def resolve(self, args):
        require(args.keys() <= {"path", "method", "query", "body"})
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
        # Literal /sources and /definition take precedence over the voucher /{id} route.
        if len(matches) > 1:
            matches = [match for match in matches if match[0] == path]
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
                if name == "date":
                    validate_date(value)
                if name == "id" and schema["type"] == "string":
                    require(int(value) <= 2147483647)
            if param["in"] == "query":
                allowed.add(name)
                if name in query:
                    validate(query[name], schema)
                    if name in ("from", "to"):
                        validate_date(query[name])
                else:
                    require(not param.get("required"))
        require(query.keys() <= allowed and ("afterVoucherId" in query) == ("afterItemId" in query))
        require(not ("before" in query and "after" in query))
        if "from" in query and "to" in query:
            require(query["from"] <= query["to"])
        if "requestBody" in op:
            validate(
                args.get("body"),
                expand(op["requestBody"]["content"]["application/json"]["schema"], self.schemas),
            )
            if template in PAYABLE_QUERIES:
                fields = args["body"].get("fields", {})
                if "through" in fields:
                    validate_date(fields["through"])
        else:
            require("body" not in args)
        return template, quote(path, safe="/")
