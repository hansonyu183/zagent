"""Summarize one rated wave of client Times. Evidence of load is checked separately."""
import json
import sys

from replay import p95


def employee(rows, metric):
    limit = {"Accepted": 2, "FirstReply": 5, "Completed": 15, "Progress": 10}[metric]
    if len(rows) != 10 or {row["slot"] for row in rows} != {f"load{i}" for i in range(10)}:
        raise ValueError("expected all ten rated slots")
    values = [row[metric] for row in rows]
    if any(type(v) is not int or v <= 0 for v in values):
        raise ValueError("missing client arrival")
    ns = p95(values)
    return dict(metric=metric, p95_ms=ns / 1_000_000, within_limit=ns <= limit * 10**9)


if __name__ == "__main__":
    result = employee(json.load(sys.stdin), sys.argv[1])
    print(json.dumps(result))
    sys.exit(0 if result["within_limit"] else 1)
