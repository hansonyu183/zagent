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
    worker = Mock(side_effect=None)
    work = AsyncMock(return_value="answer")
    work.authorize = worker
    exchange = AsyncMock(return_value="PASS")
    exchange.authorize = Mock()
    policy = Employee(path, config, {"a": exchange, "w": work}, None, None, {})

    def run():
        return asyncio.run(policy.respond(exchange, "nextcloud list"))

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
