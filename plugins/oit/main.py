"""Personal runtime. No OIT credentials or user-selectable identity."""

import json
import os

import httpx
from qwenpaw.plugins.tools import ToolResult, ToolSpec


def handler(name):
    async def invoke(call, arguments):
        try:
            transport = httpx.AsyncHTTPTransport(uds=os.environ["OIT_BRIDGE_SOCKET"])
            async with httpx.AsyncClient(
                transport=transport, timeout=45, trust_env=False
            ) as client:
                response = await client.post(
                    "http://localhost/oit/tool",
                    headers={"Authorization": "Bearer " + os.environ["OIT_BRIDGE_TOKEN"]},
                    json={
                        "name": name,
                        "arguments": arguments,
                        "tenant": os.environ["QWENPAW_TENANT_ID"],
                        "runtime": os.environ["QWENPAW_RUNTIME_ID"],
                    },
                )
                response.raise_for_status()
                return ToolResult.text(json.dumps(response.json(), ensure_ascii=False))
        except (KeyError, httpx.HTTPError, ValueError):
            return ToolResult.text("无法核验身份或连接 OIT 插件。写入结果未知，请先核实，勿重放。")

    return invoke


class Plugin:
    def register(self, context):
        for name, description, fields, required in [
            (
                "oit_apis",
                '查找本人可用的 OIT 接口。客户报价用 path="/quote" 检索。detail 返回契约结构。',
                dict(keyword="string", module="string", path="string", detail="boolean"),
                [],
            ),
            (
                "oit_call",
                "调用已授权 OIT 相对路径。报价只读，按报价开单须确认后将返回的 data 原样加整数 buckets 作为 values。价格或规格变化需重新报价确认。写入结果不明时禁止重放。",
                dict(method="string", path="string", query="object", body="object"),
                ["method", "path"],
            ),
        ]:
            fields["ledger"] = "string"
            context.register_tool(
                ToolSpec(
                    name=name,
                    description=description,
                    enabled=True,
                    input_schema={
                        "type": "object",
                        "properties": {k: {"type": v} for k, v in fields.items()},
                        "required": required,
                        "additionalProperties": False,
                    },
                    handler=handler(name),
                )
            )


plugin = Plugin()
