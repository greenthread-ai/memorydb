"""Multi-agent benchmark: N agent processes sharing one memoryd.

    python3 bench/agents/bench.py [--sizes 4096,65536,262144] [--agents 1,4,8,16]
                                  [--backends cpu,metal,auto] [--duration 5] [--runs 3]
    make bench-agents

Corpora are the seeded synthetic bench/matrix datasets (layout ns1, one
namespace "ns0"); build them with `go run ./bench/matrix -build-only` (the
make target does this). Each (size, backend) runs on a private copy.

Per agent count and run:
  - N load agents (separate processes, Python SDK over HTTP): 80/20
    recall/remember with cached random vectors, closed loop for --duration
  - one probe-writer and one probe-reader process: cross-process
    write-to-recall latency (remember in process A until the event is the
    top hit of a recall in process B; system-wide monotonic clock)
Writes bench/results/<run-id>-agents/{results.json,report.md}.

Latencies are end to end through the Python SDK, HTTP, the Go service and
the engine. Agent processes share the machine's cores with memoryd.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import math
import os
import platform
import shutil
import subprocess
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "sdk", "python"))

from memorydb import MemoryClient  # noqa: E402
from memorydb.testing import start_memoryd  # noqa: E402


def pct(v: list[float], p: float) -> float:
    if not v:
        return 0.0
    s = sorted(v)
    return s[max(0, min(len(s) - 1, math.ceil(p / 100 * len(s)) - 1))]


def dist(v: list[float]) -> dict:
    return {"n": len(v), "p50_ms": pct(v, 50), "p95_ms": pct(v, 95), "p99_ms": pct(v, 99), "max_ms": pct(v, 100)}


def median(v: list[float]) -> float:
    return pct(v, 50)


def sh(*cmd: str) -> str:
    try:
        return subprocess.run(cmd, capture_output=True, text=True, timeout=30).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return "unknown"


def environment(notes: str) -> dict:
    sha = sh("git", "-C", ROOT, "rev-parse", "--short", "HEAD")
    if sh("git", "-C", ROOT, "status", "--porcelain", "--untracked-files=no"):
        sha += "-dirty"
    return {"git_sha": sha, "python": platform.python_version(), "cpu": sh("sysctl", "-n", "machdep.cpu.brand_string"),
            "macos": sh("sw_vers", "-productVersion"), "mem_bytes": sh("sysctl", "-n", "hw.memsize"),
            "swap": sh("sysctl", "-n", "vm.swapusage"), "power": sh("pmset", "-g", "batt").split("\n")[0],
            "notes": notes}


def spawn(args: list[str]) -> subprocess.Popen:
    return subprocess.Popen([sys.executable, os.path.join(HERE, "worker.py"), *args],
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def collect(p: subprocess.Popen) -> dict:
    out, err = p.communicate(timeout=600)
    try:
        return json.loads(out.strip().splitlines()[-1])
    except (ValueError, IndexError):
        return {"errors": 1, "crash": err.strip()[-500:]}


def one_run(url: str, agents: int, run: int, duration: float, dim: int, write_ratio: float) -> dict:
    start = time.monotonic_ns() + int(1.5e9) + agents * int(0.05e9)  # let processes start
    end = start + int(duration * 1e9)
    common = ["--url", url, "--dim", str(dim), "--start", str(start), "--end", str(end), "--run", str(run)]
    probes = max(5, int(duration * 4))
    load = [spawn(common + ["--mode", "load", "--agent", str(i), "--write-ratio", str(write_ratio)])
            for i in range(agents)]
    pw = spawn(common + ["--mode", "probe-write", "--probes", str(probes)])
    pr = spawn(common + ["--mode", "probe-read", "--probes", str(probes)])
    loads = [collect(p) for p in load]
    w, r = collect(pw), collect(pr)
    recall = [x for o in loads for x in o.get("recall_ms", [])]
    remember = [x for o in loads for x in o.get("remember_ms", [])]
    w2r = [(b - a) / 1e6 for a, b in zip(w.get("sent_ns", []), r.get("seen_ns", [])) if a and b]
    errors = sum(o.get("errors", 0) for o in loads + [w, r])
    crashes = [o["crash"] for o in loads + [w, r] if "crash" in o]
    return {"recall": recall, "remember": remember, "w2r": w2r, "ops": len(recall) + len(remember),
            "duration_s": duration, "errors": errors, "crashes": crashes,
            "probes_expected": probes, "probes_seen": len(w2r)}


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--sizes", default="4096,65536,262144")
    ap.add_argument("--dim", type=int, default=384)
    ap.add_argument("--agents", default="1,4,8,16")
    ap.add_argument("--backends", default="cpu,metal,auto")
    ap.add_argument("--duration", type=float, default=5.0)
    ap.add_argument("--runs", type=int, default=3)
    ap.add_argument("--write-ratio", type=float, default=0.2)
    ap.add_argument("--seed", default="20261130")
    ap.add_argument("--data", default=os.path.join(ROOT, "bench", "data"))
    ap.add_argument("--out", default=os.path.join(ROOT, "bench", "results"))
    ap.add_argument("--notes", default="")
    a = ap.parse_args()
    sizes = [int(x) for x in a.sizes.split(",") if x]
    levels = [int(x) for x in a.agents.split(",") if x]
    backends = [x for x in a.backends.split(",") if x]
    env = environment(a.notes)
    run_id = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + env["git_sha"]
    report = {"run_id": run_id, "started_utc": dt.datetime.now(dt.timezone.utc).isoformat(), "environment": env,
              "options": vars(a), "cases": [], "skipped": []}

    for size in sizes:
        src = os.path.join(a.data, f"n{size}-d{a.dim}-ns1-s{a.seed}", "memory.db")
        if not os.path.exists(src):
            report["skipped"].append({"case": f"n{size}", "reason": f"{src} missing (go run ./bench/matrix -build-only)"})
            print(f"SKIP n{size}: dataset missing", file=sys.stderr)
            continue
        with open(os.path.join(os.path.dirname(src), "manifest.json")) as f:
            manifest = json.load(f)
        for be in backends:
            with tempfile.TemporaryDirectory(prefix="memorydb-agents-bench-") as tmp:
                db = os.path.join(tmp, "memory.db")
                shutil.copyfile(src, db)
                srv = start_memoryd(db, dim=None, backend=be,
                                    extra_env={"MEMORY_MAX_INFLIGHT": "16", "MEMORY_MAX_QUEUE": "256"})
                try:
                    mem = MemoryClient(srv.url)
                    st = mem.stats()
                    for _ in range(20):  # warm-up
                        mem.recall("ns0", vector=[1.0] * a.dim, k=10)
                    for li, n in enumerate(levels):
                        # Run IDs are unique per server session so probe and load event IDs never
                        # collide with earlier levels (no stale probes, no idempotent replays).
                        runs = [one_run(srv.url, n, li * 1000 + r, a.duration, a.dim, a.write_ratio)
                                for r in range(a.runs)]
                        case = {"size": size, "dim": a.dim, "dataset_sha256": manifest["vector_sha256"],
                                "backend": be, "effective_backend": st.get("backend"), "agents": n,
                                "runs": [{"recall": dist(x["recall"]), "remember": dist(x["remember"]),
                                          "write_to_recall": dist(x["w2r"]), "ops_per_s": x["ops"] / x["duration_s"],
                                          "errors": x["errors"], "probes_seen": x["probes_seen"],
                                          "probes_expected": x["probes_expected"], "crashes": x["crashes"]}
                                         for x in runs]}
                        for key in ("recall", "remember", "write_to_recall"):
                            for q in ("p50_ms", "p95_ms", "p99_ms"):
                                case[f"median_{key}_{q}"] = median([r[key][q] for r in case["runs"]])
                        case["median_ops_per_s"] = median([r["ops_per_s"] for r in case["runs"]])
                        case["errors"] = sum(r["errors"] for r in case["runs"])
                        report["cases"].append(case)
                        print(f"n{size} {be:5s} {n:2d} agents: {case['median_ops_per_s']:7.0f} ops/s  "
                              f"recall p50/p95 {case['median_recall_p50_ms']:.2f}/{case['median_recall_p95_ms']:.2f} ms  "
                              f"write->recall p50/p95 {case['median_write_to_recall_p50_ms']:.2f}/"
                              f"{case['median_write_to_recall_p95_ms']:.2f} ms  errors {case['errors']}", flush=True)
                finally:
                    code = srv.stop()
                    if code != 0:
                        report["skipped"].append({"case": f"n{size} {be}", "reason": f"memoryd exit {code}"})

    report["finished_utc"] = dt.datetime.now(dt.timezone.utc).isoformat()
    out_dir = os.path.join(a.out, run_id + "-agents")
    os.makedirs(out_dir, exist_ok=True)
    with open(os.path.join(out_dir, "results.json"), "w") as f:
        json.dump(report, f, indent=2)
    with open(os.path.join(out_dir, "report.md"), "w") as f:
        f.write(markdown(report))
    print(out_dir)
    return 0 if all(c["errors"] == 0 for c in report["cases"]) else 1


def markdown(r: dict) -> str:
    e = r["environment"]
    lines = [f"# Multi-agent benchmark — {r['run_id']}", "",
             "N agent processes (Python SDK over HTTP) share one memoryd; 80/20 recall/remember, k=10, "
             "seeded synthetic corpora (one namespace). Write-to-recall: event remembered by process A until "
             "it is the top hit of a recall in process B (includes one search round trip of polling). "
             "End-to-end latencies through SDK, HTTP, service and engine; agents share the machine's cores with memoryd.",
             "", f"Env: {e['cpu']}, macOS {e['macos']}, Python {e['python']}, git {e['git_sha']}, {e['power']}, swap {e['swap']}. "
             f"Notes: {e['notes'] or '–'}", "",
             f"Options: duration {r['options']['duration']} s x {r['options']['runs']} runs per level; medians across runs.", "",
             "| corpus | backend | agents | ops/s | recall p50 | recall p95 | recall p99 | remember p50 | remember p95 | "
             "write→recall p50 | write→recall p95 | write→recall p99 | errors |",
             "|---|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for c in r["cases"]:
        lines.append(f"| {c['size']}x{c['dim']} | {c['backend']} | {c['agents']} | {c['median_ops_per_s']:.0f} | "
                     f"{c['median_recall_p50_ms']:.2f} | {c['median_recall_p95_ms']:.2f} | {c['median_recall_p99_ms']:.2f} | "
                     f"{c['median_remember_p50_ms']:.2f} | {c['median_remember_p95_ms']:.2f} | "
                     f"{c['median_write_to_recall_p50_ms']:.2f} | {c['median_write_to_recall_p95_ms']:.2f} | "
                     f"{c['median_write_to_recall_p99_ms']:.2f} | {c['errors']} |")
    if r["skipped"]:
        lines += ["", "Skipped:"] + [f"- {s['case']}: {s['reason']}" for s in r["skipped"]]
    return "\n".join(lines) + "\n"


if __name__ == "__main__":
    sys.exit(main())
