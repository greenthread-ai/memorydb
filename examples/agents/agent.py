"""One agent process for the multi-agent demo.

Each agent has a private namespace (``agent-<name>``) and shares a team
namespace. Vectors come from a deterministic hashed bag-of-words embedding
so the demo needs no model; any real embedding provider works the same way
(omit chunks and recall by text when memoryd has MEMORY_EMBED_PROVIDER set).

Modes (each run is a separate OS process; results are one JSON line on stdout):
  write   remember this agent's private facts and its team facts
  read    recall team facts written by *other* agents, and check that other
          agents' private facts are invisible from this agent's namespace
  verify  recall this agent's own private facts (persistence across runs)
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys
import time

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "..", "sdk", "python"))

from memorydb import Event, MemoryClient, chunk  # noqa: E402

DIM = 512


def embed(text: str) -> list[float]:
    """Deterministic hashed bag-of-words (signed feature hashing)."""
    v = [0.0] * DIM
    for w in re.findall(r"[a-z0-9]+", text.lower()):
        h = hashlib.blake2b(w.encode(), digest_size=16).digest()
        for j in range(4):  # 4 signed features per word: collisions rarely align
            idx = int.from_bytes(h[3 * j:3 * j + 2], "little") % DIM
            v[idx] += 1.0 if h[3 * j + 2] & 1 else -1.0
    if not any(v):
        v[0] = 1.0
    return v


def private_facts(name: str) -> list[tuple[str, str]]:
    return [(f"{name}-p{i}", f"private note {i} of agent {name}: vault code {name}{i}{i}7")
            for i in range(3)]


def team_facts(name: str) -> list[tuple[str, str]]:
    return [(f"{name}-t{i}", f"team fact {i} from agent {name}: milestone {name} stage {i} shipped")
            for i in range(2)]


def remember(mem: MemoryClient, ns: str, facts: list[tuple[str, str]], author: str) -> list[float]:
    lat = []
    for eid, text in facts:
        t = time.perf_counter()
        mem.remember_many(ns, [Event(eid, text, conversation_id=f"by-{author}", role="assistant",
                                     metadata={"author": author},
                                     chunks=[chunk(text, embed(text))])])
        lat.append((time.perf_counter() - t) * 1000)
    return lat


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", required=True)
    ap.add_argument("--name", required=True)
    ap.add_argument("--team", default="team")
    ap.add_argument("--peers", default="", help="comma-separated other agent names")
    ap.add_argument("--mode", choices=["write", "read", "verify"], required=True)
    a = ap.parse_args()
    mem = MemoryClient(a.url)
    mine = f"agent-{a.name}"
    out: dict = {"agent": a.name, "mode": a.mode, "pid": os.getpid(), "ok": True, "problems": []}

    if a.mode == "write":
        lat = remember(mem, mine, private_facts(a.name), a.name)
        lat += remember(mem, a.team, team_facts(a.name), a.name)
        out["writes"] = len(lat)
        out["write_ms_max"] = round(max(lat), 3)
    elif a.mode == "read":
        peers = [p for p in a.peers.split(",") if p and p != a.name]
        found, lat = 0, []
        for p in peers:
            for eid, text in team_facts(p):
                t = time.perf_counter()
                res = mem.recall(a.team, vector=embed(f"milestone {p} stage {eid[-1]} shipped"), k=3)
                lat.append((time.perf_counter() - t) * 1000)
                if res and res[0].event_id == eid and res[0].text == text:
                    found += 1
                else:
                    out["problems"].append(f"team fact {eid} by {p} not recalled first")
            # Isolation: peers' private facts must be invisible from this namespace.
            for eid, text in private_facts(p):
                for h in mem.recall(mine, vector=embed(text), k=10):
                    if h.event_id == eid or h.namespace != mine:
                        out["problems"].append(f"LEAK: {eid} visible from {mine}")
        out["team_recalled"] = found
        out["team_expected"] = sum(len(team_facts(p)) for p in peers)
        out["recall_ms_max"] = round(max(lat), 3) if lat else 0
    else:  # verify
        ok = 0
        for eid, text in private_facts(a.name):
            res = mem.recall(mine, vector=embed(text), k=1)
            if res and res[0].event_id == eid and res[0].text == text:
                ok += 1
            else:
                out["problems"].append(f"own fact {eid} missing")
        out["own_recalled"] = ok
    out["ok"] = not out["problems"]
    print(json.dumps(out))
    return 0 if out["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
