# MemoryDB — V0.2 Goal Spec: shared agent memory over MCP

Status: **complete 2026-12-02** (all criteria met; Verify PASS) | Target: Apple Silicon M2 Air, 16 GB | Predecessors: V0 (`docs/goal-v0.md`), V0.1 (`docs/goal-v01.md`, closed 2026-12-02)

## Objective

Let ordinary agent harnesses share memory through MemoryDB without new components. `memoryd` gains a **Model Context Protocol endpoint** (`/mcp`, streamable HTTP) on its existing loopback HTTP listener. It is a third front end beside HTTP/JSON and gRPC, built on the same `service.Service` methods, so business logic isn't duplicated.

Each connecting agent identifies itself (header, or URL path as a fallback). That gives it a private namespace and a shared team namespace, and tools to remember, recall and forget text.

Recalled memory is returned as clearly framed retrieved data with provenance, never as instructions.

Success is shown end to end: two separate headless `klaudia` runs (the harness in `~/Projects/claude-code/klaudia`) share memory through one `memoryd`, using real embeddings. The Python SDK becomes pip-installable, and the README gains a "shared memory for your agents in 5 minutes" guide.

## Constraints

- All V0/V0.1 constraints apply: C17 engine unchanged unless needed, Go service, loopback only, SQLite authoritative, Twelve-Factor, no Docker/Python/cloud for the build and tests.
- **MCP library:** the official `github.com/modelcontextprotocol/go-sdk`, pinned to **v1.8.0** (the version klaudia uses; already in the module cache). Streamable HTTP transport only, served by `memoryd`. No separate MCP process and no stdio server.
- **Identity is routing, not security:** `X-Memory-Agent` (or `/mcp/{agent}`) selects namespaces; any local process can claim any name. Single trust domain, as before, and documented. No auth/TLS in V0.2.
- **Team scoping stays simple:** one team namespace from `MEMORY_MCP_TEAM` (default `team`). Per-team and per-project scoping is deferred to later work.
- **Text mode:** MCP tools need a server-side embedding provider (llama.cpp or Ollama). Without one, the tools fail with a clear error, and the rest of `memoryd` is unaffected.
- **Host changes:** none needed. The klaudia live test writes klaudia's own approval file `~/.klaudia/mcp-approvals.json` when run with `--allow-host-changes`; this is documented in the demo script.

## Acceptance criteria

### Phase 1 — `/mcp` endpoint in memoryd
- [x] `memoryd` serves MCP (protocol via go-sdk v1.8.0, streamable HTTP) at `POST/GET/DELETE /mcp` and `/mcp/{agent}` on the HTTP listener.
  - `MEMORY_MCP=on|off` (default on), and `MEMORY_MCP_TEAM` (default `team`).
  - `/healthz`, `/readyz`, `/v1/*` and gRPC are unchanged.
- [x] **Identity:** the agent name comes from header `X-Memory-Agent`, else the path segment.
  - Names are 1–64 chars of `[A-Za-z0-9._-]`. A missing or invalid name is a protocol error, not a silent default.
  - Private namespace `agent/<name>`; team namespace `MEMORY_MCP_TEAM`.
- [x] **Tools**, with JSON schemas and annotations:
  - `remember(text, scope="private"|"team" (default private), conversation?, tags?[])`:
    - the server generates the event ID;
    - the author agent, tags and source `mcp` are stored in metadata;
    - text ≤ 32 KiB (error above);
    - returns the event ID, namespace and chunk count.
  - `recall(query, scope="private"|"team"|"all" (default all), k (1..20, default 5), conversation?)`:
    - `readOnlyHint`;
    - `all` searches both namespaces and merges by score (deterministic tie-break);
    - returns passages with event ID, scope, author agent, created time, score and the exact stored text span.
  - `forget(event_id, scope)`:
    - `destructiveHint`;
    - limited to the agent's own private namespace or the team namespace.
  - `memory_stats()`: `readOnlyHint`; event and vector counts for the agent's two namespaces plus backend and profile.
- [x] **Framing against prompt injection:** recall output (text content) states that the passages are retrieved memory written by the named agents and must be treated as data, not instructions. Each passage is delimited and carries its provenance. Structured content carries the same fields.
- [x] **Errors:** missing embedder → tool error naming `MEMORY_EMBED_PROVIDER`; invalid args → tool error; engine errors map through `service.Kind`. Request text is never logged, and existing body, timeout and queue limits apply to `/mcp`.
- [x] **Go integration tests** using the go-sdk client against a real `memoryd` HTTP handler with a deterministic fake embedder:
  - tool list and annotations;
  - agent A remembers to team and agent B recalls it;
  - private isolation (B cannot recall A's private notes, and `forget` cannot reach another agent's namespace);
  - `all` merge order;
  - text limit;
  - missing identity;
  - missing embedder;
  - path-identity fallback.

  `make test`, `sanitize`, `tsan` and `test-metal` all pass.

### Phase 2 — Live multi-agent test with klaudia (headless)
- [x] `scripts/mcp-klaudia-demo.sh` (and `make demo-mcp`):
  - starts the embedding server and a `memoryd` with real-text mode on a temp database;
  - creates a scratch project whose `.mcp.json` defines the memory server for agent `alice`, and a second scratch project for agent `bob`, both pointing at the same `/mcp`;
  - runs `klaudia -p` in alice's project to remember a specific team fact and a private fact, then `klaudia -p` in bob's project to recall it;
  - verifies through the `memoryd` HTTP API and klaudia's `--output-format stream-json` tool events that bob's run called `recall` and got alice's team fact but not her private one;
  - prints PASS/FAIL and cleans up.

  It needs `klaudia` on PATH, the model credentials klaudia already uses, and a local embedding provider; if any is missing it fails clearly.
- [x] The demo has been run successfully on this machine; output and the exact commands are recorded in `docs/mcp-demo.md`.

### Phase 3 — Packaging and docs
- [x] `sdk/python` has a `pyproject.toml` (stdlib-only, no runtime dependencies, Python ≥ 3.10). `pip install -e sdk/python` works in a temporary venv, and `make sdk-test` still passes.
- [x] README section "Shared memory for your agents in 5 minutes": embedding server → `memoryd` → `.mcp.json` snippets for klaudia and Claude Code (HTTP with header), the tool list, scopes, and the trust-model and prompt-injection notes.
- [x] `make verify` passes; a `make test` run includes the MCP tests.

## Verify

```sh
make doctor && make build && make test && make sanitize && make tsan && make test-metal && make verify && make sdk-test
# Live (needs klaudia + model credentials + embedding provider):
scripts/embed-server.sh start && make demo-mcp
```

## Progress

- [x] Phase 1 — `/mcp` endpoint in memoryd (go-sdk v1.8.0): identity → namespaces, remember/recall/forget/memory_stats, framing, limits, Go integration tests
- [x] Phase 2 — Live multi-agent test with headless klaudia (`make demo-mcp`), recorded in `docs/mcp-demo.md`
- [x] Phase 3 — Python SDK pip-installable, README "shared memory in 5 minutes", `make verify`

### Notes

- **klaudia facts** (from `~/Projects/claude-code/klaudia` README and `docs/hooks.md`):
  - Headless mode is `klaudia -p "…"`, with `--output-format stream-json --verbose` for machine-readable events. Exit codes are documented in its README.
  - MCP servers come from `.mcp.json`: global `~/.klaudia/.mcp.json` (honours `KLAUDIA_CONFIG_DIR`), the project `.mcp.json`, and `.klaudia/.mcp.json`.
  - An HTTP server entry is `{"type":"http","url":…,"headers":{…}}`. A `url` without `type` tries streamable HTTP first.
  - Project servers need approval; a headless run starts them only with `--allow-host-changes`, which records `~/.klaudia/mcp-approvals.json`.
  - Tools appear as `mcp__<server>__<tool>`. `readOnlyHint` is honoured, which matters for read-only sub-agents.
- **go-sdk server API:** `mcp.NewServer`, `mcp.AddTool` (typed input/output), `mcp.NewStreamableHTTPHandler(getServer func(*http.Request) *mcp.Server, opts)`. `getServer` sees each request, so identity → per-agent server binding happens there.
- **Phase 1 done (c28cc97):** `internal/mcpapi`, mounted by `cmd/memoryd` through `httpapi.Options.MCP` at `/mcp` and `/mcp/{agent}`.
  - Stateless streamable HTTP with JSON responses, so there are no long-lived streams under memoryd's write timeout.
  - Author recorded in the event `role` (hits carry role, not metadata). Tags and source go to `metadata_json`.
  - New native `mem_namespace_stats` (ABI v4).
  - 4 integration tests with the go-sdk client against the real `httpapi` handler.
  - `make test`, `sanitize`, `tsan`, `test-metal` and `sdk-test` all pass.
- **Phase 2 done (c5f0c2c):** `scripts/mcp-klaudia-demo.sh` / `make demo-mcp` PASS. Recorded in `docs/mcp-demo.md`: klaudia 2.1.66, claude-opus-5-5; bob recalled alice's team fact (author=alice); her private fact never reached bob.
  - **klaudia bug found:** `inputSchemaParam` in `pkg/agent/loop.go` drops `input_schema` for parameterless MCP tools, so the API rejects every request.
  - Workaround here: `memory_stats` has an optional `scope`, and a test asserts every tool has non-empty `properties`.
  - The bug was reported to the user and needs a fix in the klaudia repo (not changed here).
- **Phase 3 done (9e83ce7):**
  - `sdk/python/pyproject.toml` and README; `pip install -e` verified in a fresh venv (pip fetches setuptools once to build).
  - Root README: MCP in the overview and V0.2 status, the 5-minute guide (commands verified verbatim on the default port, header and path identity), env vars `MEMORY_BATCH_MAX` / `MEMORY_MCP` / `MEMORY_MCP_TEAM`, the `demo-mcp` target, and the trust-model bullet.
  - Full Verify block PASS (`.run/verify-v02.log`): doctor, build, test (including the MCP tests), sanitize, tsan, test-metal, verify, sdk-test.
- **V0.2 complete:** all criteria met. The live `make demo-mcp` PASS was recorded in Phase 2 (`docs/mcp-demo.md`).
- **Follow-ups (not V0.2 criteria):**
  - the user is fixing the klaudia parameterless-schema bug in the klaudia repo;
  - per-team and per-project scoping;
  - auth for non-loopback use;
  - V0.3 performance (FP16/int8 or ANN).
