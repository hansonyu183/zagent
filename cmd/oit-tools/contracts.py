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
    check = op["operationId"] in {"service.sup.v_ab.permissions", "service.sup.v_ab.results"}
    if check:
        require((side, method, path) == ("service", "post", "/api/v1/sup/v_ab/" + name.split(".")[-1]))
        require(policy.get("actionSource") == "onlineActions" and policy.get("allVouchers") == ["AA", "AB"])
    for field in (("sources",) if check else ("checks", "sources")):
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
    hosts = index.get("hostOperations", {})
    if hosts:
        require(hosts == {"organization": "service.admin.organization"})
        paths = docs["service"]["paths"]
        require(paths["/api/v1/ebm/ebm_rep.pay/C/open"]["get"]["operationId"] == "service.ebm.pay.C.open")
        for action in ("issue", "exchange", "status", "revoke"):
            op = paths["/api/v1/_delegation/" + action]["post"]
            security = {"delegationKey": []}
            if action == "issue":
                security["bearer"] = []
            require(op["security"] == [security])
            schema = op["requestBody"]["content"]["application/json"]["schema"]
            require(set(schema["required"]) == ({"client", "operator", "credential"} if action == "exchange" else {"client", "operator"}))
            if action == "exchange":
                require(schema["properties"]["scope"]["enum"] == ["payable-open"])
        require(docs["service"]["components"]["securitySchemes"]["delegationKey"] ==
                {"in": "header", "name": "X-OIT-Delegation-Key", "type": "apiKey"})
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
                if name in hosts.values():
                    auth = op["x-authorization"]
                    require(side == "service" and headers == ["X-OIT-Client", "X-OIT-Ledger"] and
                            "x-online-permissions" not in op and auth["sources"])
                    require((method, path, op["security"]) == ("get", "/api/v1/_admin/organization", [{"bearer": []}]))
                    require(auth["feature"] == "organization" and auth["session"] == "online-admin")
                elif "x-online-permissions" in op:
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
    require(set(hosts.values()) <= operations.keys())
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
        if row["operationId"] in hosts.values():
            row["hostAuthorization"] = operations[row["operationId"]][3]["x-authorization"]
            missing.setdefault("hostOnly", []).append(route)
        elif row["mapping"] == "unmapped":
            missing["onlineOnly" if row["permissions"] else "registrationOnly"].append(route)
    report.update(index, operations=rows, capabilities=pairs, unmapped=missing, templateOverlaps=sorted(shared),
                  pathOverlaps=sorted(k.split(" ", 1)[1] for k, row in rows.items()
                                      if k.startswith("service ") and row["overlap"]))
    return operations


def payables(entry, operations, browser):
    # This binding belongs only to the browser. Never add it to index["tools"].
    require(entry == dict(tool="rep_ds.ds_012.query", module="rep_ds", report="ds_012",
                          arguments=["supplier", "due_through"], context="context.filters",
                          readOnly=True, session="browser-self", routeKey="report:ds_012",
                          permission="permissions.resources.reports:report:ds_012.read",
                          operationId="browser.rep_ds.ds_012.query",
                          permissionOperation="browser.rep_ds.ds_012.initialize",
                          pageOperation="browser.rep_ds.ds_012.results") and entry["readOnly"] is True)
    schemas = browser["components"]["schemas"]
    (revision,) = schemas["PayableInit"]["properties"]["data"]["properties"]["revision"]["enum"]
    require(re.fullmatch("[0-9a-f]{64}", revision))
    page = schemas["PayableResult"]["properties"]["data"]["properties"]
    require(page["pageSize"]["enum"] == [100] and page["rowCount"]["maximum"] == 5000)
    route = "rep_ds/ds_ds_012"
    for key, action in (("permissionOperation", "initialize"), ("operationId", "query"), ("pageOperation", "results")):
        side, method, path, op = operations[entry[key]]
        post = action == "query"
        require((side, method, path) == ("browser", "post" if post else "get", "/api/v1/" + route + "/" + action))
        policy = op["x-online-permissions"]
        require({k: v for k, v in policy.items() if k != "sources"} == dict(
            report=entry["report"], object="ebm_rep.pay", action="A", entryAny=["rep_ds:E", "rep_ds_query:E"],
            checks=["sessionLedger", "activeOperator", "canView", "reportPayableScope", "inScope"]))
        response = "PayableInit" if action == "initialize" else "PayableResult"
        require(op["responses"]["200"]["content"]["application/json"]["schema"] == {"$ref": "#/components/schemas/" + response})
        expected = {("header", "X-OIT-Model-Version"), ("header", "X-OIT-Ledger")}
        if action == "results":
            expected.update({("query", "queryId"), ("query", "page")})
        if post:
            expected.add(("header", "X-CSRF-Token"))
            body = op["requestBody"]
            spec = body["content"]["application/json"]["schema"]
            require(body["required"] is True and set(spec["required"]) == {"executionId", "revision", "parameters"})
            require(spec["properties"]["revision"]["enum"] == [revision])
            fields = spec["properties"]["parameters"]
            require(set(fields["required"]) == set(fields["properties"]) == set(entry["arguments"]))
            for param in fields["properties"].values():
                require(set(param["required"]) == {"checked", "value"} and param["properties"]["checked"]["enum"] == [True])
            require(fields["properties"]["supplier"]["properties"]["value"]["maxLength"] == 16)
            require(fields["properties"]["due_through"]["properties"]["value"]["format"] == "date")
        else:
            require("requestBody" not in op)
        require(len(op["parameters"]) == len(expected) and
                {(p["in"], p["name"]) for p in op["parameters"] if p["required"] is True} == expected)
    return dict(tool=entry["tool"], revision=revision, route=route)


def browser_reads(entries, operations, schemas):
    for tool, response in (("sup.v_ab.list", "BrowserReceiptList"), ("sup.v_ab.by-id", "BrowserReceiptDetail"),
                           ("ebm.pay.DX.parties", "SummaryResult"), ("ebm.pay.DX.bills", "BillResult")):
        if tool not in entries:
            continue
        module, view = tool.split(".")[0], tool.split(".")[-1]
        operation = "get" if view == "by-id" else "query"
        expected = dict(tool=tool, module=module, operationId="browser." + tool, readOnly=True, session="browser-self")
        side, method, path, op = operations[expected["operationId"]]
        policy = dict(action="A", checks=["sessionLedger", "activeOperator", "objectLimit"])
        if module == "sup":
            resource = "voucher-type-AB"
            policy.update(allVouchers=["AB"], creatorFilter="AB", objectSource="app_voucher_type.obj_id")
            policy["checks"].append("creatorScope")
            expected.update(voucher="AB", routeKey="voucher:AB")
            require(method == "get" and "requestBody" not in op and
                    path == "/api/v1/sup/v_ab" + ("/{id}" if view == "by-id" else ""))
            params = {(p["in"], p["name"]): p for p in op["parameters"] if p["in"] != "header"}
            if view == "list":
                expected.update(arguments=["from", "to"], pagination=dict(cursor="before", size="pageSize", source="data.next"))
                require(all(not p.get("required") for p in params.values()))
                for key in expected["arguments"]:
                    require(params["query", key]["schema"]["pattern"] == "^[0-9]{8}$")
                require(params["query", "before"]["schema"]["maximum"] == 2147483647 and
                        params["query", "pageSize"]["schema"]["maximum"] == 100)
            else:
                expected.update(arguments=["id"], supplier=dict(field="eba_id", requires=dict(eba_type="B"), section="物资头（金额为存储值）"))
                require(len(params) == 1 and params["path", "id"]["required"] is True and
                        params["path", "id"]["schema"]["pattern"] == "^[1-9][0-9]{0,9}$")
        else:
            resource = "party-ledgers:party:DX:" + view
            policy.update(object="ebm_rep.pay", billType="C")
            expected.update(object=policy["object"], arguments=["partyId", "brandId", "through"], argumentField="fields",
                            pagination=dict(cursor="after", size="limit", source="data.next"))
            require(method == "post" and path == "/api/v1/ebm/ebm_rep.pay/books/" + view + "/read")
            require(all(p["in"] == "header" for p in op["parameters"]))
            spec = op["requestBody"]["content"]["application/json"]["schema"]
            props = spec["properties"]
            require(op["requestBody"]["required"] is True and spec["additionalProperties"] is False and
                    set(spec["required"]) == {"domain", "kind", "view", "limit"} and props["domain"]["enum"] == ["party-ledgers"]
                    and props["kind"]["enum"] == ["DX"] and props["view"]["enum"] == [view] and
                    props["limit"]["maximum"] == 100 and props["after"]["maxLength"] == 2048)
            fields = props["fields"]["properties"]
            require(props["fields"]["additionalProperties"] is False and set(fields) == set(expected["arguments"]) and
                    fields["partyId"]["maxLength"] == 16 and fields["brandId"]["maxLength"] == 8 and
                    fields["through"]["pattern"] == "^[0-9]{8}$")
        prefix = "permissions.resources." + resource
        expected.update(permission=prefix + ".read", operationPermission=prefix + ".operations." + operation)
        require(side == "browser" and entries[tool] == expected and entries[tool]["readOnly"] is True)
        require({k: v for k, v in op["x-online-permissions"].items() if k != "sources"} == policy)
        require(op["responses"]["200"]["content"]["application/json"]["schema"] == {"$ref": "#/components/schemas/" + response})
        data = schemas[response]["properties"]["data"]
        if module == "ebm":
            item = "Bill" if view == "bills" else "SummaryRow"
            require("items" in data["required"] and data["properties"]["next"]["type"] == "string" and
                    data["properties"]["items"]["items"] == {"$ref": "#/components/schemas/" + item})
        yield dict(tool=tool, module=module, resource=resource, operation=operation)


def purchase_reads(entries, operations, schemas):
    routes = (("sources", "sources", [], "SourcePage"),
              ("source", "sources/{number}/{item}", ["number", "item"], "Source"),
              ("definition", "definition", [], "Definition"),
              ("numbering", "numbering/{date}", ["date"], "NumberPreview"))
    for name, path, args, response in routes:
        tool = "sup.v_ab." + name
        if tool not in entries:
            continue
        vouchers = ["AA", "AB"] if name in ("sources", "source") else ["AB"]
        resources = ["voucher-type-" + v for v in vouchers]
        entry = dict(tool=tool, module="sup", voucher="AB", routeKey="voucher:AB", readOnly=True,
                     operationId="service." + tool, arguments=args, session="service-self",
                     allPermissions=["permissions.resources." + r + ".read" for r in resources])
        if name == "sources":
            entry["pagination"] = dict(size="limit", cursor=dict(afterItemId="next.itemId", afterVoucherId="next.voucherId"))
        require(entries[tool] == entry and entries[tool]["readOnly"] is True)
        side, method, actual, op = operations[entry["operationId"]]
        require((side, method, actual) == ("service", "get", "/api/v1/sup/v_ab/" + path) and "requestBody" not in op)
        policy = dict(action="A", allVouchers=vouchers, creatorFilter="AA" if "AA" in vouchers else None,
                      objectSource="app_voucher_type.obj_id", checks=["activeOperator", "objectLimit", "creatorScope"])
        require({k: v for k, v in op["x-online-permissions"].items() if k != "sources"} == policy)
        require(op["responses"]["200"]["content"]["application/json"]["schema"] == {"$ref": "#/components/schemas/" + response})
        params = {(p["in"], p["name"]): p for p in op["parameters"]}
        for header in ("X-OIT-Client", "X-OIT-Ledger"):
            require(params.pop(("header", header))["required"] is True)
        if name == "sources":
            for key in ("limit", "afterItemId", "afterVoucherId"):
                param = params.pop(("query", key))
                require(not param.get("required") and param["schema"]["maximum"] == (100 if key == "limit" else 2147483647))
            page = schemas[response]["properties"]
            require(set(page["next"]["required"]) == {"voucherId", "itemId"} and
                    page["items"]["items"] == schemas["Source"])
        for key in args:
            param = params.pop(("path", key))
            field, value = {"number": ("maxLength", 20), "item": ("maximum", 2147483647),
                            "date": ("pattern", "^[0-9]{8}$")}[key]
            require(param["required"] is True and param["schema"][field] == value)
        require(not params)
        yield dict(tool=tool, resources=resources)


def purchase_actions(entries, operations):
    # The six writes stay private to the confirmation host.
    prefix = "service.sup.v_ab."
    root = "/api/v1/sup/v_ab"
    require(operations[prefix + "posting"][:3] == ("service", "get", root + "/{id}/posting"))
    actions = {"create-from-aa": "ABSTU", "edit": "A", "send": "A", "withdraw": "A",
               "approve": "ABSTUC", "unapprove": "ABSTUD"}
    for phase in ("permission", "result"):
        check = operations[prefix + phase + "s"][3]
        request = check["requestBody"]["content"]["application/json"]["schema"]
        response = check["responses"]["200"]["content"]["application/json"]["schema"]
        require(set(request["required"]) == {"action", "number", "sourceNumber", "sourceId", "sourceItemId"})
        require(response["required"] == ["verified"] and response["properties"]["verified"]["enum"] == [phase])
        require(set(request["properties"]["action"]["enum"]) == set(actions))
    require(len(entries) == len(actions) and {e["action"] for e in entries} == set(actions))
    for e in entries:
        action = e["action"]
        create, edit = action == "create-from-aa", action == "edit"
        args = ["number", "date", "sourceNumber", "sourceItemId", "quantity"] if create else ["id", "baseline"]
        if edit:
            args.append("quantity")
        require(e == dict(action=action, arguments=args, permissionOperation=prefix+"permissions", resultOperation=prefix+"results", module="sup",
                          lookupOperation=prefix+"by-number", postingOperation=prefix+"posting",
                          operationId=prefix+action, readOnly=False, requiresConfirmation=True,
                          routeKey="voucher:AB", session="service-self", source="AA",
                          tool="sup.v_ab."+action, voucher="AB"))
        side, method, path, op = operations[e["operationId"]]
        tail = "" if create else "/{id}" if edit else "/{id}/" + action
        require((side, method, path) == ("service", "put" if edit else "post", root+tail))
        policy = op["x-online-permissions"]
        require(policy["requiredActions"] == {"AA": "A", "AB": actions[action]})
        require(policy.get("anyOfActions") == ({"AB": "BU"} if actions[action] == "A" else None))
        yield action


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
                   hostOperations=index.get("hostOperations", {}),
                   tool=tool["tool"], limit=number["maxLength"])
    if "onlineActions" in index:
        summary["checks"] = list(purchase_actions(index["onlineActions"], operations))
    if "onlineTools" in index:
        entries = {e["tool"]: e for e in index["onlineTools"]}
        require(len(entries) == len(index["onlineTools"]))
        summary["reads"] = list(browser_reads(entries, operations, docs["browser"]["components"]["schemas"]))
        summary["purchase"] = list(purchase_reads(entries, operations, docs["service"]["components"]["schemas"]))
        summary["payables"] = payables(entries["rep_ds.ds_012.query"], operations, docs["browser"])
    if report is not None:
        bound = {"browser." + r["tool"]: r["tool"] for r in summary.get("reads", [])}
        bound.update({"service." + r["tool"]: r["tool"] for r in summary.get("purchase", [])})
        if "payables" in summary:
            ds = summary["payables"]["tool"]
            for action in ("initialize", "query", "results"):
                bound["browser." + ds.rsplit(".", 1)[0] + "." + action] = ds
        report["closed"] = []
        for route, row in report["operations"].items():
            if row["operationId"] in bound:
                row["onlineTool"] = bound[row["operationId"]]
            elif row["operationId"] in {"service.sup.v_ab.permissions", "service.sup.v_ab.results"} and summary.get("checks"):
                row["trustedCheck"] = True
            elif row["mapping"] == "unmapped":
                report["closed"].append(route)
    else:
        root = "/api/v1/" + tool["module"] + "/" + tool["object"]
        reads = {"query": [], "get": []}
        for suffix, tail in (("list", ""), ("by-id", "/{id}"), ("by-number", "/by-number/{number}")):
            name = "browser." + tool["module"] + "." + tool["object"] + "." + suffix
            if any(name == "browser." + item["tool"] for item in summary.get("reads", [])):
                continue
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
