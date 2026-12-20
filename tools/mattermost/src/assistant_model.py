"""Stateless turns using QwenPaw Hub model authorization and accounting."""

import asyncio
import json
from types import SimpleNamespace

from qwenpaw.hub.personal_access import active_templates
from qwenpaw.hub.resources import project


class PublicModel:
    """Dedicated managed model client. No session, memory, agent prompt or tools."""

    def __init__(self, client, model):
        self.client = client
        self.model = model

    async def __call__(self, text):
        result = await self.client.post(
            "/api/hub/model-runtime/v1/chat/completions",
            json=dict(model=self.model, messages=[dict(role="user", content=text)]),
        )
        return result.raise_for_status().json()["choices"][0]["message"]["content"]


class HubModel:
    def __init__(self, gateway, capability, model, plugin=None):
        self.gateway = gateway
        self.capability = capability
        self.model = model
        specs: list = []
        if plugin:
            plugin.register(SimpleNamespace(register_tool=specs.append))
        self.tools = {
            s.name: dict(
                type="function",
                function=dict(
                    name=s.name, description=s.description, parameters=s.input_schema
                ),
            )
            for s in specs
        }

    def authorize(self, uid, agent):
        catalog = self.gateway.catalog
        identity = catalog.authenticate(self.capability())
        if (identity["user_id"], identity["agent_id"]) != (uid, agent):
            raise PermissionError
        if not self.tools:
            return identity, {}
        with catalog.store.connect() as db:
            grants = project(db, agent, versions=True)
        if not any("tool/" + name in grants for name in self.tools):
            raise PermissionError
        return identity, grants

    async def __call__(self, text, context, tool):
        uid, agent, ledger, operator = context
        with self.gateway.catalog.store.connect() as db:
            prompt = active_templates(db, uid)[agent]["prompt"]
        messages = [
            dict(
                role="system",
                content=prompt
                + (f"\n当前账套 {ledger}，操作员 {operator}。" if ledger else ""),
            ),
            dict(role="user", content=text),
        ]
        body = dict(model=self.model, messages=messages)
        for remaining in range(5, -1, -1):
            identity, grants = self.authorize(uid, agent)
            if self.tools:
                body["tools"] = [
                    v for k, v in self.tools.items() if "tool/" + k in grants
                ]
            response = await self.gateway.call(identity, body)
            if response.status_code != 200:
                raise RuntimeError("model unavailable")
            message = json.loads(response.body)["choices"][0]["message"]
            if not message.get("tool_calls"):
                return message["content"]
            if not remaining or not self.tools:
                raise RuntimeError("tool limit")
            messages.append(message)
            for call in message["tool_calls"]:
                _, grants = self.authorize(uid, agent)
                fn = call["function"]
                if fn["name"] not in self.tools or "tool/" + fn["name"] not in grants:
                    raise PermissionError
                result = await asyncio.to_thread(
                    tool, fn["name"], json.loads(fn["arguments"])
                )
                messages.append(
                    dict(
                        role="tool",
                        tool_call_id=call["id"],
                        content=json.dumps(result, ensure_ascii=False),
                    )
                )
