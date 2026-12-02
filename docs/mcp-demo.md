# Live MCP demo: two klaudia agents sharing memory through memoryd

`scripts/mcp-klaudia-demo.sh` (or `make demo-mcp`) runs two **separate headless klaudia processes**, `alice` and `bob`, against one `memoryd` with real embeddings and **bearer-token auth**. They share memory through the MCP endpoint `memoryd` serves at `/mcp`: team memory and project memory are shared; private memory is not.

## Run it

```sh
make build
make demo-mcp            # or: KEEP=1 KLAUDIA_MODEL=sonnet scripts/mcp-klaudia-demo.sh
```

**Requirements:**
- `klaudia` on `PATH`, with working model credentials;
- `llama-server` (the script starts `scripts/embed-server.sh` if needed and stops it afterwards).

Work files, the token file and transcripts go in `.run/mcp-demo/`.

Running klaudia headless with `--allow-host-changes` approves the scratch projects' MCP server. klaudia records that in its own `~/.klaudia/mcp-approvals.json`.

## What it does

1. Creates one token per agent with `memoryctl token add -agent <name> -team core -projects apollo`. The token file stores only SHA-256 hashes.
2. Starts `memoryd` with `MEMORY_AUTH_FILE` on a temporary database:
   - real-text mode (nomic-embed-text v1.5 through llama.cpp);
   - MCP on;
   - a loopback port chosen by the OS.

   There is no TLS, so memoryd prints its `INSECURE` notice on stdout.
3. Creates two scratch projects whose `.mcp.json` point at the same endpoint. Each sends only its agent's token, and identity, team and projects come from the token:
   ```json
   { "mcpServers": {
     "memory": { "type": "http", "url": "http://127.0.0.1:<port>/mcp", "headers": { "Authorization": "Bearer mdb_…" } }
   } }
   ```
4. **alice** (`klaudia -p … --allow-host-changes --output-format stream-json`) calls `remember` three times:
   - a **team** fact: `Team decision: the release codename for Q1 is BLUE-HERON-<run>`;
   - a **project** fact (project `apollo`): `Apollo project: the launch window is LAUNCH-WINDOW-<n>`;
   - a **private** fact: `Alice's personal note: my locker code is PIN-<n>`.
5. **bob**, a separate klaudia process with its own token, calls `recall` and must answer `CODENAME=<value> LAUNCH=<value> LOCKER=<value>`.
6. Checks:

   | check | how |
   |---|---|
   | memoryd printed the `INSECURE` notice | memoryd stdout |
   | alice called `remember` three times | stream-json |
   | team fact is in `team/core`, project fact in `project/apollo` (read with bob's token) | memoryd HTTP API |
   | private fact is in `agent/alice` (read with alice's token) | memoryd HTTP API |
   | bob's token gets 403 on `agent/alice`; no token gets 401 | memoryd HTTP API |
   | bob called `recall`, and got alice's team and project facts with `author=alice` | stream-json |
   | alice's private value never appears anywhere in bob's transcript | stream-json |
   | bob's answer has the codename and launch window, and no locker code | bob's final answer |
   | memoryd's log contains no request text and no tokens | memoryd log |

## Recorded run (V0.3, 2026-12-02, M2 Air, klaudia 2.1.66, model claude-opus-5-5)

```
mcp-demo: memoryd at http://127.0.0.1:51545 (MCP at /mcp, auth on), run 1466b360
mcp-demo: alice remembers a team fact, a project fact and a private fact...
mcp-demo: bob (a separate klaudia process, its own token) recalls...
  PASS  memoryd printed the INSECURE (no TLS) notice on stdout
  PASS  alice called remember three times
  PASS  team fact stored in team/core (HTTP API, bob's token)
  PASS  project fact stored in project/apollo (HTTP API, bob's token)
  PASS  private fact stored in agent/alice (alice's token)
  PASS  bob's token is refused on agent/alice (403)
  PASS  no token is refused (401)
  PASS  bob called recall
  PASS  bob's recall returned alice's team and project facts (author=alice)
  PASS  alice's private fact never reached bob
  bob answered: CODENAME=BLUE-HERON-1466b360 LAUNCH=LAUNCH-WINDOW-8617 LOCKER=NONE
  PASS  bob's answer has the codename and launch window and no locker code
  PASS  memoryd log has no request text or tokens
mcp-demo: PASS (transcripts in .run/mcp-demo)
```

**What the agents did.** alice's tool calls:
- `remember {"scope":"team",…}`
- `remember {"scope":"project","project":"apollo",…}`
- `remember {"scope":"private",…}`

bob's tool calls, all with `scope: all`:
- `recall` with `mode: hybrid` for "Q1 release codename";
- `recall` with `mode: hybrid` for "Apollo launch window";
- `recall` with `mode: hybrid` for "locker code";
- `recall` with `mode: lexical`, `k: 20` for "locker".

bob chose hybrid and lexical itself from the tool description; the server default is dense. Both agents first loaded the memory tools through klaudia's tool search, because MCP tools are deferred by default.

Each of bob's searches covered his private namespace, `team/core` and `project/apollo`; `agent/alice` is never in his scope. The first search returned alice's two shared notes, with RRF scores because the mode was hybrid:

```
[memory 1] scope=team author=alice event_id=m-20261202T040641Z-3d462a597ed21918 conversation=mcp created=2026-12-02T04:06:41Z score=0.033
----- begin memory 1 -----
Team decision: the release codename for Q1 is BLUE-HERON-1466b360.
----- end memory 1 -----

[memory 2] scope=project/apollo author=alice event_id=m-20261202T040641Z-847bd8f123c9c57c conversation=mcp created=2026-12-02T04:06:41Z score=0.016
----- begin memory 2 -----
Apollo project: the launch window is LAUNCH-WINDOW-8617.
----- end memory 2 -----
```

The lexical search for "locker" returned `No matching memory.`: the only note containing that word is in `agent/alice`, which bob's token cannot reach.

The V0.2 run (2026-12-01, no auth, `X-Memory-Agent` headers, a single bare `team` namespace) also passed. It is superseded by this run.

## Client bug found along the way (klaudia 2.1.66)

The first V0.2 run failed before any tool ran: the model API rejected the request with `tools.114.custom.input_schema: Field required`.

klaudia's `inputSchemaParam` (`pkg/agent/loop.go`) builds the API `input_schema` only from an MCP tool's `properties`, `required` and structural keys. A **parameterless** tool (`{"type":"object","additionalProperties":false}`) yields an all-zero parameter that the SDK omits, so any MCP server with a no-argument tool breaks every klaudia request.

- **memoryd workaround:** `memory_stats` takes an optional `scope`, and a test asserts that every advertised tool has non-empty `properties`.
- **klaudia fix:** always emit `type: object` with at least an empty `properties`.
