"""Stdlib-only HTTP client for MemoryDB (``memoryd``).

Example::

    from memorydb import MemoryClient, chunk

    mem = MemoryClient("http://127.0.0.1:7700")
    mem.remember("team", "e1", "We adopted a beagle named Biscuit.",
                 conversation_id="c1", chunks=[chunk("We adopted a beagle named Biscuit.", vec)])
    hits = mem.recall("team", vector=vec, k=5)
    for h in hits:
        print(h.score, h.event_id, h.text)

With a server-side embedding provider (``MEMORY_EMBED_PROVIDER``), omit
``chunks`` and use ``recall(..., text="...")``.

Retries: connection failures, 503 and 429 are retried with exponential
backoff. ``remember`` is safe to retry because the server treats an
identical replay as idempotent (it returns the original IDs); the client
fixes ``created_at_ms`` before the first attempt so every retry is
identical. Each logical call carries one request ID across its retries.
"""

from __future__ import annotations

import json
import random
import socket
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from dataclasses import dataclass, field
from typing import Any, Iterable, Sequence

from .errors import ConnectionFailed, MemoryDBError, error_for

__all__ = ["MemoryClient", "Chunk", "ContextEvent", "Hit", "RecallResult", "RememberResult", "Event", "chunk"]


@dataclass(frozen=True)
class Chunk:
    """A byte range [byte_start, byte_end) of the event's UTF-8 text and its vector."""

    byte_start: int
    byte_end: int
    token_count: int
    vector: Sequence[float]

    def to_json(self) -> dict[str, Any]:
        return {"byte_start": self.byte_start, "byte_end": self.byte_end,
                "token_count": self.token_count, "vector": [float(x) for x in self.vector]}


def chunk(text: str, vector: Sequence[float], *, start: int = 0, end: int | None = None,
          token_count: int | None = None) -> Chunk:
    """Builds a Chunk from *character* offsets into ``text``.

    Offsets are converted to UTF-8 byte offsets (what the server stores).
    ``token_count`` defaults to a whitespace word count clipped to 1..256; pass
    the real model token count when you have it.
    """
    end = len(text) if end is None else end
    if not 0 <= start < end <= len(text):
        raise ValueError("chunk offsets out of range")
    bstart = len(text[:start].encode("utf-8"))
    bend = bstart + len(text[start:end].encode("utf-8"))
    tokens = token_count if token_count is not None else max(1, min(256, len(text[start:end].split())))
    return Chunk(bstart, bend, tokens, vector)


@dataclass
class Event:
    """An event for :meth:`MemoryClient.remember_many`."""

    event_id: str
    text: str
    conversation_id: str = "default"
    role: str = "user"
    ordinal: int = 0
    created_at_ms: int | None = None
    metadata: dict[str, Any] | None = None
    chunks: Sequence[Chunk] | None = None
    tokenizer: str | None = None
    supersedes: Sequence[str] | None = None
    ttl_seconds: int = 0  # 0 = never expires; after it the event is deleted and never returned

    def to_json(self, now_ms: int) -> dict[str, Any]:
        d: dict[str, Any] = {
            "event_id": self.event_id,
            "conversation_id": self.conversation_id,
            "ordinal": str(self.ordinal),
            "role": self.role,
            "text": self.text,
            "created_at_ms": str(self.created_at_ms if self.created_at_ms is not None else now_ms),
        }
        if self.metadata is not None:
            d["metadata_json"] = json.dumps(self.metadata, sort_keys=True, separators=(",", ":"))
        if self.chunks:
            d["chunks"] = [c.to_json() for c in self.chunks]
            d["tokenizer"] = self.tokenizer or "external"
        if self.supersedes:
            d["supersedes"] = list(self.supersedes)
        if self.ttl_seconds:
            d["ttl_seconds"] = str(int(self.ttl_seconds))
        return d


@dataclass(frozen=True)
class RememberResult:
    event_id: str
    event_pk: int
    chunk_ids: list[int]
    replayed: bool
    duplicate: bool = False   # dedupe: not stored; event_id is the existing event


@dataclass(frozen=True)
class ContextEvent:
    """A neighbouring event of a hit's conversation (position < 0 before, > 0 after)."""

    event_id: str
    role: str
    ordinal: int
    created_at_ms: int
    position: int
    text: str
    superseded_by: str = ""


@dataclass(frozen=True)
class Hit:
    chunk_id: int
    event_id: str
    namespace: str
    conversation_id: str
    role: str
    ordinal: int
    created_at_ms: int
    byte_start: int
    byte_end: int
    text: str
    score: float
    dense_rank: int = 0      # 1-based rank in the dense candidates (0 = absent)
    lexical_rank: int = 0    # 1-based rank in the lexical candidates (0 = absent)
    dense_score: float = 0.0
    lexical_score: float = 0.0
    superseded_by: str = ""     # event_id that replaced this one (include_superseded only)
    relevance: float = 0.0      # score before the recency adjustment
    context: tuple[ContextEvent, ...] = ()
    rerank_score: float = 0.0   # raw cross-encoder score when reranked


@dataclass
class RecallResult:
    """Hits best-first, plus provenance. Iterable and indexable like a list of Hit."""

    hits: list[Hit]
    backend: str
    profile_id: str
    eligible: int
    timings_ns: dict[str, int] = field(default_factory=dict)
    mode: str = ""
    reranked: bool = False

    def __iter__(self):
        return iter(self.hits)

    def __len__(self) -> int:
        return len(self.hits)

    def __getitem__(self, i: int) -> Hit:
        return self.hits[i]


def _i(v: Any) -> int:
    """protojson encodes 64-bit integers as strings."""
    return int(v) if v not in (None, "") else 0


class MemoryClient:
    """Client for one ``memoryd`` HTTP endpoint. Thread-safe (no shared mutable state)."""

    def __init__(self, url: str = "http://127.0.0.1:7700", *, timeout: float = 30.0,
                 retries: int = 3, backoff: float = 0.05, token: str | None = None) -> None:
        """``token`` is a bearer token from ``memoryctl token add`` (servers with
        MEMORY_AUTH_FILE); omit it for servers running without auth."""
        self.token = token
        self.url = url.rstrip("/")
        self.timeout = timeout
        self.retries = retries
        self.backoff = backoff

    # ------------------------------------------------------------ transport

    def _call(self, method: str, path: str, body: dict[str, Any] | None = None,
              request_id: str | None = None) -> dict[str, Any]:
        rid = request_id or uuid.uuid4().hex
        data = json.dumps(body).encode("utf-8") if body is not None else None
        last: Exception | None = None
        for attempt in range(self.retries + 1):
            if attempt:
                time.sleep(self.backoff * (2 ** (attempt - 1)) * (0.5 + random.random()))
            headers = {"Content-Type": "application/json", "X-Request-Id": rid}
            if self.token:
                headers["Authorization"] = "Bearer " + self.token
            req = urllib.request.Request(self.url + path, data=data, method=method,
                                         headers=headers)
            try:
                with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                    raw = resp.read()
                    return json.loads(raw) if raw else {}
            except urllib.error.HTTPError as e:
                try:
                    err = self._decode_error(e, rid)
                finally:
                    e.close()
                if e.code in (429, 503) and attempt < self.retries and "quota" not in str(err):
                    last = err
                    continue
                raise err from None
            except (urllib.error.URLError, ConnectionError, socket.timeout, TimeoutError) as e:
                last = e
                if attempt < self.retries:
                    continue
                raise ConnectionFailed(f"{method} {path}: {getattr(e, 'reason', e)}",
                                       request_id=rid) from None
        assert last is not None
        raise last  # pragma: no cover

    @staticmethod
    def _decode_error(e: urllib.error.HTTPError, rid: str) -> MemoryDBError:
        try:
            payload = json.loads(e.read() or b"{}")
            err = payload.get("error", {})
            return error_for(e.code, err.get("code", ""), err.get("message", e.reason), rid)
        except (ValueError, AttributeError):
            return error_for(e.code, "", str(e.reason), rid)

    # ------------------------------------------------------------- memory API

    def remember(self, namespace: str, event_id: str, text: str, *, conversation_id: str = "default",
                 role: str = "user", ordinal: int = 0, created_at_ms: int | None = None,
                 metadata: dict[str, Any] | None = None, chunks: Sequence[Chunk] | None = None,
                 tokenizer: str | None = None, profile_id: str | None = None,
                 supersedes: Sequence[str] | None = None, ttl_seconds: int = 0,
                 dedupe: bool = False) -> RememberResult:
        """Stores one raw event. Without ``chunks`` the server chunks and embeds the text
        (requires a configured embedding provider). Idempotent for identical retries.
        ``supersedes`` lists event IDs (same namespace) this event replaces; they are
        hidden from recall unless ``include_superseded=True``. ``ttl_seconds`` expires the
        event; with ``dedupe`` an identical live event (same role and text) is not stored and
        the result has ``duplicate=True`` and its ``event_id``."""
        ev = Event(event_id, text, conversation_id, role, ordinal, created_at_ms, metadata, chunks, tokenizer,
                   supersedes, ttl_seconds)
        return self.remember_many(namespace, [ev], profile_id=profile_id, dedupe=dedupe)[0]

    def remember_many(self, namespace: str, events: Iterable[Event], *,
                      profile_id: str | None = None, dedupe: bool = False) -> list[RememberResult]:
        """Stores a batch atomically (all or nothing). Raises ResourceExhausted on quota."""
        now_ms = int(time.time() * 1000)  # fixed before the first attempt: retries stay identical
        body: dict[str, Any] = {"namespace": namespace, "events": [e.to_json(now_ms) for e in events]}
        if profile_id:
            body["profile_id"] = profile_id
        if dedupe:
            body["dedupe"] = True
        out = self._call("POST", "/v1/events", body)
        return [RememberResult(r.get("duplicate_of") or r["event_id"], _i(r.get("event_pk")),
                               [_i(c) for c in r.get("chunk_ids", [])], bool(r.get("replayed", False)),
                               bool(r.get("duplicate", False))) for r in out.get("results", [])]

    def recall(self, namespace: str, *, text: str | None = None, vector: Sequence[float] | None = None,
               k: int = 10, conversation_id: str | None = None, mode: str | None = None,
               query_text: str | None = None, include_superseded: bool = False,
               recency_half_life_days: float = 0.0, context: int = 0, rerank: bool | None = None,
               rerank_candidates: int = 0) -> RecallResult:
        """Exact top-k search within ``namespace``.

        ``mode``: ``"hybrid"`` (default for text: meaning + exact words, fused by rank),
        ``"dense"`` (meaning; default for vector queries) or ``"lexical"`` (BM25 over the
        exact text; needs no embedding provider). With ``vector=``, pass ``query_text=``
        to use lexical or hybrid ranking alongside the precomputed vector.

        ``recency_half_life_days`` > 0 multiplies relevance by 2^(-age/half-life);
        ``context`` (0-10) adds that many neighbouring events before and after each
        hit (``Hit.context``); ``include_superseded`` also returns replaced events.
        ``rerank``: None = the server default (on when it has a reranker), True/False to
        force; ``rerank_candidates`` sets how many top candidates are rescored.
        """
        if (text is None) == (vector is None):
            raise ValueError("pass exactly one of text= or vector=")
        if mode is not None and mode not in ("dense", "lexical", "hybrid"):
            raise ValueError("mode must be dense, lexical or hybrid")
        body: dict[str, Any] = {"namespace": namespace, "top_k": k}
        if conversation_id is not None:
            body["conversation_id"] = conversation_id
        if mode is not None:
            body["mode"] = mode
        if include_superseded:
            body["include_superseded"] = True
        if recency_half_life_days:
            body["recency_half_life_days"] = float(recency_half_life_days)
        if context:
            body["context"] = int(context)
        if rerank is not None:
            body["rerank"] = bool(rerank)
        if rerank_candidates:
            body["rerank_candidates"] = int(rerank_candidates)
        if text is not None:
            body["text"] = text
        else:
            body["vector"] = {"values": [float(x) for x in vector]}  # type: ignore[union-attr]
            if query_text is not None:
                body["query_text"] = query_text
        out = self._call("POST", "/v1/search", body)
        hits = [Hit(_i(h.get("chunk_id")), h.get("event_id", ""), h.get("namespace", ""),
                    h.get("conversation_id", ""), h.get("role", ""), _i(h.get("ordinal")),
                    _i(h.get("created_at_ms")), int(h.get("byte_start", 0)), int(h.get("byte_end", 0)),
                    h.get("text", ""), float(h.get("score", 0.0)), int(h.get("dense_rank", 0)),
                    int(h.get("lexical_rank", 0)), float(h.get("dense_score", 0.0)),
                    float(h.get("lexical_score", 0.0)), h.get("superseded_by", ""),
                    float(h.get("relevance", h.get("score", 0.0))),
                    tuple(ContextEvent(c.get("event_id", ""), c.get("role", ""), _i(c.get("ordinal")),
                                       _i(c.get("created_at_ms")), int(c.get("position", 0)), c.get("text", ""),
                                       c.get("superseded_by", "")) for c in h.get("context", [])),
                    float(h.get("rerank_score", 0.0)))
                for h in out.get("hits", [])]
        timings = {k2: _i(v) for k2, v in (out.get("timings") or {}).items()}
        return RecallResult(hits, out.get("backend", ""), out.get("profile_id", ""), _i(out.get("eligible")), timings,
                            out.get("mode", ""), bool(out.get("reranked", False)))

    def forget(self, namespace: str, event_id: str) -> None:
        """Deletes an event with its chunks and vectors (logical deletion, not forensic erasure)."""
        q = urllib.parse.urlencode({"namespace": namespace})
        self._call("DELETE", f"/v1/events/{urllib.parse.quote(event_id, safe='')}?{q}")

    def stats(self) -> dict[str, Any]:
        """Engine counters (64-bit values converted to int)."""
        out = self._call("GET", "/v1/stats")
        return {k: (_i(v) if isinstance(v, str) and v.isdigit() else v) for k, v in out.items()}

    def health(self) -> bool:
        """True if the process is alive."""
        try:
            self._call("GET", "/healthz")
            return True
        except MemoryDBError:
            return False

    def ready(self) -> bool:
        """True if storage and the configured backend are usable."""
        try:
            self._call("GET", "/readyz")
            return True
        except MemoryDBError:
            return False
