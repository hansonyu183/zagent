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
    policy = Employee(path, config, {"a": exchange, "w": work}, None, None, {})

    def run():
        return asyncio.run(policy.respond(exchange, "nextcloud list"))

    assert "未配置" in asyncio.run(policy.respond(exchange, "oit\neast one test"))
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


def test_lifespan(tmp_path, monkeypatch):
    import sys
    from types import SimpleNamespace
    from fastapi import FastAPI
    from employee import attach

    hub = FastAPI()
    hub.state.runtime_service = SimpleNamespace(
        root_dir=tmp_path, credential_provider=dict
    )
    hub.state.model_gateway = Mock()
    folder = tmp_path / "oit-chat/employees"
    folder.mkdir(parents=True)
    channel = Mock(return_value=AsyncMock())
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
                    token="t",
                )
            )
        )
    attach(hub, None, "https://example.invalid", None)

    async def run():
        async with hub.router.lifespan_context(hub):
            await asyncio.sleep(0)
            assert {x.args[2] for x in channel.call_args_list} == {"1", "2"}
        assert channel.return_value.__aexit__.await_count == 2

    asyncio.run(run())
