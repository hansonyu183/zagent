"""组合中心工厂：OIT、wecom、quote 同 Hub/同 socket 加载且生命周期只执行一次。"""
from __future__ import annotations

import asyncio
import os
import site
import sys
import tempfile
from pathlib import Path
from types import SimpleNamespace

HERE = Path(__file__).resolve().parent
QUOTE_DIR = HERE.parent
PLUGINS_DIR = QUOTE_DIR.parent
REPO_DIR = QUOTE_DIR.parents[1]
WECOM_DIR = PLUGINS_DIR / "wecom"
OIT_DIR = PLUGINS_DIR / "oit"

site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
source = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (source / "src", source):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
for path in (REPO_DIR / "packages", PLUGINS_DIR, QUOTE_DIR, WECOM_DIR, OIT_DIR):
    sys.path.insert(0, str(path))

import httpx  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from qwenpaw.hub.models import RuntimeState  # noqa: E402
from quote_hub.combined import install_quote_stack  # noqa: E402


async def main():
    old_env = dict(os.environ)
    try:
        with tempfile.TemporaryDirectory(prefix="quote-stack-unit-") as tmp:
            root = Path(tmp)
            contracts = root / "contracts"
            contracts.mkdir()  # 未配置 OIT 时也应保留桥接中心；工具返回受控配置错误。
            hub = create_hub_app(root_dir=root / "hub")
            service = hub.state.runtime_service
            records = {}
            service.credential_provider = lambda _record: {
                "QWENPAW_RUNTIME_INTERNAL_TOKEN": "synthetic-internal-runtime-token",
            }
            original_get = service.get
            service.get = lambda rid: records[rid] if rid in records else original_get(rid)

            def runtime_api(request):
                if request.headers.get("X-QwenPaw-Runtime-Token") != "synthetic-internal-runtime-token":
                    return httpx.Response(403)
                return httpx.Response(200, json={"enabled": True, "loaded": True})

            socket_path = root / "stack.sock"
            app = install_quote_stack(
                hub, socket_path, contracts=contracts,
                runtime_transport=httpx.MockTransport(runtime_api),
            )
            try:
                async with app.router.lifespan_context(app):
                    async with httpx.AsyncClient(
                        transport=httpx.ASGITransport(app=app), base_url="http://stack.local",
                    ) as client:
                        login = (await client.post("/api/auth/register", json={
                            "username": "stack-owner", "password": "test-only-password",
                        })).raise_for_status().json()
                        uid = login["user"]["user_id"]
                        record = SimpleNamespace(
                            runtime_id="runtime-stack", tenant_id="personal-" + uid,
                            owner_user_id=uid, state=RuntimeState.RUNNING,
                            host="127.0.0.1", port=18082,
                        )
                        records[record.runtime_id] = record
                        env = service.credential_provider(record)
                        for prefix in ("OIT", "WECOM", "QUOTE"):
                            assert env[f"{prefix}_BRIDGE_SOCKET"] == str(socket_path)
                            assert env[f"{prefix}_BRIDGE_TOKEN"]
                        assert len({
                            env["OIT_BRIDGE_TOKEN"], env["WECOM_BRIDGE_TOKEN"],
                            env["QUOTE_BRIDGE_TOKEN"],
                        }) == 3

                        payload = {
                            "tenant": record.tenant_id, "runtime": record.runtime_id,
                            "name": "oit_apis", "arguments": {"ledger": "ky"},
                        }
                        assert (await client.post("/oit/tool", json=payload)).status_code == 403
                        response = await client.post(
                            "/oit/tool", json=payload,
                            headers={"Authorization": "Bearer " + env["OIT_BRIDGE_TOKEN"]},
                        )
                        assert response.status_code == 200, response.text
                        assert "契约版本" in response.json().get("error", ""), response.json()
                        assert env["OIT_BRIDGE_TOKEN"] not in response.text
                        assert app.state.wecom_control.service.sender._task is not None
                assert app.state.quote_control.store._closed is True
                assert app.state.wecom_control.service.sender._task is None
                print("QUOTE STACK OIT+WECOM+QUOTE LIFECYCLE: PASS")
            except Exception:
                # 生命周期若未进入，避免测试失败后再重复 close 已关闭对象。
                raise
    finally:
        os.environ.clear()
        os.environ.update(old_env)


if __name__ == "__main__":
    asyncio.run(main())
