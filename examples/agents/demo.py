"""Multi-agent shared-memory demo: one memoryd, many agent processes.

    python3 examples/agents/demo.py [--agents 4] [--backend cpu|metal|auto]
    make demo-agents

Steps (every agent is a separate OS process using the Python SDK):
  1. start memoryd on a temporary database
  2. N writer agents run concurrently: private facts + team facts
  3. N reader agents (new processes) recall team facts written by the
     others, and check that no other agent's private facts are visible
  4. N fresh agent processes recall their own private facts
     (memory persists across agent runs)
  5. memoryd is restarted (SIGTERM drain, reopen the same database) and the
     agents verify again (memory persists across server restarts)
Prints a PASS/FAIL summary and exits non-zero on any failure.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, "..", "..", "sdk", "python"))

from memorydb import MemoryClient  # noqa: E402
from memorydb.testing import start_memoryd  # noqa: E402

DIM = 512  # must match agent.DIM


def run_wave(url: str, names: list[str], mode: str) -> tuple[list[dict], float]:
    """Runs one agent process per name concurrently; returns parsed results."""
    t0 = time.perf_counter()
    procs = [subprocess.Popen([sys.executable, os.path.join(HERE, "agent.py"), "--url", url, "--name", n,
                               "--peers", ",".join(names), "--mode", mode],
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
             for n in names]
    results = []
    for n, p in zip(names, procs):
        out, err = p.communicate(timeout=120)
        try:
            results.append(json.loads(out.strip().splitlines()[-1]))
        except (ValueError, IndexError):
            results.append({"agent": n, "mode": mode, "ok": False, "problems": [f"agent crashed: {err.strip()[-400:]}"]})
    return results, time.perf_counter() - t0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--agents", type=int, default=4)
    ap.add_argument("--backend", default="auto")
    a = ap.parse_args()
    names = [f"a{i}" for i in range(a.agents)]
    checks: list[tuple[str, bool, str]] = []

    with tempfile.TemporaryDirectory(prefix="memorydb-agents-") as tmp:
        db = os.path.join(tmp, "team.db")
        srv = start_memoryd(db, dim=DIM, backend=a.backend)
        print(f"memoryd up at {srv.url} (backend {a.backend}, db {db})")
        try:
            w, dt = run_wave(srv.url, names, "write")
            n_writes = sum(r.get("writes", 0) for r in w)
            checks.append(("writers (concurrent processes)", all(r["ok"] for r in w),
                           f"{len(w)} agents, {n_writes} events in {dt:.2f}s"))

            r, dt = run_wave(srv.url, names, "read")
            got = sum(x.get("team_recalled", 0) for x in r)
            exp = sum(x.get("team_expected", 0) for x in r)
            leaks = [p for x in r for p in x["problems"] if p.startswith("LEAK")]
            checks.append(("cross-agent recall of team facts", got == exp and exp > 0,
                           f"{got}/{exp} team facts written by other agents recalled first"))
            checks.append(("private namespaces isolated", not leaks and all(x["ok"] for x in r),
                           f"{len(leaks)} leaks"))

            v, _ = run_wave(srv.url, names, "verify")
            checks.append(("persistence across agent runs", all(x["ok"] for x in v),
                           f"{sum(x.get('own_recalled', 0) for x in v)}/{3 * len(names)} own facts recalled by new processes"))

            code = srv.stop()
            checks.append(("graceful shutdown", code == 0, f"memoryd exit code {code}"))
            srv = start_memoryd(db, dim=DIM, backend=a.backend)
            v2, _ = run_wave(srv.url, names, "verify")
            checks.append(("persistence across server restart", all(x["ok"] for x in v2),
                           f"{sum(x.get('own_recalled', 0) for x in v2)}/{3 * len(names)} own facts after restart"))
            st = MemoryClient(srv.url).stats()
            checks.append(("server state", st["events"] == n_writes,
                           f"{st['events']} events, {st['vectors']} vectors, backend {st['backend']}"))
            problems = [p for x in w + r + v + v2 for p in x.get("problems", [])]
        finally:
            srv.stop()

    width = max(len(c[0]) for c in checks)
    print()
    for name, ok, detail in checks:
        print(f"  {'PASS' if ok else 'FAIL'}  {name:<{width}}  {detail}")
    for p in problems[:10]:
        print(f"        - {p}")
    passed = all(ok for _, ok, _ in checks)
    print(f"\nmulti-agent demo: {'PASS' if passed else 'FAIL'}")
    return 0 if passed else 1


if __name__ == "__main__":
    sys.exit(main())
