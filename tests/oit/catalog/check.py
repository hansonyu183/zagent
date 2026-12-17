"""Read registered ServeMux patterns at an exact oit-go commit. No business calls."""
import csv
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
SOURCE = Path(os.environ.get("OIT_SRC", HERE.parents[3] / "oit-go"))
BASE = "d3236794e97fd4f68e7f3cd24b9fc09fbfd11f20"


def observe(revision):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        archive = subprocess.check_output(["git", "-C", SOURCE, "archive", revision])
        subprocess.run(["tar", "-xf", "-", "-C", root], input=archive, check=True)
        pkg = root / "cmd/oit/httpapi"
        overlay = {str(pkg / "observe_test.go"): str(HERE / "observe.go.txt")}
        for path in pkg.glob("*.go"):
            if path.name.endswith("_test.go"):
                continue
            src = path.read_text()
            hook = src.replace("web := http.NewServeMux()", 'web := observeMux("browser")')
            hook = hook.replace("native := http.NewServeMux()", 'native := observeMux("service")')
            hook = re.sub(r"\b(\w+)\.HandleFunc\(", r"observeRegister(\1,", hook)
            if ".Handle(" in hook or "http.NewServeMux(" in hook:
                raise ValueError(f"review registration in {path.name}")
            if src != hook:
                replacement = root / path.name
                replacement.write_text(hook)
                overlay[str(path)] = str(replacement)
        config = root / "overlay.json"
        config.write_text(json.dumps({"Replace": overlay}))
        output = subprocess.run(
            ["go", "test", "-overlay", config, "-count=1", "-v", "-run", "^TestObservedRoutes$", "./cmd/oit/httpapi"],
            cwd=root, stdout=subprocess.PIPE, text=True,
        )
        if output.returncode:
            sys.exit(output.stdout)
    catalogs = {"empty": set(), "grants": set(), "fixture": set()}
    for line in output.stdout.splitlines():
        if line.startswith("MODEL "):
            model = line.split()[1]
        if line.startswith("CATALOG "):
            selected = catalogs[line.split()[1]]
        if line.startswith("ROUTE\t"):
            _, surface, pattern = line.split("\t")
            method, path = pattern.split()
            if surface not in {"service", "browser"}:
                raise ValueError(pattern)
            selected.add((surface, method, path))
    if not all(catalogs["empty"] < catalogs[k] for k in ("grants", "fixture")):
        raise ValueError("missing static or fixture routes")
    return model, catalogs


def check(revision):
    expected = set()
    gaps = 0
    with (HERE / "routes.tsv").open() as rows:
        for row in csv.DictReader(rows, delimiter="\t"):
            key = tuple(row[field] for field in ("surface", "method", "pattern", "registration"))
            if key in expected or not row["operations"] or not row["checks"]:
                sys.exit(f"ambiguous or incomplete: {key}")
            expected.add(key)
            gaps += "review:" in row["checks"]
    version, observed = observe(revision)
    fixed, all_routes = observed["empty"], observed["fixture"]
    actual = {(*key, "fixed" if key in fixed else "fixture") for key in all_routes}
    grants = observed["grants"] - fixed
    actual.update((*key, "grants") for key in grants)
    browser = {(m, p) for side, m, p, _ in actual if side == "browser"}
    service = {(m, p) for side, m, p, _ in actual if side == "service"}
    print(f"browser={len(browser)} service={len(service)} exact-overlap={len(browser & service)}")
    print(revision, version, f"fixed={len(fixed)} fixture-only={len(all_routes - fixed)} grants={len(grants)} review={gaps}")
    for key in sorted(actual - expected):
        print("unreviewed", *key)
    for key in sorted(expected - actual):
        print("missing", *key)
    if actual != expected or version != "oit-application-model-27" or revision != BASE:
        sys.exit("Registration, model or revision changed. Recheck operations and permissions.")


if __name__ == "__main__":
    revision = sys.argv[1] if len(sys.argv) > 1 else subprocess.check_output(["git", "-C", SOURCE, "rev-parse", "HEAD"], text=True).strip()
    if not re.fullmatch("[a-f0-9]{40}", revision):
        sys.exit("expected full oit-go commit SHA")
    check(revision)
