#!/usr/bin/env python3
"""Check the Go port against the Python original on live MoneyMoney data.

Usage: scripts/compare-with-python.py /path/to/moneymoney-mcp [./moneymoney]

Runs the same queries through both and reports where the JSON differs. It
prints only the paths of differences, never amounts, names or other values,
so the output is safe to share. MoneyMoney must be running and unlocked.
"""

from __future__ import annotations

import json
import math
import subprocess
import sys
from datetime import date, timedelta

if len(sys.argv) < 2:
    sys.exit(__doc__)
sys.path.insert(0, f"{sys.argv[1]}/src")
binary = sys.argv[2] if len(sys.argv) > 2 else "./moneymoney"

from moneymoney_mcp import server  # noqa: E402

today = date.today()
quarter = (today - timedelta(days=90)).isoformat()
year = (today - timedelta(days=365)).isoformat()
this_month = today.replace(day=1)
last_month_end = this_month - timedelta(days=1)
last_month = last_month_end.replace(day=1)
prev_end = last_month - timedelta(days=1)
prev = prev_end.replace(day=1)

CASES = [
    (["status"], lambda: server.get_status()),
    (["accounts"], lambda: server.list_accounts()),
    (["accounts", "--mask-ids"], lambda: server.list_accounts(mask_ids=True)),
    (["categories"], lambda: server.list_categories()),
    (["portfolio"], lambda: server.get_portfolio()),
    (["transactions", "--from", quarter, "--limit", "2000"],
     lambda: server.get_transactions(from_date=quarter, limit=2000)),
    (["search", "--from", quarter, "--max-amount", "-50", "--limit", "2000"],
     lambda: server.search_transactions(from_date=quarter, max_amount=-50, limit=2000)),
    (["counterparties", "--from", year, "--top", "30"],
     lambda: server.top_counterparties(from_date=year, n=30)),
    (["counterparties", "--from", year, "--top", "30", "--convert-to", "EUR"],
     lambda: server.top_counterparties(from_date=year, n=30, convert_to="EUR")),
    (["recurring", "--from", year], lambda: server.get_recurring(from_date=year)),
    (["cashflow", "--from", year], lambda: server.cashflow_timeline(from_date=year)),
    (["cashflow", "--from", year, "--freq", "quarterly", "--convert-to", "EUR"],
     lambda: server.cashflow_timeline(from_date=year, freq="quarterly", convert_to="EUR")),
    (["compare", "--from-a", prev.isoformat(), "--to-a", prev_end.isoformat(),
      "--from-b", last_month.isoformat(), "--to-b", last_month_end.isoformat()],
     lambda: server.compare_periods(prev.isoformat(), prev_end.isoformat(),
                                    last_month.isoformat(), last_month_end.isoformat())),
    (["compare", "--from-a", prev.isoformat(), "--to-a", prev_end.isoformat(),
      "--from-b", last_month.isoformat(), "--to-b", last_month_end.isoformat(),
      "--by", "counterparty"],
     lambda: server.compare_periods(prev.isoformat(), prev_end.isoformat(),
                                    last_month.isoformat(), last_month_end.isoformat(),
                                    group_by="counterparty")),
    (["budgets"], lambda: server.get_budgets()),
    (["budgets", "--from", year, "--convert-to", "EUR"],
     lambda: server.get_budgets(from_date=year, convert_to="EUR")),
    (["statements", "--limit", "1000"], lambda: server.list_statements(limit=1000)),
]


def diff(a, b, path="$"):
    """Yield paths where a and b differ (numbers compared with tolerance)."""
    if isinstance(a, bool) or isinstance(b, bool):
        if a is not b:
            yield f"{path}: {a!r} vs {b!r}" if path.endswith(("_running", "_unlocked", "truncated", "rates_stale")) else path
        return
    if isinstance(a, (int, float)) and isinstance(b, (int, float)):
        if not math.isclose(a, b, rel_tol=1e-9, abs_tol=1e-9):
            yield path
        return
    if type(a) is not type(b):
        yield f"{path}: {type(a).__name__} vs {type(b).__name__}"
        return
    if isinstance(a, dict):
        for key in sorted(set(a) | set(b)):
            if key not in a:
                yield f"{path}.{key}: only in Go"
            elif key not in b:
                yield f"{path}.{key}: only in Python"
            else:
                yield from diff(a[key], b[key], f"{path}.{key}")
    elif isinstance(a, list):
        if len(a) != len(b):
            yield f"{path}: length {len(a)} vs {len(b)}"
        for i, (x, y) in enumerate(zip(a, b)):
            yield from diff(x, y, f"{path}[{i}]")
    elif a != b:
        yield path


failed = 0
for args, py in CASES:
    label = " ".join(args)
    expected = py()
    if expected.startswith("Error:"):
        print(f"SKIP {label}: Python returned an error")
        continue
    proc = subprocess.run([binary, *args], capture_output=True, text=True)
    if proc.returncode != 0:
        print(f"FAIL {label}: Go exited {proc.returncode}: {proc.stderr.strip()[:200]}")
        failed += 1
        continue
    problems = list(diff(json.loads(expected), json.loads(proc.stdout)))
    if problems:
        failed += 1
        print(f"FAIL {label}: {len(problems)} differences (Python vs Go)")
        for p in problems[:10]:
            print(f"     {p}")
    else:
        print(f"OK   {label}")
sys.exit(1 if failed else 0)
