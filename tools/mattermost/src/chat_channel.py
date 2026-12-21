"""One trusted worker per Mattermost bot. Never forward enriched channel parts."""

import asyncio
import fcntl
import hashlib
import re
import sqlite3

import anyio
import httpx
from qwenpaw_channel_mattermost.platform import MattermostPlatform


class Channel:
    def __init__(self, url, token, bot, state, model, *, personal=None):
        self.bot = bot
        self.state = state
        self.model = model
        self.personal = personal
        self.ready = asyncio.Event()
        self.api = httpx.AsyncClient(
            base_url=url + "/api/v4/",
            trust_env=False,
            headers={"Authorization": "Bearer " + token},
        )
        self.platform = MattermostPlatform(
            dict(
                url=url,
                bot_token=token,
                media_dir=str(state / "media"),
                thread_follow_without_mention=False,
            ),
            self.receive,
            self.status,
        )

    async def status(self, state):
        if state == "connected":
            self.ready.set()
        else:
            self.ready.clear()

    async def get(self, path):
        return (await self.api.get(path)).raise_for_status().json()

    async def __aenter__(self):
        self.lock = (self.state / (self.bot + ".lock")).open("a")
        self.db = None
        try:
            fcntl.flock(self.lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            me = await self.get("users/me")
            if me["id"] != self.bot or not me.get("is_bot"):
                raise ValueError("wrong bot")
            self.mention = re.compile(
                r"(?<![\w.@-])@" + re.escape(me["username"]) + r"(?![\w.@-])",
                re.IGNORECASE,
            )
            self.db = sqlite3.connect(
                self.state / (self.bot + ".sqlite"), isolation_level=None
            )
            self.db.execute(
                "CREATE TABLE IF NOT EXISTS delivery(source TEXT PRIMARY KEY, reply TEXT)"
            )
            await self.platform.start()
            await asyncio.wait_for(self.ready.wait(), 15)
            return self
        except BaseException:
            await self.__aexit__()
            raise

    async def __aexit__(self, *exc):
        with anyio.CancelScope(shield=True):
            try:
                await self.platform.stop()
            finally:
                await self.api.aclose()
                if self.db:
                    self.db.close()
                self.lock.close()

    async def receive(self, event):
        assert self.db is not None
        source = event["post_id"]
        channel = event["channel"]
        post = await self.get("posts/" + source)
        room = await self.get("channels/" + channel)
        if (
            post["channel_id"] != channel
            or post["user_id"] != event["sender"]
            or post["type"]
            or post["delete_at"]
            or post["edit_at"]
            or post["user_id"] == self.bot
            or room["delete_at"]
        ):
            return True
        text = post["message"].strip()
        root = post.get("root_id", "")
        if self.personal is None:
            if room["type"] not in ("O", "P") or not self.mention.search(text):
                return True
            text = self.mention.sub("", text).strip()
            root = root or source
        elif room["type"] != "D" or post["user_id"] != self.personal.owner:
            return True
        if (
            not text
            or not self.db.execute(
                "INSERT OR IGNORE INTO delivery(source) VALUES (?)", (source,)
            ).rowcount
        ):
            return True
        if self.personal is None:
            answer = await self.model(text)
        else:
            answer = await self.personal.respond(
                self.model, text, hashlib.sha256(source.encode()).hexdigest()[:16]
            )
        if answer:
            receipt = await self.platform.send_parts(
                channel, root, [{"type": "text", "text": answer}]
            )
            self.db.execute(
                "UPDATE delivery SET reply=? WHERE source=?",
                (receipt["message_id"], source),
            )
        return True
