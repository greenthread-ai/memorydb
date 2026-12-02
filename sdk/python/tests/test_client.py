"""SDK tests against a real memoryd (started per test class) plus a fake
server for retry behaviour. Run: make sdk-test."""

from __future__ import annotations

import http.server
import json
import os
import sys
import tempfile
import hashlib
import threading
import time
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

import memorydb  # noqa: E402
from memorydb import (AlreadyExists, ConnectionFailed, Event, InvalidArgument, MemoryClient,  # noqa: E402
                      NotFound, PermissionDenied, ResourceExhausted, Unauthenticated, Unavailable, chunk)
from memorydb.testing import start_memoryd  # noqa: E402


class LiveServerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.tmp = tempfile.TemporaryDirectory(prefix="memorydb-sdk-")
        cls.db = os.path.join(cls.tmp.name, "sdk.db")
        cls.srv = start_memoryd(cls.db, dim=4)
        cls.mem = MemoryClient(cls.srv.url, timeout=10)

    @classmethod
    def tearDownClass(cls) -> None:
        cls.srv.stop()
        cls.tmp.cleanup()

    def test_health_and_stats(self) -> None:
        self.assertTrue(self.mem.health())
        self.assertTrue(self.mem.ready())
        st = self.mem.stats()
        self.assertEqual(st["dim"], 4)
        self.assertIsInstance(st["events"], int)

    def test_remember_recall_roundtrip_with_unicode_offsets(self) -> None:
        text = "Café ☕ in Lisbon — I moved here"
        r = self.mem.remember("alice", "rt-1", text, conversation_id="c1",
                              chunks=[chunk(text, [1, 0, 0, 0], start=0, end=6),
                                      chunk(text, [0, 1, 0, 0], start=7)],
                              metadata={"source": "test"})
        self.assertEqual(len(r.chunk_ids), 2)
        self.assertFalse(r.replayed)
        res = self.mem.recall("alice", vector=[0, 2, 0, 0], k=2)
        self.assertEqual(res[0].event_id, "rt-1")
        self.assertEqual(res[0].text, text[7:])  # exact raw span, multi-byte safe
        self.assertEqual(res[0].chunk_id, r.chunk_ids[1])
        self.assertAlmostEqual(res[0].score, 1.0, places=5)
        self.assertTrue(res.backend.startswith("cpu"))
        self.assertGreater(res.timings_ns.get("total_ns", 0), 0)

    def test_idempotent_replay_and_conflict(self) -> None:
        ev = dict(conversation_id="c", created_at_ms=1700000000000, chunks=[chunk("hello", [1, 1, 0, 0])])
        a = self.mem.remember("bob", "dup", "hello", **ev)
        b = self.mem.remember("bob", "dup", "hello", **ev)
        self.assertTrue(b.replayed)
        self.assertEqual(a.chunk_ids, b.chunk_ids)
        with self.assertRaises(AlreadyExists) as cm:
            self.mem.remember("bob", "dup", "HELLO", **ev)
        self.assertEqual(cm.exception.status, 409)

    def test_forget_and_not_found(self) -> None:
        self.mem.remember("carol", "gone", "temporary", chunks=[chunk("temporary", [0, 0, 1, 0])])
        self.mem.forget("carol", "gone")
        self.assertNotIn("gone", [h.event_id for h in self.mem.recall("carol", vector=[0, 0, 1, 0])])
        with self.assertRaises(NotFound):
            self.mem.forget("carol", "gone")

    def test_namespace_isolation(self) -> None:
        self.mem.remember("iso-a", "secret", "a's secret", chunks=[chunk("a's secret", [0, 0, 0, 1])])
        self.assertEqual(len(self.mem.recall("iso-b", vector=[0, 0, 0, 1])), 0)
        self.assertEqual(self.mem.recall("iso-a", vector=[0, 0, 0, 1])[0].event_id, "secret")

    def test_batch_is_atomic(self) -> None:
        good = Event("batch-ok", "fine", chunks=[chunk("fine", [1, 0, 1, 0])])
        bad = Event("batch-bad", "zero", chunks=[chunk("zero", [0, 0, 0, 0])])  # zero vector
        with self.assertRaises(InvalidArgument):
            self.mem.remember_many("dave", [good, bad])
        self.assertEqual(len(self.mem.recall("dave", vector=[1, 0, 1, 0])), 0)
        res = self.mem.remember_many("dave", [good])
        self.assertEqual(res[0].event_id, "batch-ok")

    def test_validation_errors(self) -> None:
        with self.assertRaises(InvalidArgument):
            self.mem.recall("x", vector=[1, 0, 0], k=1)  # wrong dimension
        with self.assertRaises(InvalidArgument):
            self.mem.recall("x", vector=[1, 0, 0, 0], k=101)
        with self.assertRaises(ValueError):
            self.mem.recall("x", k=1)
        with self.assertRaises(Unavailable):  # text query without a server-side provider
            MemoryClient(self.srv.url, retries=0).recall("x", text="hello")

    def test_search_modes(self) -> None:
        text = "deploy token QX-4417 rotated on Friday"
        self.mem.remember("modes", "m1", text, chunks=[chunk(text, [1, 1, 1, 0])])
        lex = self.mem.recall("modes", text="QX-4417", mode="lexical", k=3)
        self.assertEqual(lex.mode, "lexical")
        self.assertEqual(lex[0].event_id, "m1")
        self.assertEqual(lex[0].lexical_rank, 1)
        self.assertEqual(lex[0].dense_rank, 0)
        hyb = self.mem.recall("modes", vector=[1, 1, 1, 0], query_text="QX-4417", mode="hybrid", k=3)
        self.assertEqual(hyb.mode, "hybrid")
        self.assertEqual((hyb[0].dense_rank, hyb[0].lexical_rank), (1, 1))
        default = self.mem.recall("modes", vector=[1, 1, 1, 0], query_text="QX-4417", k=3)
        self.assertEqual(default.mode, "dense")  # dense is the default even with query_text
        dense = self.mem.recall("modes", vector=[1, 1, 1, 0], k=3)
        self.assertEqual(dense.mode, "dense")
        with self.assertRaises(ValueError):
            self.mem.recall("modes", text="x", mode="fuzzy")
        with self.assertRaises(Unavailable):  # text defaults to dense; this server has no embedder
            MemoryClient(self.srv.url, retries=0).recall("modes", text="QX-4417")

    def test_supersede_recency_context(self) -> None:
        now = 1_800_000_000_000
        day = 86_400_000
        old = self.mem.remember("p2", "old", "deploy on monday", conversation_id="ops", ordinal=1,
                                created_at_ms=now - 300 * day, chunks=[chunk("deploy on monday", [1, 0.05, 0, 0])])
        self.mem.remember("p2", "mid", "lunch is pizza", conversation_id="ops", ordinal=2,
                          created_at_ms=now - 100 * day, chunks=[chunk("lunch is pizza", [0, 0, 1, 0])])
        self.mem.remember("p2", "new", "deploy on friday", conversation_id="ops", ordinal=3,
                          created_at_ms=now - day, chunks=[chunk("deploy on friday", [1, 0.2, 0, 0])],
                          supersedes=["old"])
        cur = self.mem.recall("p2", vector=[1, 0, 0, 0], k=3)
        self.assertNotIn("old", [h.event_id for h in cur])
        inc = self.mem.recall("p2", vector=[1, 0, 0, 0], k=3, include_superseded=True)
        self.assertEqual({h.event_id: h.superseded_by for h in inc}.get("old"), "new")
        self.assertEqual(old.event_id, "old")
        rec = self.mem.recall("p2", vector=[1, 0, 0, 0], k=3, include_superseded=True, recency_half_life_days=30)
        self.assertEqual(rec[0].event_id, "new")   # recency outweighs the slightly closer old note
        old_hit = next(h for h in rec if h.event_id == "old")
        self.assertLess(old_hit.score, old_hit.relevance * 0.01)   # 300 days = 10 half-lives
        ctx = self.mem.recall("p2", vector=[0, 0, 1, 0], k=1, context=1)
        self.assertEqual(ctx[0].event_id, "mid")
        self.assertEqual([(c.event_id, c.position) for c in ctx[0].context], [("new", 1)])
        with self.assertRaises(NotFound):
            self.mem.remember("p2", "x", "y", chunks=[chunk("y", [1, 1, 1, 1])], supersedes=["missing"])

    def test_dedupe_and_ttl(self) -> None:
        a = self.mem.remember("dd", "a", "same words", role="alice", dedupe=True,
                              chunks=[chunk("same words", [0, 1, 1, 0])])
        b = self.mem.remember("dd", "b", "same words", role="alice", dedupe=True,
                              chunks=[chunk("same words", [0, 1, 1, 0])])
        self.assertFalse(a.duplicate)
        self.assertTrue(b.duplicate)
        self.assertEqual(b.event_id, "a")
        self.mem.remember("dd", "t", "fleeting", ttl_seconds=1, chunks=[chunk("fleeting", [0, 0, 0, 1])])
        self.assertIn("t", [h.event_id for h in self.mem.recall("dd", vector=[0, 0, 0, 1], k=5)])
        time.sleep(1.2)
        self.assertNotIn("t", [h.event_id for h in self.mem.recall("dd", vector=[0, 0, 0, 1], k=5)])

    def test_rerank_unavailable(self) -> None:
        self.mem.remember("rr", "r1", "billing uses postgres", chunks=[chunk("billing uses postgres", [1, 0, 1, 0])])
        res = self.mem.recall("rr", vector=[1, 0, 1, 0], query_text="billing", k=1)
        self.assertFalse(res.reranked)              # no reranker on this server: default off
        self.assertEqual(res[0].rerank_score, 0.0)
        with self.assertRaises(Unavailable):        # explicit request is never silently skipped
            MemoryClient(self.srv.url, retries=0).recall("rr", vector=[1, 0, 1, 0], query_text="billing", rerank=True)

    def test_conversation_filter(self) -> None:
        self.mem.remember("eve", "c1-e", "one", conversation_id="c1", chunks=[chunk("one", [1, 0, 0, 1])])
        self.mem.remember("eve", "c2-e", "two", conversation_id="c2", chunks=[chunk("two", [1, 0, 0, 1])])
        res = self.mem.recall("eve", vector=[1, 0, 0, 1], conversation_id="c2")
        self.assertEqual([h.event_id for h in res], ["c2-e"])


class FlakyHandler(http.server.BaseHTTPRequestHandler):
    """Returns 503 for the first N requests, then a valid append response."""

    failures = 2
    seen: list[str] = []
    bodies: list[bytes] = []

    def do_POST(self) -> None:  # noqa: N802
        n = int(self.headers.get("Content-Length", 0))
        type(self).bodies.append(self.rfile.read(n))
        type(self).seen.append(self.headers.get("X-Request-Id", ""))
        if type(self).failures > 0:
            type(self).failures -= 1
            self._send(503, {"error": {"code": "UNAVAILABLE", "message": "draining"}})
            return
        self._send(200, {"results": [{"event_id": "r", "event_pk": "7", "chunk_ids": ["11"], "replayed": True}],
                         "profile_id": "p"})

    def _send(self, code: int, obj: dict) -> None:
        data = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args) -> None:  # silence
        pass


class RetryTest(unittest.TestCase):
    def test_retries_keep_request_identical(self) -> None:
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), FlakyHandler)
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            mem = MemoryClient(f"http://127.0.0.1:{srv.server_port}", retries=3, backoff=0.001)
            r = mem.remember("ns", "r", "text", chunks=[chunk("text", [1, 0, 0, 0])])
            self.assertEqual((r.event_pk, r.chunk_ids, r.replayed), (7, [11], True))
            self.assertEqual(len(FlakyHandler.seen), 3)
            self.assertEqual(len(set(FlakyHandler.seen)), 1, "one request ID across retries")
            self.assertEqual(len(set(FlakyHandler.bodies)), 1, "identical body across retries (idempotent replay)")
        finally:
            srv.shutdown()
            srv.server_close()

    def test_connection_failure(self) -> None:
        mem = MemoryClient("http://127.0.0.1:1", retries=1, backoff=0.001, timeout=1)
        with self.assertRaises(ConnectionFailed):
            mem.stats()

    def test_version(self) -> None:
        self.assertEqual(memorydb.__version__, "0.1.0")


class AuthServerTest(unittest.TestCase):
    """A memoryd with MEMORY_AUTH_FILE: tokens, isolation and per-token quotas."""

    @classmethod
    def setUpClass(cls) -> None:
        cls.tmp = tempfile.TemporaryDirectory(prefix="memorydb-sdk-auth-")
        cls.tokens = {"alice": "mdb_" + "a" * 64, "bob": "mdb_" + "b" * 64}
        entries = [{"token_sha256": hashlib.sha256(cls.tokens["alice"].encode()).hexdigest(), "agent": "alice",
                    "max_events": 1},
                   {"token_sha256": hashlib.sha256(cls.tokens["bob"].encode()).hexdigest(), "agent": "bob"}]
        auth = os.path.join(cls.tmp.name, "tokens.json")
        with open(auth, "w") as f:
            json.dump({"tokens": entries}, f)
        os.chmod(auth, 0o600)
        cls.srv = start_memoryd(os.path.join(cls.tmp.name, "auth.db"), dim=4,
                                extra_env={"MEMORY_AUTH_FILE": auth})

    @classmethod
    def tearDownClass(cls) -> None:
        cls.srv.stop()
        cls.tmp.cleanup()

    def test_tokens_isolation_quota(self) -> None:
        alice = MemoryClient(self.srv.url, token=self.tokens["alice"], retries=0)
        bob = MemoryClient(self.srv.url, token=self.tokens["bob"], retries=0)
        with self.assertRaises(Unauthenticated):
            MemoryClient(self.srv.url, retries=0).recall("agent/alice", vector=[1, 0, 0, 0])
        alice.remember("agent/alice", "a1", "alice note", chunks=[chunk("alice note", [1, 0, 0, 0])])
        with self.assertRaises(PermissionDenied):
            bob.recall("agent/alice", vector=[1, 0, 0, 0])
        with self.assertRaises(ResourceExhausted) as cm:   # token entry max_events = 1
            alice.remember("agent/alice", "a2", "second", chunks=[chunk("second", [0, 1, 0, 0])])
        self.assertIn("quota", str(cm.exception))
        self.assertEqual([h.event_id for h in alice.recall("agent/alice", vector=[1, 0, 0, 0])], ["a1"])


if __name__ == "__main__":
    unittest.main()
