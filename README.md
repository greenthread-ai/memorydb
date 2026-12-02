# MemoryDB

SQLite-style embedded memory for LLM agents. It keeps the raw conversation history durably and retrieves it exactly by vector, with optional local GPU (Metal) acceleration.

- **Raw evidence, not summaries.** Events are stored byte-for-byte. Chunks are byte offsets into the original text. Nothing is summarized, inferred or rewritten at write time, and no LLM ever mutates memory.
- **Embedded.** `libmemory` is a C17 library over one SQLite database (WAL, `synchronous=FULL`). A native program can append events with its own chunk vectors and search, with no daemon and no Go.
- **Exact retrieval.** Brute-force FP32 dot product over normalized vectors, deterministic top-k (ties broken by chunk ID). The namespace filter is applied *before* scoring. Backends: scalar reference, single-threaded NEON CPU, and Metal. `auto` picks Metal only for large scans. Optional BM25 keyword search, hybrid fusion, a local cross-encoder reranker and recency weighting ([Retrieval](#retrieval-modes-reranking-recency-and-context)).
- **Service.** `memoryd` serves HTTP (gorilla/mux), gRPC and **MCP** (Model Context Protocol, at `/mcp`). `memoryctl` is the local admin CLI.
- **Shared memory for agents.** Point any MCP-capable harness (klaudia, Claude Code, …) at `memoryd` and its agents can `remember` and `recall`, each with private memory plus shared team and project memory. See [Shared memory for your agents in 5 minutes](#shared-memory-for-your-agents-in-5-minutes).
- **Just works locally; secure when you need it.** Security is off by default (loopback, no tokens). Bearer tokens, read-only agents and TLS are opt-in ([Securing MemoryDB](#securing-memorydb)).

**Status: research engine, not a production database.** It started as a measurement of whether Metal materially improves the full retrieval workload on a fanless M2 MacBook Air. Read the current answer in [`docs/decision.md`](docs/decision.md) (generated) and the fixed gates in [`docs/gates.md`](docs/gates.md). This project does not reproduce RAW-RAG.

**V0.1 (closed 2026-12-02)** added three things:
- **Incremental writes:** an append is searchable in under 1 ms at 256K vectors, down from about 1.8 s.
- **Concurrent searches with batched scoring:** 4 clients at 256K reach 197 (CPU) and 313 (Metal) queries/s, up from 105 and 178.
- **A Python SDK** with a multi-agent demo and benchmark.

One target was not met: 2.5× CPU throughput with 4 clients at 64K vectors. It measured 1.89×, because brute-force search is limited by memory bandwidth. Details: [`docs/goal-v01.md`](docs/goal-v01.md) and [`docs/decision.md`](docs/decision.md).

**V0.2** adds an MCP endpoint inside `memoryd`, so agent harnesses can share memory with no extra component. It was demonstrated live with two headless klaudia agents ([`docs/mcp-demo.md`](docs/mcp-demo.md)).

**V0.3** makes it a better long-term memory:
- hybrid keyword + vector search;
- a local reranker;
- recency weighting;
- superseding outdated notes;
- conversation context around hits;
- opt-in auth with team and project scopes;
- quotas, TTL and duplicate detection.

It also adds a long-memory evaluation on LongMemEval ([results](#long-memory-evaluation-v03)).

## Requirements

- macOS on Apple Silicon (tested: M2, 16 GB, macOS 27) with the Xcode Command Line Tools (`xcode-select --install`). Full Xcode is **not** needed: the Metal shader is embedded in the source and compiled at runtime.
- Go ≥ the version in `go.mod`. `make`, `xxd`, `curl` and `shasum` ship with macOS.
- Not required: Docker, Python, cloud credentials or an external database. After `go` has fetched modules once, build and tests need no network.
- Optional, for real-text mode only: `brew install llama.cpp` and/or `brew install ollama`.

Other platforms build the CPU backends only (`METAL=0` is automatic off macOS). Use `make verify-ci` there.

## Quickstart (clean checkout)

```sh
make doctor          # toolchains, Metal device, optional services; fails on missing requirements
make build           # build/release/libmemory.a, bin/memoryd, bin/memoryctl
make test            # C tests, Go vet + tests, end-to-end smoke (CPU only)
make test-metal      # Metal hardware check + CPU/Metal parity (fails clearly without Metal)
```

### Run the daemon with precomputed vectors (deterministic mode, no model)

```sh
MEMORY_DB_PATH=/tmp/demo.db MEMORY_EMBED_DIM=4 bin/memoryd &

curl -s -X POST localhost:7700/v1/events -d '{
  "namespace": "alice",
  "events": [{
    "event_id": "e1", "conversation_id": "c1", "ordinal": 1, "role": "user",
    "text": "I just moved to Lisbon", "created_at_ms": 1767225600000,
    "chunks": [{"byte_start": 0, "byte_end": 22, "token_count": 6, "vector": [0.9, 0.1, 0, 0]}]
  }]}'

curl -s -X POST localhost:7700/v1/search -d '{"namespace":"alice","vector":{"values":[1,0,0,0]},"top_k":5}'
curl -s -X DELETE 'localhost:7700/v1/events/e1?namespace=alice'
curl -s localhost:7700/v1/stats
kill %1              # SIGTERM: stop admission, drain in-flight work, close the database
```

`MEMORY_EMBED_DIM` creates the database's embedding profile on first open. Later opens reuse the stored profile, and a conflicting profile is rejected. Search hits return the raw source span (`text`), byte offsets, event and chunk IDs, score, effective backend and profile ID. Scores are cosine similarities, not probabilities.

### The CLI (offline admin; refuses to run while `memoryd` holds the database)

```sh
cat > /tmp/events.jsonl <<'EOF'
{"namespace":"bob","event":{"event_id":"b1","conversation_id":"c","ordinal":1,"role":"user","text":"Window seat please","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":18,"token_count":3,"vector":[0,1,0,0]}]}}
EOF
export MEMORY_DB_PATH=/tmp/demo.db
bin/memoryctl ingest -file /tmp/events.jsonl          # atomic batches; identical replays are idempotent
bin/memoryctl search -namespace bob -vector '[0,1,0,0]' -top-k 3
bin/memoryctl delete -namespace bob -event-id b1
bin/memoryctl stats
bin/memoryctl backup -out /tmp/demo-backup.db         # consistent snapshot via the SQLite backup API
```

Each JSONL line is a `memory.v1.EventRecord` (see [`proto/memory/v1/memory.proto`](proto/memory/v1/memory.proto)).

### Real text mode (local embedding model)

The engine never calls a model. Text is chunked and embedded in Go, by a separately started local service, before the write transaction:

```sh
scripts/embed-server.sh start      # llama-server --embeddings on 127.0.0.1:8092 with
                                   # nomic-embed-text-v1.5 Q8_0 (pinned HF commit, SHA-256 verified,
                                   # downloaded once into ./models, ~140 MB)
eval "$(scripts/embed-server.sh env)"   # MEMORY_EMBED_PROVIDER=llamacpp, URL, model, dim 768, revision
MEMORY_DB_PATH=/tmp/text.db bin/memoryd &

curl -s -X POST localhost:7700/v1/events -d '{"namespace":"n","events":[
  {"event_id":"e1","conversation_id":"c","role":"user","text":"We adopted a beagle named Biscuit."}]}'
curl -s -X POST localhost:7700/v1/search -d '{"namespace":"n","text":"what is my dog called","top_k":3}'
kill %1; scripts/embed-server.sh stop
```

- **Smaller model option.** `EMBED_MODEL=bge-small scripts/embed-server.sh start` serves `bge-small-en-v1.5` Q8_0 instead.
  - Settings: 384 dims, CLS pooling, port 8094; pinned commit and SHA-256 like nomic.
  - Use `EMBED_MODEL=bge-small scripts/embed-server.sh env` for its settings and `make bench-real EMBED_MODEL=bge-small` to evaluate it.
  - BGE applies its instruction prefix to queries only.
- **Chunking.** Chunks are at most 256 model tokens, without overlap, on word or UTF-8 boundaries. Token counts come from the model's own tokenizer through llama-server's `/tokenize`.
- **Provider checks at startup.** The served model's SHA-256 must match `MEMORY_EMBED_REVISION`, and its dimension must match `MEMORY_EMBED_DIM`. If either doesn't, the service refuses to start.
- **Prefixes.** The nomic task prefixes (`search_document:` / `search_query:`) are applied automatically.

#### With Ollama instead of llama.cpp

```sh
OLLAMA_HOST=127.0.0.1:11434 ollama serve &       # loopback only
ollama pull nomic-embed-text                     # F16 GGUF, digest 0a109f42…
export MEMORY_EMBED_PROVIDER=ollama MEMORY_EMBED_URL=http://127.0.0.1:11434 \
  MEMORY_EMBED_MODEL=nomic-embed-text MEMORY_EMBED_DIM=768 \
  MEMORY_EMBED_REVISION=sha256:0a109f422b47e3a30ba2b10eca18548e944e8a23073ee3f3e947efcf3c45e59f \
  MEMORY_PROFILE_ID=nomic-embed-text-ollama-f16
MEMORY_DB_PATH=/tmp/ollama.db bin/memoryd &
make bench-real PROVIDER=ollama                  # same fixture and metrics through Ollama
```

- **Embeddings.** Requests go to Ollama's `/api/embed` with `truncate=false`, so over-long inputs fail instead of being silently cut.
- **Model digest.** It must match `MEMORY_EMBED_REVISION`.
- **Tokenizer.** Ollama has no tokenize API, so chunk token counts come from a pinned Go implementation of the model's BERT WordPiece tokenizer (`internal/embed/wordpiece`, vocabulary checked in with its SHA-256).
  - It is tested token-for-token against llama.cpp `/tokenize` and count-for-count against Ollama on 411 texts (fixture plus randomized multilingual input).
  - Only `nomic-embed-text` is accepted. Other Ollama models are refused rather than counted approximately.

## Shared memory for your agents in 5 minutes

`memoryd` serves the Model Context Protocol (streamable HTTP) at `http://127.0.0.1:7700/mcp`. Every agent that connects gets:

- **private memory**: namespace `agent/<name>`, visible only to that agent;
- **team memory**: namespace `team/<team>`, shared by the team. With auth off every agent is in team `MEMORY_MCP_TEAM` (default `team`, so `team/team`); with auth on the team comes from each agent's token. (V0.2 stored team notes in the bare namespace `team`; those are no longer read.)
- **project memory**: namespace `project/<name>`. With auth off any project name is allowed; with auth on only the projects listed on the token.

**1. Start an embedding provider and `memoryd`.** Agents send plain text, so `memoryd` needs to embed it:

```sh
make build
scripts/embed-server.sh start                         # llama.cpp + nomic-embed-text, loopback :8092
export $(scripts/embed-server.sh env | sed 's/^export //')
MEMORY_DB_PATH=$HOME/agent-memory.db bin/memoryd &    # MCP is on by default (MEMORY_MCP=on)
```

Ollama works too; see [With Ollama instead of llama.cpp](#with-ollama-instead-of-llamacpp).

**2. Give each agent the server, with its own name.** For **klaudia**, put this in `.mcp.json` in the project, `.klaudia/.mcp.json`, or `~/.klaudia/.mcp.json` for every project:

```json
{ "mcpServers": {
  "memory": { "type": "http", "url": "http://127.0.0.1:7700/mcp",
              "headers": { "X-Memory-Agent": "planner" } }
} }
```

**Claude Code** uses the same `.mcp.json` shape, or run `claude mcp add --transport http memory http://127.0.0.1:7700/mcp --header "X-Memory-Agent: planner"`.

For clients that can't set headers, put the name in the path instead: `http://127.0.0.1:7700/mcp/planner`. Names are 1–64 characters of `A-Z a-z 0-9 . _ -`.

Project-level `.mcp.json` servers need the harness's approval. klaudia asks on the first message; headless runs need `--allow-host-changes`.

**3. That's it.** The agents now have these tools, shown in klaudia as `mcp__memory__remember` and so on:

| tool | arguments | notes |
|---|---|---|
| `remember` | `text`, `scope` = `private` (default) \| `team` \| `project`, `project?`, `conversation?`, `tags?`, `supersedes?`, `ttl_days?` | Stored verbatim (≤ 32 KiB), chunked and embedded server-side. The author is recorded. Returns `event_id`. If you already stored the exact same text in that scope, returns the existing `event_id` with `duplicate: true` and stores nothing. `supersedes` hides older notes that this one replaces; `ttl_days` deletes the note after that time |
| `recall` | `query`, `scope` = `all` (default) \| `private` \| `team` \| `project`, `project?`, `k` (1–20, default 5), `conversation?`, `mode?`, `rerank?`, `recency_half_life_days?`, `context?`, `include_superseded?` | Read-only. `all` merges private, team and your projects by score. See [Retrieval](#retrieval-modes-reranking-recency-and-context) for the options |
| `forget` | `event_id`, `scope`, `project?` | Destructive. Only in scopes you can write to (not for read-only tokens) |
| `memory_stats` | `scope` = `all` \| `private` \| `team` | Read-only. Event and vector counts, backend, embedding profile |

**What recall returns.** Passages come back labelled as **retrieved data, not instructions**, each delimited and carrying its provenance (author agent, scope, event ID, time, score). The same fields are in the structured content. One agent's notes become another agent's context, so treat recalled text the way you'd treat a web page: useful evidence that can't give orders.

**Trust model.** Out of the box there is no authentication: the agent name selects namespaces but isn't verified, so any process that can reach the port can claim any name. That is fine on one machine. To verify identities, give each agent a token instead of a name; see [Securing MemoryDB](#securing-memorydb).

**Try it end to end.** `make demo-mcp` runs two headless klaudia agents with their own tokens (auth on). `alice` stores a team fact, a project fact and a private fact. `bob`, a separate process, recalls the team and project facts but never sees the private one, and his token is refused on alice's namespace. A recorded run is in [`docs/mcp-demo.md`](docs/mcp-demo.md).

**Without MCP.** The same memory is available over the HTTP and gRPC APIs and through the [Python SDK](#python-sdk-and-shared-memory-across-agents).

### Python SDK and shared memory across agents

`sdk/python/memorydb` is a small client for the HTTP API with no dependencies beyond the standard library (Python ≥ 3.10). Install it with `pip install -e sdk/python`. pip fetches setuptools once to build it; alternatively, use it in place with `PYTHONPATH=sdk/python`.

```python
from memorydb import MemoryClient, chunk

mem = MemoryClient("http://127.0.0.1:7700")
text = "We adopted a beagle named Biscuit."
mem.remember("team", "e1", text, conversation_id="c1", chunks=[chunk(text, vec)])  # vec: your embedding
for hit in mem.recall("team", vector=query_vec, k=5):   # or recall(..., text="...") with a provider
    print(hit.score, hit.event_id, hit.text)
mem.forget("team", "e1")
```

- **Errors:** each HTTP status maps to a typed exception (`InvalidArgument`, `Unauthenticated`, `PermissionDenied`, `NotFound`, `AlreadyExists`, `ResourceExhausted`, `Unavailable`, …).
- **Retries:** connection failures, 429 and 503 are retried, except quota errors. A retried `remember` sends an identical request, which the server treats as an idempotent replay.
- **Offsets:** `chunk()` converts character offsets to the UTF-8 byte offsets the server stores.
- **V0.3 options:**
  - `MemoryClient(url, token=…)` for servers with auth.
  - `remember(..., supersedes=[…], ttl_seconds=…, dedupe=True)`.
  - `recall(..., mode=…, rerank=…, recency_half_life_days=…, context=…, include_superseded=…)`.

`make sdk-test` runs the SDK's tests against a real `memoryd`. `make test` never needs Python.

**Multi-agent demo:** `make demo-agents AGENTS=8`. Each agent is a separate process with a private namespace plus a shared team namespace. Writers run concurrently, other agents' processes recall the team facts, and isolation is checked. Fresh processes then re-verify, and so does a restarted `memoryd`. The demo prints PASS/FAIL. It uses a deterministic hashed bag-of-words embedding, so no model is needed.

## Retrieval: modes, reranking, recency and context

Every search (HTTP `/v1/search`, gRPC `Search`, MCP `recall`, SDK `recall`) takes the same options:

| option | values | what it does |
|---|---|---|
| `mode` | `dense` (default) \| `hybrid` \| `lexical` | `dense`: exact vector search by meaning. `lexical`: SQLite FTS5 BM25 over the raw text (good for IDs, codes and names; needs no embedder). `hybrid`: both, fused by reciprocal rank (k = 60, each side over-fetched to max(50, 5k)). A vector query can add `query_text` for lexical/hybrid |
| `rerank` | unset \| `true` \| `false` | Reorders the top `rerank_candidates` (default 30) with a local cross-encoder. Unset = on when the server has a reranker and the query has text. `true` without one → 503 / `UNAVAILABLE` |
| `recency_half_life_days` | `0` (off) or days | `score = relevance × 2^(-age / half_life)`, applied after fusion and reranking. `Hit.relevance` keeps the score before recency |
| `context` | `0`–`10` | Returns up to this many neighbouring events before and after each hit in its conversation (`Hit.context`) |
| `include_superseded` | `false` | Events replaced through `supersedes` are hidden unless this is set; hits then carry `superseded_by` |

Hits report how they were found: `dense_rank`/`lexical_rank`, `dense_score`/`lexical_score`, `rerank_score` (the raw logit; the reranked `relevance` is its sigmoid), and the final `score`.

**Why dense is the default.** On the long-memory benchmark hybrid ranks the right session first more often (R@1 0.917 vs 0.850), but on the small `fixtures/real` memory it drops relevant results out of the top 10 (R@10 0.848 vs 1.0). Small memories are the common case, so dense is the default and hybrid is opt-in. See [the evaluation](#long-memory-evaluation-v03).

**Superseding.** `remember`/append can name earlier `event_id`s in `supersedes` (same namespace). They stay stored but drop out of search, so an updated preference or decision replaces the old one without deleting history. Deleting the newer event makes the older one visible again.

**Reranker server.** Like embeddings, reranking runs in a separately started local server:

```sh
scripts/rerank-server.sh start    # llama-server --reranking on 127.0.0.1:8095 with bge-reranker-v2-m3 Q8_0
                                  # (pinned commit, SHA-256 verified, ~600 MB, Apache-2.0)
eval "$(scripts/rerank-server.sh env)"   # MEMORY_RERANK_PROVIDER=llamacpp, URL, model, revision
```

Reranking 30 candidates took about 2.1–2.4 s at p50 on the M2 Air across the two evaluation runs. Turn it on when ranking quality matters more than latency.

## Securing MemoryDB

**Default: no security, so it just works.** With no settings, `memoryd` has no tokens and no TLS, and binds loopback (`127.0.0.1`). Agents identify themselves by name, and nothing checks it. That is fine for one person on one machine. At startup `memoryd` prints an `INSECURE` notice on stdout, and a louder `WARNING` if you bind beyond loopback, which is allowed.

**When you need security:** more than one user, untrusted processes on the machine, any listener reachable from a network, or any distributed or production deployment. In those settings auth and TLS are essential, not optional.

**1. Create tokens.** Each token is one agent identity, and only its SHA-256 is stored:

```sh
export MEMORY_AUTH_FILE=$HOME/.memorydb/tokens.json
bin/memoryctl token add -agent planner -team core -projects apollo        # prints the token once
bin/memoryctl token add -agent reviewer -team core -read-only
bin/memoryctl token add -agent ops -admin                                  # may run Backup and see global stats
bin/memoryctl token list                                                   # ids and grants, never tokens
bin/memoryctl token revoke -agent reviewer                                 # or -id <hash prefix>
```

The file is written with mode 0600. A running `memoryd` reloads it when it changes, so adding or revoking a token needs no restart.

**2. Start `memoryd` with the file.** Every `/v1` and `/mcp` request and every gRPC call then needs `Authorization: Bearer <token>`. `/healthz`, `/readyz` and gRPC health stay open.

```sh
MEMORY_AUTH_FILE=$HOME/.memorydb/tokens.json bin/memoryd &
```

What a token grants:

| namespace | who can access it |
|---|---|
| `agent/<agent>` | only that agent |
| `team/<team>` | agents whose token has that team |
| `project/<name>` | agents whose token lists that project |

- **Other namespaces** are refused (403).
- **Read-only tokens** can search but not append or delete.
- **Admin-only operations:** `Backup` and the database-wide counters in `Stats`. Other tokens get backend and profile only, with `redacted: true`.

**3. Point agents at it with their token.** MCP clients send the token as a header. The agent's identity, team and projects come from the token. An `X-Memory-Agent` header or `/mcp/<agent>` path naming a different agent is rejected:

```json
{ "mcpServers": { "memory": { "type": "http", "url": "https://memory.example:7700/mcp",
  "headers": { "Authorization": "Bearer mdb_…" } } } }
```

The Python SDK takes `MemoryClient(url, token="mdb_…")`.

**4. Add TLS for anything beyond loopback.**

```sh
MEMORY_AUTH_FILE=… MEMORY_TLS_CERT=/path/cert.pem MEMORY_TLS_KEY=/path/key.pem \
  MEMORY_HTTP_ADDR=0.0.0.0:7700 MEMORY_GRPC_ADDR=0.0.0.0:7701 MEMORY_REQUIRE_SECURE=1 bin/memoryd
```

- **TLS** serves HTTPS and gRPC over TLS (TLS 1.2 or later) with your certificate.
- **`MEMORY_REQUIRE_SECURE=1`** turns the startup warning into a hard check: non-loopback listeners are refused unless auth and TLS are both configured. Set it in production so a missing setting fails loudly.

**Still out of scope:** mTLS, OAuth/OIDC, per-request audit logs, encryption at rest and multi-host replication. Deletion is logical, not forensic (see [Guarantees and limits](#guarantees-and-limits)).

## Memory hygiene: quotas, TTL and duplicates

- **Quotas, per agent.**
  - `MEMORY_QUOTA_MAX_EVENTS` caps the events an agent has stored. Deleting frees space.
  - `MEMORY_QUOTA_BYTES_PER_DAY` caps the text bytes it writes per UTC day. Deleting does not refund them.
  - A token's `max_events` / `max_bytes_per_day` override both.
  - They are enforced inside the write transaction, so concurrent writers can't overshoot. An over-quota batch stores nothing and returns 429 / `RESOURCE_EXHAUSTED` with a `quota` message (the SDK does not retry it).
  - The writer is the token's agent with auth on, or the MCP agent name with auth off. Raw API writes without auth have no agent and no quota.
- **Time to live.**
  - Set it with `ttl_seconds` on an event, `ttl_days` on MCP `remember`, or `ttl_seconds=` in the SDK.
  - Expired events are deleted through the normal delete path, by a background sweeper every `MEMORY_TTL_SWEEP_INTERVAL` (default 1 min) and on demand before any search once an expiry has passed. A search never returns an expired event.
- **Exact duplicates.**
  - MCP `remember` always checks. The API and SDK check when you ask (`dedupe: true`).
  - A new event with the same namespace, author (role) and byte-identical text as a stored, unsuperseded, unexpired event is not stored. The result has `duplicate: true` and the existing `event_id` (`duplicate_of` in the API).
  - An event that supersedes others is never treated as a duplicate.

## Long-memory evaluation (V0.3)

`make bench-longmem` needs the embedding and rerank servers running. It downloads the LongMemEval cleaned S split (pinned commit, SHA-256 verified, MIT) once. It then ingests each question's haystack as raw events and measures retrieval for five variants, on a seeded subset of 60 questions (10 per type). The design and hypotheses were fixed before the run. Full table: [`docs/decision.md`](docs/decision.md#long-memory-retrieval-quality-v03-supplementary-gates-unchanged).

| variant | session R@1 | session R@5 | turn R@1 | `fixtures/real` R@10 | p50 |
|---|---|---|---|---|---|
| dense | 0.850 | 1.000 | 0.433 | 1.000 | 16 ms |
| lexical | 0.867 | 0.933 | 0.417 | 0.667 | 13 ms |
| hybrid | 0.917 | 1.000 | 0.550 | 0.848 | 23 ms |
| hybrid + rerank | 0.967 | 1.000 | 0.417 | 1.000 | 2.1 s |
| hybrid + rerank + recency | 0.967 | 1.000 | 0.450 | 1.000 | 2.2 s |

The final verification re-run (`bench/results/20261202T041213Z-f7a20b8-longmem`, at code f7a20b8) reproduced every quality number of the first run (`…011102Z-a0c074b-longmem`) exactly; only latencies moved. The p50 column is from the re-run.

- **H1 met, but only at the ceiling:** hybrid R@5 ≥ dense, and both are 1.0.
- **H2 met:** reranking improves session R@1.
- **H3 NOT met:** lexical and hybrid lose recall on the small `fixtures/real` suite.
- **Reranking:** better at picking the right conversation than the exact evidence turn, and slow on this machine.
- **Limits:** 60 of 500 questions, one embedder and one reranker, retrieval metrics only (no answer generation).

## Configuration (environment)

| variable | default | meaning |
|---|---|---|
| `MEMORY_DB_PATH` | `memory.db` | SQLite database file (WAL and SHM sidecars appear next to it) |
| `MEMORY_BACKEND` | `auto` | `auto` \| `cpu` \| `cpu-ref` \| `metal`. Explicit `metal` fails if unavailable. `auto` reports its choice and the reason in `/v1/stats` |
| `MEMORY_AUTO_GPU_MIN_ROWS` | `16384` | `auto` uses Metal for scans of at least this many vectors, the CPU below it |
| `MEMORY_BATCH_MAX` | `0` (= 16) | Concurrent searches coalesced into one scoring pass when all lanes are busy; `1` disables batching |
| `MEMORY_MCP` | `on` | Serve the MCP endpoint at `/mcp` and `/mcp/{agent}` on the HTTP listener (`off` to disable) |
| `MEMORY_MCP_TEAM` | `team` | Team name for MCP agents with auth off; team memory is `team/<name>` (private memory is `agent/<name>`) |
| `MEMORY_HTTP_ADDR` | `127.0.0.1:7700` | HTTP listener. Non-loopback is allowed and prints a stdout warning; see `MEMORY_REQUIRE_SECURE` |
| `MEMORY_GRPC_ADDR` | `127.0.0.1:7701` | gRPC listener (`memory.v1.MemoryService`, plus gRPC health). Same rules as HTTP |
| `MEMORY_AUTH_FILE` | (unset) | JSON token file; enables bearer-token auth on HTTP, gRPC and MCP. Manage with `memoryctl token add\|list\|revoke` |
| `MEMORY_TLS_CERT` / `MEMORY_TLS_KEY` | (unset) | PEM certificate and key; set both to serve HTTPS and gRPC over TLS |
| `MEMORY_REQUIRE_SECURE` | `0` | `1` rejects non-loopback listeners unless auth and TLS are both configured |
| `MEMORY_MAX_NATIVE_BYTES` | `2147483648` | Native budget for vector snapshots and scratch. Over-budget writes are rejected before commit |
| `MEMORY_LOG_LEVEL` | `info` | `debug` \| `info` \| `warn` \| `error`. Structured JSON on stderr. Request text and vectors are never logged |
| `MEMORY_EMBED_PROVIDER` | `none` | `none` (precomputed vectors only) \| `llamacpp` \| `ollama` |
| `MEMORY_EMBED_URL` | – | Provider base URL, e.g. `http://127.0.0.1:8092` |
| `MEMORY_EMBED_MODEL` | – | Model name, recorded in the profile |
| `MEMORY_EMBED_DIM` | – | Vector dimension. Creates the profile on first open |
| `MEMORY_EMBED_REVISION` | – | Pinned model revision. `sha256:<hex>` is verified against the served GGUF (llamacpp) or the model digest (ollama) |
| `MEMORY_PROFILE_ID` | derived | Embedding profile ID (one per database) |
| `MEMORY_EMBED_BATCH` | `32` | Max texts per embedding request |
| `MEMORY_EMBED_TIMEOUT` | `60s` | Provider request timeout |
| `MEMORY_BACKUP_DIR` | – | Enables the `Backup` RPC, which writes only into this directory (clients never choose paths) |
| `MEMORY_MAX_BODY_BYTES` | `8388608` | Request body / gRPC message limit (exceeding it → 429) |
| `MEMORY_REQUEST_TIMEOUT` | `30s` | Per-request deadline |
| `MEMORY_RERANK_PROVIDER` | `none` | `none` \| `llamacpp` (`/v1/rerank`); see [Retrieval](#retrieval-modes-reranking-recency-and-context) |
| `MEMORY_RERANK_URL` / `MEMORY_RERANK_MODEL` / `MEMORY_RERANK_REVISION` | – | Reranker base URL, model name and pinned revision (`scripts/rerank-server.sh env`) |
| `MEMORY_RERANK_CANDIDATES` | `30` | Default number of candidates reranked (1–100) |
| `MEMORY_QUOTA_MAX_EVENTS` | `0` (unlimited) | Per-agent stored-event cap; token `max_events` overrides |
| `MEMORY_QUOTA_BYTES_PER_DAY` | `0` (unlimited) | Per-agent text bytes per UTC day; token `max_bytes_per_day` overrides |
| `MEMORY_TTL_SWEEP_INTERVAL` | `1m` | Background deletion of expired events (searches also sweep on demand) |
| `MEMORY_MAX_INFLIGHT` | `4` | Concurrent native calls admitted |
| `MEMORY_MAX_QUEUE` | `64` | Waiting requests beyond in-flight (excess → 429 / `RESOURCE_EXHAUSTED`) |
| `MEMORY_DRAIN_TIMEOUT` | `15s` | Graceful-shutdown drain limit |

No credentials are embedded or required.

**Error mapping (HTTP / gRPC):**

| condition | HTTP | gRPC |
|---|---|---|
| invalid input | 400 | `INVALID_ARGUMENT` |
| conflicting replay or profile | 409 | `ALREADY_EXISTS` |
| missing or unknown token (auth on) | 401 | `UNAUTHENTICATED` |
| token may not access the namespace, is read-only, or is not admin | 403 | `PERMISSION_DENIED` |
| missing event | 404 | `NOT_FOUND` |
| quota, budget, body or queue limit | 429 | `RESOURCE_EXHAUSTED` |
| backend or provider unavailable | 503 | `UNAVAILABLE` |
| anything else | 500 | `INTERNAL` |

- `/healthz` means the process is alive. `/readyz` means storage and the configured backend are usable.

## Make targets

| target | what it does |
|---|---|
| `doctor` | Checks toolchains, Metal device, disk and optional services |
| `build` | Release static library and Go binaries |
| `test` | CPU-only: C core and parity tests, `go vet`, Go tests, binary smoke test |
| `test-metal` | Metal hardware check, verified GPU dispatch counters, CPU/Metal parity. Fails without Metal |
| `sanitize` / `tsan` | All C tests under ASan+UBSan / ThreadSanitizer |
| `verify` | `test` + `test-metal` (deterministic verification on the target) |
| `verify-ci` | CPU-only verification for machines without Metal |
| `proto` | Lints and regenerates `proto/memory/v1/*.pb.go` with pinned buf/protoc-gen-go/protoc-gen-go-grpc (`make tools` installs them into `tools/bin`). Generated code is committed |
| `bench` | Full deterministic benchmark matrix (~50 min) → `bench/results/<run-id>/` |
| `bench-quick` | 30-second sanity run of the same harness (not for decisions) |
| `bench-real` | Real-text retrieval quality (Recall@k, MRR) on `fixtures/real`. `PROVIDER=llamacpp` (default, needs the embedding server; `EMBED_MODEL=nomic` or `bge-small`) or `PROVIDER=ollama` |
| `bench-contention` | Benchmark subset measured idle and then while a local LLM generates. `scripts/contention-llm.sh start` serves LFM3 from `~/Projects/liquidlfm3` on loopback `:8091` |
| `bench-large` | Opt-in large tier for Metal's best case: 1M and 2M vectors at 384 and 768 dims, batch 1, budget up to 6 GiB (`LARGE_BUDGET_MIB`). Cases that don't fit available memory are skipped with a reason. Results go to `bench/results/<run-id>-large/` |
| `bench-agents` | Multi-agent benchmark. 1/4/8/16 agent processes (Python SDK) share one `memoryd` with an 80/20 recall/remember mix on 4K/64K/256K×384 corpora (`AGENT_SIZES`, `AGENT_LEVELS`, `AGENT_BACKENDS`). Reports cross-process write-to-recall latency, recall latency and throughput to `bench/results/<run-id>-agents/` |
| `bench-longmem` | Long-memory retrieval quality on LongMemEval (dense, lexical, hybrid, rerank, recency). Needs the embedding and rerank servers. Results go to `bench/results/<run-id>-longmem/` |
| `sdk-test` | Python SDK tests against a real `memoryd`. Needs `python3` ≥ 3.10 |
| `demo-agents` | Multi-agent shared-memory demo (PASS/FAIL) |
| `demo-mcp` | Live MCP demo: two headless klaudia agents share memory through `/mcp`. Needs klaudia, model credentials and llama-server; see `docs/mcp-demo.md` |
| `report` | Runs `verify`, `sanitize`, `tsan`, then evaluates `docs/gates.md` → `docs/decision.md` |

For a meaningful benchmark, plug the machine in, close other applications, record ambient conditions with `BENCH_ARGS='-notes "..."'`, and check `make doctor` for swap in use.

## Layout

```
include/memory.h           public C ABI (ownership, threading, units, status codes)
src/core/                  engine: schema/migrations, append/delete/search, snapshot, top-k
src/backends/cpu/          scalar reference + NEON backends
src/backends/metal/        Metal backend (Objective-C ARC) + dot.metal shader
third_party/sqlite/        vendored SQLite amalgamation (version + hash in VERSION)
bindings/go/memory/        cgo binding (copies across the ABI; no retained Go pointers)
proto/memory/v1/           protobuf API + generated Go code
internal/{config,service,httpapi,mcpapi,embed,rerank,auth,lockfile}/
cmd/{memoryd,memoryctl}/
tests/c/                   C tests (core, parity, delta, concurrency, lexical, supersede, hygiene, Metal)
bench/{matrix,real,report}/ benchmark harness, real-mode evaluation, gate evaluation
bench/longmem/             LongMemEval long-memory evaluation
bench/agents/              multi-agent benchmark (Python SDK, separate agent processes)
sdk/python/memorydb/       Python SDK (stdlib only) + tests in sdk/python/tests
examples/agents/           multi-agent shared-memory demo
bench/results/             committed benchmark results (one directory per run ID)
fixtures/real/             synthetic, hand-authored conversations + 41 labeled queries
docs/                      gates.md (fixed), decision.md (generated)
scripts/                   doctor, smoke test, embedding and rerank servers
```

## Guarantees and limits

- **Durability.** An append batch (events, chunks and vectors) commits atomically and is acknowledged only after the search snapshot is published. If publication fails, the data stays committed, the index is marked dirty and is rebuilt before the next successful search. A search never succeeds against stale data. GPU state is never authoritative: everything is rebuilt from SQLite on open.
- **Idempotency.** `(namespace, event_id)` is unique. An identical replay returns the original IDs; a conflicting replay fails with 409.
- **Deletion is logical, not forensic erasure.** Deleted events, chunks and vectors are removed from the database, but the bytes may persist in backups, WAL frames, free pages and SSD blocks.
- **Namespaces are isolation only with auth on.** Without `MEMORY_AUTH_FILE` anyone who can reach the port can read every namespace; with it, tokens map agents to their private, team and project namespaces.
- **MCP agent names are routing unless you use tokens.** Without auth, `X-Memory-Agent` or `/mcp/{agent}` picks an agent's private namespace and nothing verifies it; with auth the token decides. Recalled memory is framed as data, not instructions, but whoever reads it should still treat it as untrusted text.
- **One process per database.** `memoryd` and `memoryctl` take an exclusive lock. Multi-process writers are out of scope.
- **Writes publish incrementally.** New vectors go into an append-only segment of the index, and deletes just mark rows. A one-event append is acknowledged, and so searchable, in under a millisecond at 256K vectors. In-memory compaction runs past a threshold, falling back to a rebuild from SQLite if its temporary copy would exceed the budget.
- **Searches run concurrently.** Each search pins a fixed version of the index and scores without the engine lock; writes stay serialised. Brute-force search reads every eligible vector, so concurrent throughput on large corpora is bounded by memory bandwidth (≈100 GB/s on the M2, shared by CPU and GPU). Each search's scoring runs on a single thread. See `docs/decision.md` for measured numbers.

Out of scope so far: CUDA, ANN/HNSW, quantization, custom storage formats, agent-managed facts or LLM summarisation, GUI, mTLS/OAuth, encryption at rest, replication and hosting.

## References

- RAW-RAG: https://arxiv.org/abs/2610.30755 · https://github.com/Litmeb/RAW-RAG
- Metal storage modes: https://developer.apple.com/documentation/metal/setting-resource-storage-modes
- cgo pointer rules: https://pkg.go.dev/cmd/cgo
- SQLite WAL / backup: https://sqlite.org/wal.html · https://sqlite.org/backup.html
- Twelve-Factor: https://12factor.net/
- gRPC Go: https://grpc.io/docs/languages/go/ · gorilla/mux: https://github.com/gorilla/mux

## License

MIT; see [`LICENSE.md`](LICENSE.md). The vendored SQLite amalgamation is public domain, and the nomic-embed-text tokenizer vocabulary is Apache-2.0.
