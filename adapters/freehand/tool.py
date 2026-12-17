"""Run serve under toolhost -sandbox. Clients share that sandbox's identity."""

import json
import select
import socket
import sys

# Linux abstract sockets live in the sandbox network namespace.
ADDRESS = "\0zagent-tool"


def serve():
    with socket.socket(socket.AF_UNIX) as listener:
        listener.bind(ADDRESS)
        listener.listen()
        while sys.stdin not in select.select([sys.stdin, listener], [], [])[0]:
            client, _ = listener.accept()
            with client, client.makefile("rb") as stream:
                client.settimeout(5)
                try:
                    request = stream.readline(65536)
                    if not request.endswith(b"\n") or not isinstance(json.loads(request), dict):
                        continue
                    sys.stdout.buffer.write(request)
                    sys.stdout.buffer.flush()
                    response = sys.stdin.buffer.readline()
                    if not response:
                        return
                    client.sendall(response)
                except (ValueError, TimeoutError, ConnectionError):
                    continue


def call():
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(30)
        client.connect(ADDRESS)
        client.sendall(sys.stdin.buffer.readline().rstrip(b"\n") + b"\n")
        with client.makefile("rb") as stream:
            response = stream.readline()
            if not response:
                sys.exit(1)
            sys.stdout.buffer.write(response)
            if json.loads(response)["code"] != 200:
                sys.exit(1)


if __name__ == "__main__":
    if sys.argv[1:] == ["serve"]:
        serve()
    else:
        call()
