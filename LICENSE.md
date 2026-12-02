MIT License

Copyright (c) 2026 Nick Glynn

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

---

Third-party code in this repository keeps its own terms:

- `third_party/sqlite/` — the SQLite amalgamation, which is in the public domain
  (https://sqlite.org/copyright.html).
- `internal/embed/wordpiece/vocab.txt` — the nomic-embed-text-v1.5 tokenizer
  vocabulary, from nomic-ai/nomic-embed-text-v1.5 on Hugging Face (Apache-2.0).

Models downloaded on demand into the git-ignored `models/` directory (never
committed), pinned by Hugging Face revision and SHA-256 in `scripts/`:

- nomic-embed-text-v1.5 GGUF (nomic-ai/nomic-embed-text-v1.5-GGUF) — Apache-2.0.
- bge-small-en-v1.5 GGUF (ggml-org/bge-small-en-v1.5-Q8_0-GGUF) — MIT.
- bge-reranker-v2-m3 GGUF (gpustack/bge-reranker-v2-m3-GGUF, Q8_0) — Apache-2.0.

Evaluation data downloaded on demand into the git-ignored `bench/data/` directory
(never committed), pinned by Hugging Face revision and SHA-256 in `bench/longmem/`:

- LongMemEval, cleaned S split (xiaowu0162/longmemeval-cleaned,
  `longmemeval_s_cleaned.json`) — MIT. Used only by `make bench-longmem`.
