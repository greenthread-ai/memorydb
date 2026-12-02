# memorydb (Python SDK)

A small client for the MemoryDB `memoryd` HTTP API, using only the standard library (Python ≥ 3.10).

```sh
pip install -e sdk/python      # from the repository root
```

```python
from memorydb import MemoryClient

mem = MemoryClient("http://127.0.0.1:7700")
mem.remember("team", "e1", "We adopted a beagle named Biscuit.")   # server embeds (needs a provider)
for hit in mem.recall("team", text="what is our dog called", k=3):
    print(hit.score, hit.event_id, hit.text)
```

- **Errors:** each HTTP status maps to a typed exception (`InvalidArgument`, `NotFound`, `AlreadyExists`, `ResourceExhausted`, `Unavailable`, …).
- **Retries:** connection errors, 429 and 503 are retried; a retried `remember` is an identical, idempotent replay.
- **Testing:** `memorydb.testing.memoryd()` starts a throwaway server.

See the repository README for the full API, the multi-agent demo and the MCP endpoint.
