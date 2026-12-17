"""#51 isolated C/B evidence only. No published tool, offline grant or recipient."""
import json
import os
import socket
import subprocess
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path
from urllib.error import URLError
from urllib.request import urlopen

from tests.freehand.linked import start
from tests.freehand.quota import postgres

REVISION = "04b3cc715a6f0b4ba0f1b26a7610d875d054a4b7"


def verify(stack):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory())).resolve()
    src = Path(os.environ["OIT_SRC"]).resolve()
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=src, text=True).strip() == REVISION
    assert not subprocess.check_output(["git", "--no-optional-locks", "status", "--porcelain"], cwd=src)
    agent = src / "tests/agent"
    spec = json.loads((agent / "payment-flows.json").read_bytes())
    paths = json.loads((src / "contracts/service.openapi.json").read_bytes())["paths"]
    assert paths[spec["registeredPattern"]]["get"]["x-mapping"] == "unmapped"
    assert spec["candidates"]["F"]["loginResource"] is None
    assert spec["candidates"]["C"] == {
        "tool": "ebm.pay.C.flows", "operationId": "service.ebm.pay.C.flows",
        "path": "/api/v1/ebm/ebm_rep.pay/C/flows", "loginResource": "party-ledgers:party:DX:flows",
        "resultAction": "B", "voucherTypes": ["DB"],
    }
    # Only this test build sees the candidate and its trusted host test.
    overlay = root / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {
        "internal/oit/settlement.go": "tests/oit/testdata/settlement.go",
        "cmd/oit-tools/settlement_test.go": "tests/oit/testdata/settlement_test.go",
    }}))
    subprocess.run(["go", "build", "-mod=readonly", "-o", root / "oit", "./cmd/oit"], cwd=src, check=True)
    subprocess.run(["go", "vet", "-overlay", overlay, "./cmd/oit-tools", "./internal/oit"], check=True)
    subprocess.run(["go", "test", "-race", "-overlay", overlay, "-c", "-o", root / "probe",
                    "./cmd/oit-tools"], check=True)
    postgres(stack, root)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = str(sock.getsockname()[1])
    env = dict(PATH=os.environ["PATH"], PGHOST=str(root), PGUSER="postgres", PGDATABASE="postgres",
               ZA39_PORT=port, OIT_RELEASE_REPO=str(src))
    subprocess.run(["createdb", "east"], env=env, check=True)
    subprocess.run(["psql", "-Xq", "-d", "east", "-v", "ON_ERROR_STOP=1", "-v", "amount=11.25",
                    "-f", agent / "ledger.sql", "-f", agent / "payment-flows.sql"], env=env, check=True)
    address = "127.0.0.1:" + port
    config = root / "config"
    config.write_text(json.dumps(dict(listen=address, ledgers=[dict(
        id="east", driver="postgres", schema="isolated", dsn="dbname=east default_transaction_read_only=on",
        partyLedgers=True, timeZone="Asia/Shanghai")])))
    server = start(stack, env, root / "oit", "-config", config)
    for _ in range(100):
        assert server.poll() is None
        try:
            with urlopen("http://" + address + "/healthz", timeout=1):
                break
        except URLError:
            time.sleep(.05)
    else:
        raise TimeoutError("oit-go startup")
    subprocess.run([root / "probe", "-test.run=^TestPaymentAllocation$", "-test.v"], env=env, check=True)


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
