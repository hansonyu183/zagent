"""Personal runtime transfers bytes only. Hub owns remote credentials."""
import base64
import hashlib
import json
import logging
import os
import stat
import time
from contextlib import ExitStack
from pathlib import PurePosixPath

import httpx
from qwenpaw.plugins.tools import ToolResult, ToolSpec


def transfer(root, local, data=None):
    path = PurePosixPath(local)
    if path.is_absolute() or ".." in path.parts or not path.name:
        raise ValueError
    with ExitStack() as stack:
        parent = None
        for part in (root, *path.parts[:-1]):
            parent = os.open(part, os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
            stack.callback(os.close, parent)
        flags = (
            os.O_RDONLY | os.O_NONBLOCK if data is None else os.O_WRONLY | os.O_CREAT | os.O_EXCL
        )
        fd = os.open(path.name, flags | os.O_NOFOLLOW, 0o600, dir_fd=parent)
        with os.fdopen(fd, "rb" if data is None else "wb") as file:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                raise ValueError
            if data is None:
                return base64.b64encode(file.read()).decode()
            file.write(base64.b64decode(data, validate=True))


def handler(action):
    async def invoke(call, arguments):
        args = dict(arguments)
        local = args.get("local")
        try:
            if local is not None:
                if action not in ("read", "write"):
                    raise ValueError
                root = call.workspace_ops.directory
                if action == "write":
                    args["content"] = transfer(root, local)
            transport = httpx.AsyncHTTPTransport(uds=os.environ["NC_SOCKET"])
            async with httpx.AsyncClient(
                transport=transport, timeout=90, trust_env=False
            ) as client:
                response = await client.post(
                    "http://localhost/nextcloud/tool",
                    headers={"Authorization": "Bearer " + os.environ["NC_TOKEN"]},
                    json={
                        "tenant": os.environ["QWENPAW_TENANT_ID"],
                        "runtime": os.environ["QWENPAW_RUNTIME_ID"],
                        "action": action,
                        "args": args,
                    },
                )
                response.raise_for_status()
                result = response.json()
            if action == "read" and local is not None and "content" in result:
                transfer(root, local, result.pop("content"))
                result["local"] = local
        except (OSError, ValueError, TypeError):
            result = {"status": "failed", "reason": "工作区文件无效、已存在或读写失败"}
        except (KeyError, httpx.HTTPError):
            result = {"status": "unknown", "reason": "身份或连接无法核实，请先查证，禁止重放"}
        if local is not None:
            logging.getLogger("nextcloud.workspace").info(
                "time=%d tenant=%s action=%s local=%s status=%s",
                time.time(),
                os.getenv("QWENPAW_TENANT_ID"),
                action,
                hashlib.sha256(str(local).encode()).hexdigest()[:16],
                result["status"],
            )
        return ToolResult.text(json.dumps(result, ensure_ascii=False))

    return invoke


class Plugin:
    def register(self, context):
        for action, description, required, optional in [
            ("list", "列目录或查询文件属性", ["path"], []),
            ("search", "在目录子树按文件名包含搜索，传返回的 offset 续查", ["path", "query"], ["offset"]),
            ("read", "读取 UTF-8 文本或下载至工作区相对路径 local（仅新建）", ["path"], ["local"]),
            (
                "write",
                "按 create/update 写 text 或工作区 local。待批准时展示详情，本人批准后原参数附 approval 再执行。未知时禁止重放",
                ["path", "mode"],
                ["local", "text", "approval"],
            ),
            ("mkdir", "新建目录，未知时禁止重放", ["path"], []),
            (
                "move",
                "移动或重命名到 target。待批准时展示详情，本人批准后原参数附 approval 再执行。未知时禁止重放",
                ["path", "target"],
                ["approval"],
            ),
        ]:
            context.register_tool(
                ToolSpec(
                    name="nextcloud_" + action,
                    description=description,
                    enabled=True,
                    input_schema={
                        "type": "object",
                        "properties": {
                            k: {"type": "integer" if k == "offset" else "string"}
                            for k in required + optional
                        },
                        "required": required,
                        "additionalProperties": False,
                    },
                    handler=handler(action),
                )
            )


plugin = Plugin()
