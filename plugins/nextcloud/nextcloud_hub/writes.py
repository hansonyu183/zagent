"""One-use, owner-scoped approvals. Recheck both operands on execution."""
import base64
import hashlib
import re
import secrets
from urllib.parse import quote

import httpx

from .dav import Stop, check, path


def strong(item):
    version = item["version"]
    if not version or not re.fullmatch(r'"[!#-~]*"', version):
        raise Stop("缺少可用于条件请求的强 ETag", "unsupported")
    return version


def decide(requests, action, key):
    request = requests.get(key)
    if not request or request["status"] != "pending":
        raise Stop("无有效待批准操作", "denied")
    if action == "reject":
        del requests[key]
        return {"status": "denied"}
    request["status"] = "approved"
    return request


def mutate(dav, action, args, requests, capabilities):
    p = path(args["path"])
    move = action == "move"
    dest = path(args["target"]) if move else p
    if (
        p == "/"
        or dest == "/"
        or (move and (p == dest or dest.startswith(p + "/") or p.startswith(dest + "/")))
    ):
        raise Stop("无效的源或目标")
    previous = None
    if "approval" in args:
        key = args["approval"]
        if requests.get(key, {}).get("status") != "approved":
            raise Stop("批准无效、未取得或已使用", "denied")
        previous = requests.pop(key)
    body = b""
    intent = {"action": action, "target": dest}
    headers = {}
    if move:
        source = dav.props(p)[0]
        if not source:
            raise Stop("源不存在", "conflict")

        headers["Destination"] = dav.root + quote(dest)
        intent.update(source=p, source_version=source["version"], directory=source["directory"])
        method = "MOVE"
    elif action == "write":
        mode = args["mode"]
        if mode not in ("create", "update") or ("local" in args) == ("text" in args):
            raise Stop("请指定 create/update 和唯一内容来源")
        body = (
            args["text"].encode()
            if "text" in args
            else base64.b64decode(args["content"], validate=True)
        )
        intent.update(
            mode=mode,
            source=args.get("local", "文本"),
            size=len(body),
            sha256=hashlib.sha256(body).hexdigest(),
        )
        method = "PUT"
    else:
        method = "MKCOL"
    if previous and any(previous.get(k) != v for k, v in intent.items()):
        raise Stop("批准与本次操作或来源不符", "denied")
    target = dav.props(dest)[0]

    def prompt(item, conflict=False):
        if method == "MKCOL" or (method == "PUT" and item["directory"]):
            raise Stop("目标已存在，无法替换目录", "conflict")
        key = secrets.token_urlsafe(24)
        request = dict(
            **intent,
            approval=key,
            version=strong(item),
            impact="替换整个目录及其内容" if item["directory"] else "覆盖文件",
            status="pending",
        )
        requests[key] = request
        return {**request, "conflict": conflict}

    if target:
        if not previous or target["version"] != previous["version"]:
            return prompt(target, bool(previous))
    elif previous or (method == "PUT" and mode == "update"):
        raise Stop("目标已不存在，请核实", "conflict")
    capability = method + ("_replace" if target else "_create")
    if capability not in capabilities:
        raise Stop("未确认服务端原子条件能力 " + capability, "unsupported")
    if move:
        if (
            target
            and (source["directory"] or target["directory"])
            and "MOVE_collection_replace" not in capabilities
        ):
            raise Stop("服务无法原子校验目录版本", "unsupported")
        if not source["directory"] or target:
            headers["If-Match"] = strong(source)
        headers["Overwrite"] = "T" if target else "F"
        if target:
            headers["If"] = f'<{headers["Destination"]}> ([{target["version"]}])'
        if not source["directory"]:
            body, etag = dav.get(p)
            if etag != source["version"]:
                raise Stop("源版本已变化", "conflict")
    elif target:
        headers["If-Match"] = target["version"]
    else:
        headers["If-None-Match"] = "*"
    try:
        r = dav.request(method, p, b"" if move else body, **headers)
    except httpx.HTTPError:
        r = None
    if r is not None and r.status_code in (409, 412, 405):
        latest = dav.props(dest)[0]
        if latest and (not target or latest["version"] != target["version"]):
            return prompt(latest, True)
        raise Stop("条件冲突或操作不支持", "conflict")
    if r is not None and (r.status_code < 500 or r.status_code == 501):
        check(r)
    recovered = r is None or not r.is_success
    try:
        item = dav.props(dest)[0]
        if not item:
            raise Stop("未找到目标")
        if move and dav.props(p)[0]:
            raise Stop("源仍存在")
        directory = method == "MKCOL" or (move and source["directory"])
        if item["directory"] != directory:
            raise Stop("类型不一致")
        if not directory:
            data, etag = dav.get(dest)
            if (
                data != body
                or (target and recovered and etag == target["version"])
                or etag != strong(item)
                or (r is not None and r.headers.get("etag", etag) != etag)
            ):
                raise Stop("内容或版本不一致")
        elif recovered:
            raise Stop("无法确认目录身份")
        return {"status": "success", "verified": item, "recovered": recovered}
    except (Stop, httpx.HTTPError, KeyError, ValueError, TypeError, AttributeError) as e:
        reason = e.result["reason"] if isinstance(e, Stop) else "无法读取目标状态"
        raise Stop(reason + "，写入结果未知，禁止重放", "unknown") from None
