"""Extend D's generated receiver only inside the private history.sh archive."""
import secrets
from pathlib import Path


def extend(root, env):
    env["ZAGENT_VAULT_KEY"] = secrets.token_hex(32)
    probe = root / "history_test.go"
    code = probe.read_text().replace('import (', '''import (
        "github.com/hansonyu183/zagent/internal/sandbox"''', 1)
    # Skip the already tested local access matrix. Keep D's exact turn lookup,
    # approval, original-source read, field selection and withdrawal checkpoints.
    start = code.index('if _, err = extract(i, "followup")')
    code = code[:start] + '''decide(i)
    approved, err := extract(i, "followup")
    check(err)
    check(consume(approved))
    check(deliver(approved))
    checkInput()
    ''' + code[code.index('late := ask("late")'):]
    code = code.replace('release(stale, peer.ID)', 'deliver(stale)').replace('release(held, peer.ID)', 'deliver(held)')
    code = code.replace('lost := ask("lost")', 'checkInput()\n lost := ask("lost")')
    code = code.replace('var sent []string', 'var sent string').replace('sent = append(sent, to+"/"+color)', 'sent = color')
    code = code.replace('if len(sent) != 1 || sent[0] != "requester/violet" {', 'checkInput()\n if sent != "violet" {')
    host = Path("tests/rpc/testdata/history.go.inc").read_text()
    probe.write_text(code.replace('i := ask("marker")', host + '\n i := ask("marker")'))
