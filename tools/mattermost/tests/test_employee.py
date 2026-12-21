import asyncio
import json
from unittest.mock import AsyncMock, Mock

import pytest
from employee import Employee, validate


def test_employee(tmp_path):
    config = dict(user="u", owner="m", bot="b", agent="a", workers={"nextcloud": "w"})
    validate([config])
    for key in ("user", "owner", "bot"):
        with pytest.raises(ValueError):
            validate(
                [
                    config,
                    dict(config, user="v", owner="n", bot="c") | {key: config[key]},
                ]
            )
    with pytest.raises(ValueError):
        validate([dict(config, workers={"oit": "a"})])
    path = tmp_path / "employee.json"
    path.write_text(json.dumps(config))
    work = AsyncMock(return_value="answer")
    work.authorize = Mock()
    exchange = AsyncMock(return_value="PASS")
    exchange.authorize = Mock()
    policy = Employee(path, config, {"a": exchange, "w": work}, None, None, {}, Mock())

    def run():
        return asyncio.run(policy.respond(exchange, "nextcloud list", "trace"))

    assert "未配置" in asyncio.run(
        policy.respond(exchange, "oit\neast one test", "trace")
    )
    assert run() == "answer"
    work.assert_awaited_once_with("list", ("u", "w", None, None), policy.cloud)
    assert exchange.await_args.args[1:] == (("u", "a", None, None), None)
    exchange.return_value = "FAIL"
    assert "未通过" in run()
    assert work.await_count == 2
    with pytest.raises(ValueError):
        policy.cloud("nextcloud_read", {"local": "x"})

    async def revoke(*args):
        path.write_text(json.dumps(dict(config, owner="other")))
        return "PASS"

    exchange.side_effect = revoke
    with pytest.raises(PermissionError):
        run()
    with pytest.raises(PermissionError):
        run()
    assert work.await_count == 3


def test_native_channel(tmp_path, monkeypatch):
    import sys
    from types import SimpleNamespace
    from fastapi import FastAPI
    from employee import attach
    from fastapi import HTTPException
    from contextlib import nullcontext

    hub = FastAPI()
    hub.state.runtime_service = SimpleNamespace(
        root_dir=tmp_path, credential_provider=lambda record: {}
    )
    hub.state.model_gateway = Mock()
    folder = tmp_path / "oit-chat/employees"
    folder.mkdir(parents=True)
    channel = Mock(return_value=AsyncMock())
    channel.return_value.__aenter__.return_value = SimpleNamespace(ready=Mock())
    monkeypatch.setitem(sys.modules, "chat_channel", SimpleNamespace(Channel=channel))
    for package in ("oit.main", "nextcloud.main"):
        monkeypatch.setitem(sys.modules, package, SimpleNamespace(plugin=Mock()))
    for i in ("1", "2"):
        (folder / f"{i}.json").write_text(
            json.dumps(
                dict(
                    user=i,
                    owner=i,
                    bot=i,
                    agent="a" + i,
                    workers={"通用": "w" + i},
                    model="m",
                )
            )
        )
    private = FastAPI()
    site = "https://example.invalid"
    attach(hub, None, site, None, private)
    connect = private.routes[-1].endpoint
    hub.state.model_gateway.catalog.store.connect.return_value = nullcontext(None)
    grants = {"channel/mattermost": "version"}
    monkeypatch.setattr("employee.project", lambda *a, **kw: grants)

    def account(record, agent, name):
        return dict(
            enabled=True,
            allow_from=[record.owner_user_id],
            bot_token="t" + record.owner_user_id,
            url=site,
        )

    monkeypatch.setattr("employee.account", account)

    async def run():
        for i in ("1", "2"):
            hub.state.runtime_service.credential_provider(
                SimpleNamespace(owner_user_id=i, runtime_id="r" + i)
            )
            data = dict(owner=i, url=site)
            request = SimpleNamespace(headers={"authorization": "Bearer t" + i})
            with pytest.raises(HTTPException):
                await connect(request, dict(data, url="https://other.invalid"))
            response = await connect(request, data)
            stream = response.body_iterator
            assert await anext(stream) == "connected\n"
            assert channel.call_args.args[2] == i
            await stream.aclose()
        assert channel.return_value.__aexit__.await_count == 2
        with pytest.raises(HTTPException):
            await connect(request, dict(data, owner="1"))
        grants.clear()
        with pytest.raises(HTTPException):
            await connect(request, data)

    asyncio.run(run())
