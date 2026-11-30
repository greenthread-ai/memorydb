# Real-mode retrieval evaluation — 20261130T223356Z-86848f4

Dense-only exact retrieval on the synthetic fixture (`fixtures/real`). Recall@k = at least one acceptable evidence event in the top k (recall_any). Not LLM answer accuracy; no reranker; not a RAW-RAG reproduction.

- Provider: llamacpp `b12110-cd959bae9`, model `bge-small-en-v1.5-q8_0.gguf` (sha256 `f046db1dc724cf4f6f0a0c5917e922823b73eb1d27b8f9a9c2797f7866974804`), tokenizer `llamacpp-tokenize:bge-small-en-v1.5@sha256:f046db1dc724cf4f6f0a0c5917e922823b73eb1d27b8f9a9c2797f7866974804`, dim 384, prefixes `` / `Represent this sentence for searching relevant passages:`
- Provider device (llama-server --list-devices): `available: BLAS: Accelerate (0 MiB, 0 MiB free); MTL0: Apple M2 (12124 MiB, 12123 MiB free) (offload not verified)` — provider acceleration is not engine acceleration
- Corpus: 96 events, 97 chunks, 1990 tokens (max 256 per chunk), profile `bge-small-en-v1.5-q8_0`, k=10
- Chunks per namespace: map[alice:39 bob:32 carol:26] (with k=10 a random ranking would already find a single relevant chunk with probability k/N; Recall@1 and MRR are the more discriminating metrics on a fixture this small)
- Env: Apple M2, macOS 27.2.1, go1.27.1, git 86848f4

| backend | device | queries (+/none) | Recall@1 | Recall@5 | Recall@10 | MRR | cross-ns hits | native p50/p95 ms | full text p50/p95 ms |
|---|---|---|---|---|---|---|---|---|---|
| cpu-neon | cpu | 33/8 | 0.818 | 1.000 | 1.000 | 0.894 | 0 | 0.037 / 0.085 | 5.63 / 5.94 |
| metal | Apple M2 | 33/8 | 0.818 | 1.000 | 1.000 | 0.894 | 0 | 0.201 / 0.241 | 5.80 / 6.07 |

Query embedding latency p50/p95: 5.56 / 5.88 ms (dominates full text search).

## By category (cpu-neon)

| category | positive | Recall@5 | Recall@10 | MRR |
|---|---|---|---|---|
| changed_preference | 4 | 1.000 | 1.000 | 0.583 |
| exact | 8 | 1.000 | 1.000 | 1.000 |
| multi_turn | 4 | 1.000 | 1.000 | 0.667 |
| namespace | 0 (4 no-evidence) | – | – | – |
| negative | 0 (4 no-evidence) | – | – | – |
| paraphrase | 17 | 1.000 | 1.000 | 0.971 |

## Backend parity (identical query vectors)

| pair | identical top-k | tie-only reorders | mismatches | max abs score diff | metrics equal |
|---|---|---|---|---|---|
| cpu-neon vs metal | 41 | 0 | 0 | 1.19e-07 | true |

## Per-query results (cpu-neon)

| id | category | ns | query | relevant | rank | top hit (score) |
|---|---|---|---|---|---|---|
| q01 | exact | alice | Quaybank | a1-01 | 1 | a1-01 (0.636) |
| q02 | exact | alice | Ricardo Mendes | a1-07 | 1 | a1-07 (0.601) |
| q03 | exact | alice | tram 28 | a1-03 | 1 | a1-03 (0.650) |
| q04 | exact | alice | moliceiro boat in Aveiro | a3-05 | 1 | a3-05 (0.526) |
| q05 | paraphrase | alice | Which city did I relocate to for work? | a1-01 | 1 | a1-01 (0.681) |
| q06 | multi_turn | alice | What is my dog called? | a2-03 | 3 | a2-02 (0.727) |
| q07 | multi_turn | alice | What breed is Biscuit? | a2-01 | 3 | a2-03 (0.647) |
| q08 | paraphrase | alice | Who is teaching me the local language? | a2-06 | 1 | a2-06 (0.592) |
| q09 | paraphrase | alice | When does the puppy need to see the veterinarian? | a3-04 | 1 | a3-04 (0.640) |
| q10 | paraphrase | alice | What food is my sister allergic to? | a3-03 | 1 | a3-03 (0.715) |
| q11 | changed_preference | alice | What diet do I follow these days? | a3-01 | 2 | a1-05 (0.690) |
| q12 | changed_preference | alice | What do I drink in the morning now? | a3-07 | 1 | a3-07 (0.664) |
| q13 | paraphrase | alice | What is the code for my locker at the gym? | a2-04,a2-05 | 1 | a2-04 (0.771) |
| q14 | negative | alice | Which football team do I support? |  | n/a | a1-07 (0.560) |
| q15 | negative | alice | How many children do I have? |  | n/a | a2-04 (0.551) |
| q16 | namespace | alice | Where does my brother Daniel live? |  | n/a | a1-03 (0.506) |
| q17 | namespace | alice | What is the name of my cat? |  | n/a | a2-02 (0.606) |
| q18 | exact | bob | Garmin Forerunner 265 | b1-04 | 1 | b1-04 (0.748) |
| q19 | exact | bob | Kafka to NATS | b2-02,b3-02 | 1 | b2-02 (0.713) |
| q20 | paraphrase | bob | Which race am I preparing for? | b1-01 | 2 | b1-03 (0.622) |
| q21 | paraphrase | bob | What programming language do I use in my job? | b2-01 | 1 | b2-01 (0.621) |
| q22 | paraphrase | bob | What did the physiotherapist diagnose? | b1-05 | 1 | b1-05 (0.604) |
| q23 | paraphrase | bob | When is my daughter's birthday? | b2-04 | 1 | b2-04 (0.673) |
| q24 | paraphrase | bob | What meal do I enjoy making in the evening? | b3-03 | 1 | b3-03 (0.720) |
| q25 | paraphrase | bob | Who looks after my teeth? | b3-04 | 1 | b3-04 (0.601) |
| q26 | multi_turn | bob | How far do I need to be running by August? | b1-03 | 1 | b1-03 (0.761) |
| q27 | multi_turn | bob | What kind of party does Lena want? | b2-04 | 1 | b2-04 (0.654) |
| q28 | changed_preference | bob | Do I want a window or an aisle seat on flights? | b3-01 | 2 | b2-06 (0.782) |
| q29 | changed_preference | bob | Is the message queue migration still happening this quarter? | b3-02 | 3 | b2-02 (0.627) |
| q30 | negative | bob | What is my wife's name? |  | n/a | b4-05 (0.464) |
| q31 | namespace | bob | Which medication am I allergic to? |  | n/a | b1-05 (0.494) |
| q32 | exact | carol | St. Michael's Hospital | c1-01 | 1 | c1-01 (0.693) |
| q33 | exact | carol | The Remains of the Day | c2-04 | 1 | c2-04 (0.695) |
| q34 | paraphrase | carol | What musical instrument am I learning? | c1-06 | 1 | c1-06 (0.651) |
| q35 | paraphrase | carol | What colour am I painting the lounge? | c1-05 | 1 | c1-05 (0.680) |
| q36 | paraphrase | carol | Which days do I work overnight? | c2-01 | 1 | c2-01 (0.676) |
| q37 | paraphrase | carol | Where do I want to go on vacation? | c2-02 | 1 | c2-02 (0.588) |
| q38 | paraphrase | carol | What antibiotic should doctors avoid giving me? | c1-03 | 1 | c1-03 (0.628) |
| q39 | paraphrase | carol | What is my pet's name? | c1-02 | 1 | c1-02 (0.639) |
| q40 | negative | carol | What car do I drive? |  | n/a | c3-01 (0.493) |
| q41 | namespace | carol | Who is my manager at Quaybank? |  | n/a | c1-01 (0.473) |

Quality gate (Recall@10 >= 0.8 on every backend, zero cross-namespace hits, backend parity): **true**
