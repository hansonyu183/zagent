"""On-demand Unix socket service on the trusted Docker host."""

import json
import socketserver
import subprocess


def read(context, *args):
    return json.loads(subprocess.check_output(
        ["docker", "--context", context, "exec", *args], timeout=10
    ))


def nextcloud(context, container):
    def cloud(*args):
        return read(context, "-u", "www-data", container,
                    "php", "occ", "user:list", "--output=json", "--limit=0", *args)

    disabled = set(cloud("--disabled"))
    return {k: v for k, v in dict(cloud()).items() if k not in disabled}


def mattermost(context, container):
    chat = read(context, container, "/mattermost/bin/mmctl", "--local",
                "--json", "user", "list", "--active", "--all")
    return {u["id"]: u["username"] for u in chat if not u.get("is_bot")}


class Directory(socketserver.StreamRequestHandler):
    timeout = 5

    def handle(self):
        system = self.rfile.readline(32)
        if system == b"nextcloud\n":
            data = nextcloud(*self.server.nextcloud)
        elif system == b"mattermost\n":
            data = mattermost(*self.server.mattermost)
        else:
            return
        self.wfile.write(json.dumps(data).encode() + b"\n")
