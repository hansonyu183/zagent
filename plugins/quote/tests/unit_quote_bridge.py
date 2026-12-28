"""个人报价桥只传运行时凭据与参数，不传自报身份或企业配置。"""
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

    os.environ["QUOTE_BRIDGE_TOKEN"] = "temporary-synthetic-quote-token"
    os.environ["QWENPAW_TENANT_ID"] = "personal-clerk-a"
    os.environ["QWENPAW_RUNTIME_ID"] = "runtime-quote-a"
    handler = make_bridge_handler(
        "quote_list", transport=httpx.MockTransport(center), socket_path="unused.sock",
    )
    context = SimpleNamespace(identity=SimpleNamespace(user_id="forged-personal-identity"))
    result = await handler(context, {"status": "pending"})
    request = seen[0]
    assert json.loads(request.content) == {
        "tenant": "personal-clerk-a", "runtime": "runtime-quote-a",
        "name": "quote_list", "arguments": {"status": "pending"},
    }
    assert request.headers["Authorization"] == "Bearer temporary-synthetic-quote-token"
    assert not result.is_error and json.loads(result.content[0].text) == {"drafts": []}

    def bad_response(_request):
        return httpx.Response(200, json={"unexpected": True})

    handler = make_bridge_handler(
        "quote_list", transport=httpx.MockTransport(bad_response), socket_path="unused.sock",
    )
    result = await handler(context, {})
    assert result.is_error and json.loads(result.content[0].text) == {"error": "hub_unavailable"}
    print("QUOTE PERSONAL BRIDGE: PASS")


if __name__ == "__main__":
    asyncio.run(main())
