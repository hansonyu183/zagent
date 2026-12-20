"""Run inside the trusted single-worker OIT Hub, sharing its Control instance."""

import asyncio
from collections.abc import Callable
from dataclasses import dataclass

from oit_hub.catalog import require
from oit_hub.control import Control


@dataclass(frozen=True)
class Personal:
    owner: str
    user: str
    agent: str
    control: Control
    directory_session: Callable
    active_owners: Callable

    def verify(self, ledger, operator):
        with self.control.lock:
            self.check_binding(ledger, operator)

    def check_binding(self, ledger, operator):
        require(self.active_owners() == {(self.user, self.agent, self.owner)})
        rows = [
            r
            for r in self.control.rows
            if r["user"] == self.user and r["ledger"] == ledger
        ]
        require(
            len(rows) == 1
            and rows[0]["operator"] == operator
            and rows[0]["status"] == "active"
        )
        admin_ledger, session = self.directory_session()
        directory = self.control.send(
            admin_ledger, "/_admin/chat/bindings", session, method="GET"
        )
        matches = [
            p
            for p in directory["data"]["bindings"]
            if p["ledgerId"] == ledger and p["operatorId"] == operator
        ]
        require(
            len(matches) == 1
            and matches[0]["state"] == "active"
            and matches[0]["chatUserId"] == self.owner
        )

    async def respond(self, model, text):
        parts = text.split(maxsplit=3)
        require(
            len(parts) == 4 and parts[0] == "/oit", "请逐条指定 /oit 账套 操作员 问题"
        )
        _, ledger, operator, question = parts
        await asyncio.to_thread(self.verify, ledger, operator)
        active = True

        def tool(name, args):
            with self.control.lock:
                require(
                    active
                    and name in ("oit_apis", "oit_call")
                    and args.get("ledger", ledger) == ledger
                )
                self.check_binding(ledger, operator)
                return self.control.tool(self.user, name, dict(args, ledger=ledger))

        try:
            answer = await model(
                question, (self.user, self.agent, ledger, operator), tool
            )
            await asyncio.to_thread(self.verify, ledger, operator)
            return answer
        finally:
            active = False
