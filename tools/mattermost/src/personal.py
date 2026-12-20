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
    check: Callable

    async def respond(self, model, text, review):
        parts = text.split(maxsplit=3)
        require(
            len(parts) == 4 and parts[0] == "oit", "请逐条指定 oit 账套 操作员 问题"
        )
        _, ledger, operator, question = parts

        def checked(name=None, args=None):
            with self.control.chat_scope(
                self.user, ledger, operator, self.owner, self.directory_session
            ):
                selections = self.check()["selections"]
                require(
                    isinstance(selections, list)
                    and all(choice == [ledger, operator] for choice in selections)
                )
                if name is not None:
                    require(active)
                    return self.control.tool(self.user, name, dict(args, ledger=ledger))

        await asyncio.to_thread(checked)
        active = True

        def tool(name, args):
            require(
                name in ("oit_apis", "oit_call")
                and args.get("ledger", ledger) == ledger
            )
            return checked(name, args)

        try:
            answer = await model(
                question, (self.user, self.agent, ledger, operator), tool
            )
            answer = await review(answer)
            await asyncio.to_thread(checked)
            return answer
        finally:
            active = False
