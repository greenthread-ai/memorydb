"""Worker processes for bench/agents (one OS process each).

  load         closed loop until --end: recall (prob 1-write_ratio) or remember
  probe-write  remember probe-<run>-<i> at fixed intervals, recording send time
  probe-read   poll recall for probe-<run>-<i> until it is the top hit

All timestamps are time.monotonic_ns(), a system-wide clock on macOS and
Linux, so probe-write and probe-read times are comparable across processes.
Output: one JSON line on stdout.
"""

from __future__ import annotations

import argparse
import json
import os
import random
import sys
import time

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "..", "sdk", "python"))

from memorydb import Event, MemoryClient, MemoryDBError, chunk  # noqa: E402

TEXT = "agent benchmark event"


def vec(rng: random.Random, dim: int) -> list[float]:
    return [rng.gauss(0.0, 1.0) for _ in range(dim)]


def probe_vec(run: int, i: int, dim: int) -> list[float]:
    return vec(random.Random(f"probe-{run}-{i}"), dim)


def sleep_until_ns(t: int) -> None:
    while True:
        d = t - time.monotonic_ns()
        if d <= 0:
            return
        time.sleep(min(d / 1e9, 0.05))


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--mode", choices=["load", "probe-write", "probe-read"], required=True)
    ap.add_argument("--url", required=True)
    ap.add_argument("--ns", default="ns0")
    ap.add_argument("--dim", type=int, default=384)
    ap.add_argument("--start", type=int, required=True, help="monotonic_ns start time")
    ap.add_argument("--end", type=int, required=True, help="monotonic_ns end time")
    ap.add_argument("--agent", type=int, default=0)
    ap.add_argument("--run", type=int, default=0)
    ap.add_argument("--write-ratio", type=float, default=0.2)
    ap.add_argument("--probes", type=int, default=20)
    a = ap.parse_args()
    mem = MemoryClient(a.url, timeout=30, retries=0)
    out: dict = {"mode": a.mode, "agent": a.agent, "errors": 0}
    # Warm-up before the synchronized start: first-request costs (lazy imports,
    # connection setup) must not land inside the measured window.
    mem.recall(a.ns, vector=vec(random.Random(0), a.dim), k=1)

    if a.mode == "load":
        rng = random.Random(f"agent-{a.run}-{a.agent}")
        pool = [vec(rng, a.dim) for _ in range(64)]
        recall_ms, remember_ms = [], []
        j = 0
        sleep_until_ns(a.start)
        while time.monotonic_ns() < a.end:
            v = pool[j % len(pool)]
            t = time.monotonic_ns()
            try:
                if rng.random() < a.write_ratio:
                    mem.remember_many(a.ns, [Event(f"load-{a.run}-{a.agent}-{j}", TEXT, conversation_id="c0",
                                                   created_at_ms=1, chunks=[chunk(TEXT, v)])])
                    remember_ms.append((time.monotonic_ns() - t) / 1e6)
                else:
                    if not len(mem.recall(a.ns, vector=v, k=10)):
                        out["errors"] += 1
                    recall_ms.append((time.monotonic_ns() - t) / 1e6)
            except MemoryDBError:
                out["errors"] += 1
            j += 1
        out.update(recall_ms=recall_ms, remember_ms=remember_ms)
    elif a.mode == "probe-write":
        sent = []
        step = (a.end - a.start) // max(1, a.probes)
        for i in range(a.probes):
            sleep_until_ns(a.start + i * step)
            t0 = time.monotonic_ns()
            try:
                mem.remember_many(a.ns, [Event(f"probe-{a.run}-{i}", TEXT, conversation_id="probe",
                                               created_at_ms=1, chunks=[chunk(TEXT, probe_vec(a.run, i, a.dim))])])
                sent.append(t0)
            except MemoryDBError:
                sent.append(None)
                out["errors"] += 1
        out["sent_ns"] = sent
    else:  # probe-read
        seen = []
        sleep_until_ns(a.start)
        for i in range(a.probes):
            v, want = probe_vec(a.run, i, a.dim), f"probe-{a.run}-{i}"
            deadline = a.end + 10_000_000_000
            got = None
            while time.monotonic_ns() < deadline:
                try:
                    res = mem.recall(a.ns, vector=v, k=1)
                except MemoryDBError:
                    out["errors"] += 1
                    continue
                if len(res) and res[0].event_id == want:
                    got = time.monotonic_ns()
                    break
            seen.append(got)
            if got is None:
                out["errors"] += 1
        out["seen_ns"] = seen
    print(json.dumps(out))
    return 0


if __name__ == "__main__":
    sys.exit(main())
