"""Run once against a fresh isolated Team Edition instance on loopback."""

import asyncio
import json
import secrets
import tempfile
from pathlib import Path
from types import SimpleNamespace

import httpx
from assistant_model import PublicModel
from chat_channel import Channel


async def smoke():
    url = "http://127.0.0.1:18065"
    async with httpx.AsyncClient(base_url=url + "/api/v4/", trust_env=False) as api:

        async def post(path, body):
            return (await api.post(path, json=body)).raise_for_status().json()

        password = secrets.token_hex(20) + "Z!"

        async def user(name):
            return (
                await post(
                    "users",
                    dict(username=name, password=password, email=name + "@example.org"),
                )
            )["id"]

        owner = await user("tester")
        login = await api.post(
            "users/login", json=dict(login_id="tester", password=password)
        )
        api.headers["Authorization"] = (
            "Bearer " + login.raise_for_status().headers["Token"]
        )
        api.cookies.clear()
        team = (
            await post("teams", dict(name="testing", display_name="Testing", type="O"))
        )["id"]
        group = (
            await post(
                "channels",
                dict(team_id=team, name="trial", display_name="Trial", type="P"),
            )
        )["id"]

        async def create_bot(name):
            bot = (await post("bots", dict(username=name)))["user_id"]
            token = (await post(f"users/{bot}/tokens", dict(description="trial")))[
                "token"
            ]
            await post(f"teams/{team}/members", dict(team_id=team, user_id=bot))
            await post(f"channels/{group}/members", dict(user_id=bot))
            return bot, token

        bot, token = await create_bot("helper")
        dm = (await post("channels/direct", [owner, bot]))["id"]

        async def say(text, root="", channel=group):
            return (
                await post(
                    "posts", dict(channel_id=channel, message=text, root_id=root)
                )
            )["id"]

        seen = []

        def complete(request):
            body = json.loads(request.content)
            assert set(body) == {"model", "messages"}
            (msg,) = body["messages"]
            assert msg["role"] == "user"
            seen.append(msg["content"])
            result = dict(
                choices=[dict(message=dict(content="reply-" + msg["content"]))]
            )
            return httpx.Response(200, json=result)

        client = httpx.AsyncClient(
            base_url="https://model.invalid", transport=httpx.MockTransport(complete)
        )
        model = PublicModel(client, "public")

        async def check(root, reply):
            async with asyncio.timeout(12):
                while True:
                    posts = (
                        (await api.get(f"posts/{root}/thread"))
                        .raise_for_status()
                        .json()["posts"]
                    )
                    if any(
                        p["message"] == reply
                        and p["user_id"] == bot
                        and p["root_id"] == root
                        and p["channel_id"] == group
                        for p in posts.values()
                    ):
                        return
                    await asyncio.sleep(0.1)

        async def reconnect_and_lose_receipt(channel):
            await channel.platform._ws.close()
            async with asyncio.timeout(15):
                await asyncio.sleep(0.3)
                await channel.ready.wait()
            send = channel.platform.send_parts

            async def lost(*args):
                await send(*args)
                raise TimeoutError

            channel.platform.send_parts = lost

        with tempfile.TemporaryDirectory() as state:
            channel = Channel(url, token, bot, Path(state), model)
            async with channel:
                await say("private", channel=dm)
                await say("history")
                await say("@helper-extra similar")
                root = await say("@helper first")
                await check(root, "reply-first")
                await say("thread secret", root)
                await reconnect_and_lose_receipt(channel)
                second = await say("@helper second", root)
                await check(root, "reply-second")
            async with Channel(url, token, bot, Path(state), model) as restarted:
                for source in (root, second):
                    await restarted.receive(
                        dict(channel=group, post_id=source, sender=owner)
                    )
                replies = (await api.get(f"posts/{root}/thread")).json()["posts"]
                assert sum(p["user_id"] == bot for p in replies.values()) == 2
            assert seen == ["first", "second"], seen
            print("public WS, REST, model input, thread OK")

        await client.aclose()
        other = await user("someone")
        await post(f"teams/{team}/members", dict(team_id=team, user_id=other))
        assistant, key = await create_bot("personal")
        private = (await post("channels/direct", [owner, assistant]))["id"]

        async def respond(model, text, trace):
            assert len(trace) == 16
            seen.append(text)
            return "personal reply"

        with tempfile.TemporaryDirectory() as state:
            policy = SimpleNamespace(owner=owner, respond=respond)
            async with Channel(
                url, key, assistant, Path(state), model, personal=policy
            ) as personal_channel:
                await say("@personal group")
                async with httpx.AsyncClient(
                    base_url=url + "/api/v4/", trust_env=False
                ) as outsider:
                    login = await outsider.post(
                        "users/login", json=dict(login_id="someone", password=password)
                    )
                    outsider.headers["Authorization"] = (
                        "Bearer " + login.raise_for_status().headers["Token"]
                    )
                    outsider.cookies.clear()
                    wrong = (
                        (
                            await outsider.post(
                                "channels/direct", json=[other, assistant]
                            )
                        )
                        .raise_for_status()
                        .json()["id"]
                    )
                    (
                        await outsider.post(
                            "posts", json=dict(channel_id=wrong, message="wrong")
                        )
                    ).raise_for_status()
                    ordinary = (
                        (await outsider.post("channels/direct", json=[owner, other]))
                        .raise_for_status()
                        .json()["id"]
                    )
                    (
                        await outsider.post(
                            "posts", json=dict(channel_id=ordinary, message="ordinary")
                        )
                    ).raise_for_status()
                    assert any(
                        p["message"] == "ordinary"
                        for p in (await api.get(f"channels/{ordinary}/posts"))
                        .json()["posts"]
                        .values()
                    )
                await reconnect_and_lose_receipt(personal_channel)
                source = await say("owner", channel=private)
                async with asyncio.timeout(10):
                    while True:
                        posts = (await api.get(f"channels/{private}/posts")).json()[
                            "posts"
                        ]
                        if any(
                            p["user_id"] == assistant
                            and p["message"] == "personal reply"
                            for p in posts.values()
                        ):
                            break
                        await asyncio.sleep(0.1)
            async with Channel(
                url, key, assistant, Path(state), model, personal=policy
            ) as restarted:
                await restarted.receive(
                    dict(channel=private, post_id=source, sender=owner)
                )
            assert seen == ["first", "second", "owner"], seen
            print("owner only, ordinary chat, replay OK")


if __name__ == "__main__":
    asyncio.run(smoke())
