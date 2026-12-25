"""个人桥接只传运行时凭据和工具参数，不传用户自报身份或企业凭证。"""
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
        return httpx.Response(200, json={
            "result": {"items": [], "next_cursor": None}, "is_error": False,
        })

    os.environ["WECOM_BRIDGE_TOKEN"] = "temporary-synthetic-bridge-token"
    os.environ["QWENPAW_TENANT_ID"] = "personal-hub-b"
    os.environ["QWENPAW_RUNTIME_ID"] = "runtime-b-synth"
    handler = make_bridge_handler(
        "wecom_search", transport=httpx.MockTransport(center), socket_path="unused-synth.sock",
    )
    context = SimpleNamespace(identity=SimpleNamespace(user_id="forged-personal-identity"))
    result = await handler(context, {"keyword": "SYNTH-HUB"})
    request = seen[0]
    payload = json.loads(request.content)
    assert payload == {
        "tenant": "personal-hub-b", "runtime": "runtime-b-synth", "name": "wecom_search",
        "arguments": {"keyword": "SYNTH-HUB"},
    }
    assert "identity" not in payload and "source_token" not in payload and "archive_secret" not in payload
    assert request.headers["Authorization"] == "Bearer temporary-synthetic-bridge-token"
    assert result.is_error is False
    assert json.loads(result.content[0].text) == {"items": [], "next_cursor": None}

    # 由独立 MockTransport 返回结构错误；个人端只给固定连接错误，不透传内部数据。
    def bad_response(_request):
        return httpx.Response(200, json={"unexpected": True})

    handler = make_bridge_handler(
        "wecom_search", transport=httpx.MockTransport(bad_response), socket_path="unused-synth.sock",
    )
    result = await handler(context, {})
    assert result.is_error is True
    assert json.loads(result.content[0].text) == {"error": "hub_unavailable"}
    print("PERSONAL BRIDGE: PASS")


if __name__ == "__main__":
    asyncio.run(main())
