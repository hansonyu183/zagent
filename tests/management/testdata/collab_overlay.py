"""Expose only #263's test signer inside a disposable no-listener OIT build."""
import json
import pathlib
import sys

tmp = pathlib.Path(sys.argv[1]).resolve()
api = tmp / "source/cmd/oit/httpapi"
router = api / "router.go"
anchor = "session := h.routes(deps)"
src = router.read_text()
if src.count(anchor) != 1:
    raise SystemExit("missing session setup")
(tmp / "router.go").write_text(src.replace(anchor, anchor + "\n\tsignFixture(h, session)"))
signer = (api / "collaboration_test.go").read_text().split("func TestEmployeeCollaboration(")[0]
(tmp / "sign.go").write_text(signer.replace('"testing"', ''))
(tmp / "overlay.json").write_text(json.dumps({"Replace": {
    str(router): str(tmp / "router.go"),
    str(api / "sign.go"): str(tmp / "sign.go"),
    str(api / "collab_sign.go"): str(pathlib.Path(__file__).with_name("collab_sign.go").resolve()),
}}))
