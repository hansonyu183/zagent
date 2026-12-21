import asyncio

import httpx


SOCKET = "__HUB_SOCKET__"


class EmployeeDriver:
    """The native worker owns the lifetime of one private Hub subscription."""

    def bind(self, context):
        self.context = context

    async def start(self, config):
        (owner,) = config["allow_from"]
        self.task = asyncio.create_task(self.watch(owner, config))

    async def watch(self, owner, config):
        async with httpx.AsyncClient(
            transport=httpx.AsyncHTTPTransport(uds=SOCKET), trust_env=False, timeout=30
        ) as client:
            while True:
                try:
                    async with client.stream(
                        "POST",
                        "http://localhost/mattermost/connect",
                        headers={"Authorization": "Bearer " + config["bot_token"]},
                        json={"owner": owner, "url": config["url"]},
                    ) as response:
                        response.raise_for_status()
                        async for state in response.aiter_lines():
                            await self.context.set_platform_state(state)
                except httpx.HTTPError:
                    pass
                await self.context.set_platform_state("failed")
                await asyncio.sleep(5)

    async def stop(self):
        self.task.cancel()
        await asyncio.gather(self.task, return_exceptions=True)
