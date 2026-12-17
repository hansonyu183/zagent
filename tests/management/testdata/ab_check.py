def check(source):
    assert os.getuid() == 10001 and not Path("/var/run/docker.sock").exists()
    assert not any(k in os.environ for k in ("PGPASSWORD", "OIT_AGENT_KEY", "ZAGENT_OIT_SEAL_KEY", "ZAGENT_CONFIRM_SOCKET"))
    request = {"action": "call", "module": "sup", "ledger": "west", "tool": "sup.v_ab.by-number", "number": "AB-1"}

    def call(body):
        return subprocess.run(["python", "-I", "/opt/tool.py"], input=json.dumps(body), text=True,
                              capture_output=True, timeout=15)

    forged = call(dict(request, confirmationId="client"))
    assert forged.returncode == 1 and json.loads(forged.stdout) == {"code": 400, "data": {"state": "invalid"}}
    actual = call(request)
    with Path("calls").open("a") as log:
        print(json.dumps([source, actual.returncode, json.loads(actual.stdout)]), file=log)
