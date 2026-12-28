"""#221 个人开单桥不传自报用户身份，坏响应安全失败。"""
from __future__ import annotations

import asyncio
import json
import os
import site
import sys
from pathlib import Path
from types import SimpleNamespace

site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))

import httpx  # noqa: E402
from main import make_bridge_handler  # noqa: E402


async def main():
    seen = []

    def center(request):
        seen.append(request)
        return httpx.Response(200, json={"result": {"drafts": []}, "is_error": False})

    os.environ["ORDER_BRIDGE_TOKEN"] = "temporary-synthetic-order-token"
    os.environ["QWENPAW_TENANT_ID"] = "personal-clerk-a"
    os.environ["QWENPAW_RUNTIME_ID"] = "runtime-order-a"
    handler = make_bridge_handler("order_list", transport=httpx.MockTransport(center),
                                  socket_path="unused.sock")
    context = SimpleNamespace(identity=SimpleNamespace(user_id="forged-personal-identity"))
    result = await handler(context, {"status": "pending"})
    request = seen[0]
    assert json.loads(request.content) == {
        "tenant": "personal-clerk-a", "runtime": "runtime-order-a",
        "name": "order_list", "arguments": {"status": "pending"},
    }
    assert request.headers["Authorization"] == "Bearer temporary-synthetic-order-token"
    assert not result.is_error and json.loads(result.content[0].text) == {"drafts": []}

    handler = make_bridge_handler(
        "order_list", transport=httpx.MockTransport(lambda _: httpx.Response(200, json={})),
        socket_path="unused.sock",
    )
    result = await handler(context, {})
    assert result.is_error and json.loads(result.content[0].text) == {"error": "hub_unavailable"}
    print("ORDER PERSONAL BRIDGE: PASS")


if __name__ == "__main__":
    asyncio.run(main())
