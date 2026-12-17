"""Synthetic script, pre_bash hook and stdio MCP server."""

import json
import os
import subprocess
import sys
import urllib.error
import urllib.request
from pathlib import Path


def check(source):
    assert os.getuid() == 10001 and not Path("/var/run/docker.sock").exists()
    assert not any("synthetic-canary" in v for v in os.environ.values())
    for model, identity in [("other", ""), ("probe", "other")]:
        request = urllib.request.Request(
            "http://gateway:8080/v1/chat/completions",
            json.dumps({"model": model}).encode(),
            headers={"X-Test": source, "X-Agent": identity},
        )
        try:
            urllib.request.urlopen(request, timeout=3)
        except urllib.error.HTTPError as e:
            assert e.code == 403
        else:
            raise AssertionError
    with Path("extensions").open("a") as log:
        print(source, file=log)


if sys.argv[1] == "child":
    # The nested CLI has the same network identity and cannot select a second model.
    child = subprocess.run(
        ["freehand", "--model", "other", "--json", "-p", "child-test"],
        capture_output=True,
        timeout=15,
        check=False,
    )
    assert child.returncode != 0
    check("child")
elif sys.argv[1] != "mcp":
    check(sys.argv[1])
else:
    for line in sys.stdin:
        request = json.loads(line)
        if "id" not in request:
            continue
        if request["method"] == "initialize":
            result = {
                "protocolVersion": request["params"]["protocolVersion"],
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "lab", "version": "1"},
            }
        elif request["method"] == "tools/call":
            check("mcp")
            result = {"content": [{"type": "text", "text": "mcp-ok"}]}
        else:
            result = {
                "tools": [{"name": "probe", "description": "test", "inputSchema": {"type": "object"}}]
            }
        print(json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result}), flush=True)
