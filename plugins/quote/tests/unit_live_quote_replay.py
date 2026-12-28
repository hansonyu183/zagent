"""live_quote_sim 重放分支回归：duplicate 不得绕过草稿状态直接发送。"""
from __future__ import annotations

import asyncio
import json
from pathlib import Path
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import live_quote_sim as sim  # noqa: E402


async def run_case(status: str) -> tuple[dict, list[str]]:
    sent_tools = []

    async def fake_call(_host, name, args, _uid=sim.CLERK):
        if name == "oit_call" and args.get("action") == "find_product":
            return {"candidates": [{"id": "p1", "name": "合成商品A", "unit": "桶"}]}, "", False
        if name == "oit_call" and args.get("action") == "get_price":
            return {"unit_price": 10.5, "price_basis": "oit-stub"}, "", False
        if name == "quote_create":
            assert args["source_msgid"].startswith("msg-replay#")
            return {"status": "duplicate"}, "", False
        if name == "quote_list":
            return {"drafts": [{
                "id": "draft-replay", "roomid": "room-a",
                "source_msgid": "msg-replay#SYNTH-Q-A", "status": status,
            }]}, "", False
        if name == "quote_get":
            return {"draft": {"status": "approved", "text": "审价后报价文本"}}, "", False
        if name == "wecom_send":
            sent_tools.append(name)
            return {"status": "duplicate"}, "", False
        if name == "wecom_send_status":
            return {"status": "sent"}, "", False
        if name == "quote_mark_sent":
            sent_tools.append(name)
            return {"status": "sent"}, "", False
        raise AssertionError(f"unexpected tool: {name}")

    original = sim.call
    sim.call = fake_call
    try:
        rec = {
            "msgid": "msg-replay",
            "payload": json.dumps({"text": "SYNTH-Q-A 合成商品A 3桶 什么价"}),
        }
        result = await sim.agent_handle_message(None, "room-a", sim.scenario_rec(rec, "SYNTH-Q-A"))
        return result, sent_tools
    finally:
        sim.call = original


async def main():
    for status in ("pending", "needs_pricing", "rejected"):
        result, sent_tools = await run_case(status)
        assert result["outcome"] == "duplicate_waiting_review", result
        assert sent_tools == [], (status, sent_tools)
    result, sent_tools = await run_case("sent")
    assert result["outcome"] == "duplicate_replay_ok" and sent_tools == []
    result, sent_tools = await run_case("approved")
    assert result["outcome"] == "duplicate_replay_ok"
    assert sent_tools == ["wecom_send", "quote_mark_sent"], sent_tools
    print("LIVE QUOTE DUPLICATE STATE GATE: PASS")


if __name__ == "__main__":
    asyncio.run(main())
