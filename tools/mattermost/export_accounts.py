"""Export only selectable account IDs and labels from the two local services."""

import argparse
import json
import subprocess
import time


def read(context, *args):
    return json.loads(subprocess.check_output(
        ["docker", "--context", context, "exec", *args], timeout=30
    ))


def export(nextcloud_context, nextcloud_container, chat_context, chat_container):
    def cloud(*args):
        return read(nextcloud_context, "-u", "www-data", nextcloud_container,
                    "php", "occ", "user:list", "--output=json", "--limit=0", *args)

    disabled = set(cloud("--disabled"))
    active = dict(cloud())
    chat = read(chat_context, chat_container, "/mattermost/bin/mmctl", "--local",
                "--json", "user", "list", "--active", "--all")
    return {
        "updated": time.time(),
        "nextcloud": {k: v for k, v in active.items() if k not in disabled},
        "mattermost": {u["id"]: u["username"] for u in chat if not u.get("is_bot")},
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("nextcloud_context", "nextcloud_container", "chat_context", "chat_container"):
        parser.add_argument(name)
    print(json.dumps(export(**vars(parser.parse_args()))))
