"""Run inside the trusted single-worker OIT Hub, sharing its Control instance."""

import asyncio
import json
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from oit_hub.catalog import require
from oit_hub.control import Control


@dataclass(frozen=True)
class Personal:
    owner: str
    user: str
    agent: str
    control: Control
    directory_session: Callable
    binding: Path

    async def respond(self, model, text):
        parts = text.split(maxsplit=3)
        require(
            len(parts) == 4 and parts[0] == "oit", "请逐条指定 oit 账套 操作员 问题"
        )
        _, ledger, operator, question = parts

        def checked(name=None, args=None):
            with self.control.chat_scope(
                self.user, ledger, operator, self.owner, self.directory_session
            ):
                current = json.loads(self.binding.read_bytes())
                require(current["owners"] == [[self.user, self.agent, self.owner]])
                selections = current["selections"]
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
            await asyncio.to_thread(checked)
            return answer
        finally:
            active = False
