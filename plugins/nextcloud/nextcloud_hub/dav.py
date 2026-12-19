import base64
import re
from urllib.parse import quote, unquote, urlsplit

import httpx
from defusedxml.ElementTree import ParseError, fromstring


class Stop(Exception):
    def __init__(self, reason, status="failed"):
        self.result = {"status": status, "reason": reason}


def path(value):
    if value == "/":
        return value
    if (
        not value.startswith("/")
        or any(p in ("", ".", "..") for p in value[1:].split("/"))
        or re.search(r"[\\\x00-\x1f]", value)
    ):
        raise Stop("请使用本人文件空间的绝对路径")
    return value


def check(r):
    if r.status_code == 401:
        raise Stop("授权无效，请重新绑定", "denied")
    if r.status_code == 403:
        raise Stop("无权执行", "denied")
    if r.status_code in (405, 501):
        raise Stop("服务不支持该操作", "unsupported")
    if not r.is_success:
        raise Stop(f"WebDAV HTTP {r.status_code}")


PROPS = b'<propfind xmlns="DAV:"><prop><resourcetype/><getcontentlength/><getlastmodified/><getetag/></prop></propfind>'


class Dav:
    def __init__(self, transport, url, account, password):
        if not account or "/" in account or ":" in account or not password:
            raise Stop("绑定参数无效")
        self.root = url + "/remote.php/dav/files" + quote(path("/" + account))
        self.prefix = unquote(urlsplit(self.root).path)
        self.transport = transport
        self.auth = "Basic " + base64.b64encode(f"{account}:{password}".encode()).decode()

    def request(self, method, p, body=b"", **headers):
        # Direct transport avoids httpx INFO logging of private DAV URLs.
        req = httpx.Request(
            method,
            self.root + quote(p),
            content=body,
            headers={"Authorization": self.auth, **headers},
            extensions={"timeout": httpx.Timeout(20).as_dict()},
        )
        r = self.transport.handle_request(req)
        try:
            r.read()
            return r
        finally:
            r.close()

    def props(self, p, children=False):
        r = self.request(
            "PROPFIND", p, PROPS, Depth=str(int(children)), **{"Content-Type": "application/xml"}
        )
        if r.status_code == 404:
            return None, []
        check(r)
        current = None
        entries = []
        try:
            nodes = fromstring(r.content).findall("{DAV:}response")
        except ParseError:
            raise Stop("属性响应格式错误") from None
        for node in nodes:
            name = unquote(urlsplit(node.findtext("{DAV:}href")).path).rstrip("/")
            if name != self.prefix and not name.startswith(self.prefix + "/"):
                raise Stop("服务返回越界路径")
            key = path(name[len(self.prefix) :] or "/")
            props = {}
            for group in node.findall("{DAV:}propstat"):
                if " 200 " in group.findtext("{DAV:}status", ""):
                    props.update(
                        {item.tag.removeprefix("{DAV:}"): item for item in group.find("{DAV:}prop")}
                    )
            folder = props["resourcetype"].find("{DAV:}collection") is not None
            row = {
                "path": key,
                "directory": folder,
                "version": props["getetag"].text if "getetag" in props else None,
                "modified": props["getlastmodified"].text,
                "size": None if folder else int(props["getcontentlength"].text),
            }
            if key == p:
                current = row
            elif children and (key.rsplit("/", 1)[0] or "/") == p:
                entries.append(row)
            else:
                raise Stop("目录响应不一致")
        if not current:
            raise Stop("属性响应不完整")
        return current, sorted(entries, key=lambda x: x["path"])

    def run(self, action, args):
        p = path(args["path"])
        if action == "list":
            item, entries = self.props(p, True)
            if not item:
                raise Stop("路径不存在")
            return {"status": "success", "item": item, "entries": entries}
        if action == "read":
            data, version = self.get(p)
            if "local" in args:
                return {
                    "status": "success",
                    "version": version,
                    "content": base64.b64encode(data).decode(),
                }
            try:
                return {"status": "success", "version": version, "text": data.decode()}
            except UnicodeDecodeError:
                raise Stop("非 UTF-8 文本，请用 local 下载") from None
        if action == "search":
            query = args["query"].casefold()
            offset = skip = args.get("offset", 0)
            if not query or not isinstance(skip, int) or skip < 0:
                raise Stop("搜索参数无效")
            todo = [p]
            found: list[dict] = []
            while todo:
                folder, rows = self.props(todo.pop(), True)
                if not folder or not folder["directory"]:
                    raise Stop("搜索目录不存在")
                for row in rows:
                    if row["directory"]:
                        todo.append(row["path"])
                    elif query in row["path"].rsplit("/", 1)[1].casefold():
                        if skip:
                            skip -= 1
                        elif len(found) == 50:
                            return {
                                "status": "success",
                                "entries": found,
                                "offset": offset + len(found),
                            }
                        else:
                            found.append(row)
            return {"status": "success", "entries": found}
        raise Stop("不支持的操作")

    def get(self, p):
        r = self.request("GET", p)
        check(r)
        version = r.headers.get("etag")
        if r.status_code != 200 or not version:
            raise Stop("无法读取完整文件或版本")
        return r.content, version
