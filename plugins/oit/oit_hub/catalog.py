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
        if (
            digest(canonical) != version
            or index["browserModelVersion"] != "oit-application-model-38"
        ):
            raise ValueError
        return doc, index["browserModelVersion"]
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        raise Refused("契约清单、版本或摘要校验失败") from None


# The session supplies effective native actions and scoped service availability.
# A workflow must have both. Unknown write actions never inherit generic write.
MUP_ACTIONS = {
    "create": "BS",
    "update": "BU",
    "delete": "BT",
    "send": "BU",
    "withdraw": "BU",
    "approve": "C",
    "unapprove": "D",
    "void": "B",
    "unvoid": "B",
    "complete": "P",
    "uncomplete": "Q",
}
CRUD = {
    ("get", ""): "query",
    ("get", "/{id}"): "get",
    ("post", ""): "create",
    ("put", "/{id}"): "update",
    ("delete", "/{id}"): "delete",
}
VOUCHER = {
    ("get", "/by-number/{number}"): "get",
    ("post", "/editor"): "initialize",
    ("post", "/fields"): "initialize",
    ("post", "/references"): "initialize",
    ("post", "/calculate"): "calculate",
    ("post", "/quote"): "quote",
}


def ledger_query(op, domain, view):
    # Specialize the shared route and body together. A caller cannot change the view.
    body = op["requestBody"]
    schema = body["content"]["application/json"]["schema"]
    constraints = {
        "properties": {"domain": {"const": domain}, "view": {"const": view}, "kind": {"const": ""}}
    }
    return dict(
        op,
        parameters=[p for p in op["parameters"] if p["in"] != "path"],
        requestBody=dict(
            body, content={"application/json": {"schema": {"allOf": [schema, constraints]}}}
        ),
    )


def operation(kind, method, suffix):
    if kind == "report":
        if (method, suffix) == ("post", "/query"):
            return "query"
        if method == "get" and suffix in ("/initialize", "/candidates", "/drill", "/results"):
            return "get"
        return None
    if kind == "voucher":
        workflow = re.fullmatch(r"/\{id\}/([a-z]+)", suffix)
        if method == "post" and workflow:
            return workflow[1]
        if (method, suffix) in VOUCHER:
            return VOUCHER[method, suffix]
    if kind == "master" and (method, suffix) == ("get", "/references"):
        return "query"
    return CRUD.get((method, suffix))


def native(permissions, obj, codes):
    return permissions["administrator"] or any(c in permissions["mup"].get(obj, "") for c in codes)


def available(session, kind, route):
    entry = session["availability"]["entries"].get(route)
    if not entry or not entry["read"]:
        return set()
    permissions = session["permissions"]
    obj = route.split("/")[1]
    if kind == "report":
        if not any(native(permissions, key, "E") for key in ("rep_ds", "rep_ds_query")):
            return set()
    elif not native(permissions, obj, "A"):
        return set()
    ops = entry["operations"]
    actions = {key for key in ("get", "query") if ops.get(key)}
    if entry["write"]:
        actions.update(
            key
            for key, codes in MUP_ACTIONS.items()
            if ops.get(key) and native(permissions, obj, codes)
        )
        # The read-only quote endpoint uses the same draft admission as creation.
        if kind == "voucher" and "create" in actions:
            actions.add("quote")
        if actions.intersection(("create", "update")):
            actions.update(key for key in ("initialize", "calculate") if ops.get(key))
    return actions


def book_allowed(session, obj):
    codes = session["availability"]["books"].get(obj, "")
    required = "A" if "A" in codes else "E"
    return required in codes and native(session["permissions"], obj, required)


def expand(node, schemas):
    if isinstance(node, list):
        return [expand(v, schemas) for v in node]
    if not isinstance(node, dict):
        return node
    if "$ref" in node:
        return expand(schemas[node["$ref"].split("/")[-1]], schemas)
    if node.get("nullable") is True and isinstance(node.get("type"), str):
        node = dict(node, type=[node["type"], "null"])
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
        self.paths = doc["paths"]
        routes = {}
        ledger = self.paths.get("/api/v1/{module}/{object}/books/{view}/read", {}).get("post")
        books = {}
        for key, route in session["routes"].items():
            kind, _, name = key.partition(":")
            if not name or not re.fullmatch(r"[a-zA-Z0-9][\w.-]*/[\w.-]+(?:/[\w.-]+)*", route):
                continue
            base = "/" + route
            if kind in ("inventory", "cash", "accounting"):
                if (
                    ledger
                    and not ledger.get("x-direct-only")
                    and book_allowed(session, route.split("/")[1])
                    and (key != "cash:checks" or session["availability"]["allChecks"])
                    and (
                        key != "accounting:period-balances"
                        or session["permissions"]["administrator"]
                    )
                    and route.count("/") == 1
                    and re.fullmatch(r"[\w-]+", name)
                ):
                    path = f"{base}/books/{name}/read"
                    books[path] = None if path in books else (kind, name)
                continue
            if kind not in ("voucher", "master", "report"):
                continue
            # A route shared by multiple resources cannot identify the required right.
            routes[base] = None if base in routes else (kind, name, available(session, kind, route))
        for path, book in books.items():
            if book and "/api/v1" + path not in self.paths:
                self.entries["POST", path] = (ledger_query(ledger, *book), "ledger", None, True)
        for url, ops in self.paths.items():
            path = url.removeprefix("/api/v1")
            # Fixed book operations already bind domain, kind and view in their schema.
            fixed = re.fullmatch(r"/[a-zA-Z0-9][\w.-]*/([\w.-]+)/books/[\w-]+/read", path)
            if fixed and "post" in ops:
                op = ops["post"]
                if not op.get("x-direct-only") and book_allowed(session, fixed[1]):
                    self.entries["POST", path] = (op, "ledger", None, True)
                continue
            base = path
            while base and base not in routes:
                base = base.rpartition("/")[0]
            if not routes.get(base):
                continue
            kind, name, actions = routes[base]
            for method, op in ops.items():
                action = operation(kind, method, path[len(base) :])
                if op.get("x-direct-only") or action not in actions:
                    continue
                voucher = (name, actions) if kind == "voucher" else None
                self.entries[method.upper(), path] = (
                    op,
                    kind,
                    voucher,
                    action in ("get", "query", "quote"),
                )

    def search(self, args):
        require(args.keys() <= {"keyword", "module", "path", "detail"})
        result = []
        for (method, path), (op, _, _, _) in self.entries.items():
            entry = {
                "method": method,
                "path": path,
                "description": op.get("description") or op.get("operationId", path),
            }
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
            "gaps": ["仅列出能按原生权限与当前账套可用操作唯一匹配的接口。未映射的接口不开放。"],
        }

    def resolve(self, args):
        require(args.keys() <= {"path", "method", "query", "body"})
        path = args["path"]
        require(path.startswith("/") and not re.search(r"[?#%\\\x00-\x1f\x7f]", path))
        parts = path[1:].split("/")
        require(all(p and p == p.strip() and p not in (".", "..") for p in parts))
        method = args["method"].upper()
        if method.lower() in self.paths.get("/api/v1" + path, {}):
            require((method, path) in self.entries, "路径或动作未授权")
        matches = []
        for (verb, template), entry in self.entries.items():
            if verb != method:
                continue
            segments = template[1:].split("/")
            if len(parts) == len(segments) and all(
                t.startswith("{") or t == p for t, p in zip(segments, parts)
            ):
                matches.append((template, entry, dict(zip(segments, parts))))
        # A literal resource path takes precedence over a parent /{id} route.
        if len(matches) > 1:
            matches = [match for match in matches if match[0] == path]
        require(len(matches) == 1, "路径或动作未授权，或无法唯一匹配")
        template, (op, kind, voucher, readonly), values = matches[0]
        query = args.get("query", {})
        require(isinstance(query, dict))
        query_names = set()
        for param in op["parameters"]:
            name = param["name"]
            schema = param["schema"]
            if param["in"] == "path":
                value = values["{" + name + "}"]
                if schema["type"] == "integer":
                    require(re.fullmatch("[1-9][0-9]*", value))
                    value = int(value)
                validate(value, schema)
                if name == "id" and voucher:
                    require(
                        re.fullmatch("[1-9][0-9]{0,9}", str(value)) and int(value) <= 2147483647
                    )
            if param["in"] == "query":
                query_names.add(name)
                if name in query:
                    validate(query[name], schema)
                    if name in ("from", "to"):
                        validate_date(query[name])
                else:
                    require(not param.get("required"))
        require(query.keys() <= query_names)
        require(not ("before" in query and "after" in query))
        if "from" in query and "to" in query:
            require(query["from"] <= query["to"])
        if "requestBody" in op:
            validate(
                args.get("body"),
                expand(op["requestBody"]["content"]["application/json"]["schema"], self.schemas),
            )
            body = args["body"]
            if kind == "ledger" and "through" in body.get("fields", {}):
                validate_date(body["fields"]["through"])
            if kind == "master" and not readonly:
                require(body["id"] == values.get("{id}"))
                require((body.get("action") == "delete") == (method == "DELETE"))
            if voucher:
                code, actions = voucher
                require(body.get("type", code) == code)
                if "{id}" in values and "id" in body:
                    require(str(body["id"]) == values["{id}"])
                if template.endswith(("/editor", "/fields", "/calculate")):
                    action = "update" if body.get("action") == "edit" else "create"
                    require(action in actions, "未授权该编辑动作")
        else:
            require("body" not in args)
        return template, quote(path, safe="/"), readonly
