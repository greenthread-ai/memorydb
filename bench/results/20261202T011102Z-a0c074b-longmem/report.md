# Long-memory retrieval evaluation — 20261202T011102Z-a0c074b

LongMemEval cleaned S (`xiaowu0162/longmemeval-cleaned@98d7416c24c778c2fee6e6f3006e7a073259d48f/longmemeval_s_cleaned.json`, sha256 `d6f21ea9d60a0d56f34a05b609c79c88a451d2ae03597821ea3d5a9678c3a442`, MIT), seeded stratified subset: 60 questions (seed 20261202, 10 per type; abstention and no-evidence questions excluded). Each haystack turn is one raw event; k=10; reranker candidates 30; recency half-life 30 days with now = question date. Primary metrics are session level (relevant = answer sessions); secondary are turn level (relevant = has_answer turns). Recall@k = at least one relevant unit in the top k.

Ingest: map[chunks:45521 embed_cache_hits:18233 embed_cache_misses:27288 questions:60 seconds:797.583038374 turns:29866]

## Session level (primary)

| variant | R@1 | R@5 | R@10 | recall_all@10 | NDCG@10 | MRR | p50 ms | p95 ms |
|---|---|---|---|---|---|---|---|---|
| dense | 0.850 | 1.000 | 1.000 | 0.961 | 0.915 | 0.918 | 14 | 19 |
| lexical | 0.867 | 0.933 | 0.950 | 0.919 | 0.878 | 0.894 | 13 | 146 |
| hybrid | 0.917 | 1.000 | 1.000 | 0.975 | 0.948 | 0.951 | 24 | 46 |
| hybrid+rerank | 0.967 | 1.000 | 1.000 | 0.965 | 0.955 | 0.981 | 2415 | 3154 |
| hybrid+rerank+recency | 0.967 | 1.000 | 1.000 | 0.974 | 0.962 | 0.981 | 2485 | 3259 |

## Turn level (secondary, n = 60 questions with has_answer turns)

| variant | R@1 | R@5 | R@10 | NDCG@10 | MRR |
|---|---|---|---|---|---|
| dense | 0.433 | 0.800 | 0.900 | 0.614 | 0.589 |
| lexical | 0.417 | 0.767 | 0.833 | 0.604 | 0.574 |
| hybrid | 0.550 | 0.833 | 0.933 | 0.698 | 0.680 |
| hybrid+rerank | 0.417 | 0.800 | 0.867 | 0.630 | 0.582 |
| hybrid+rerank+recency | 0.450 | 0.800 | 0.867 | 0.628 | 0.601 |

## Session-level Recall@5 by question type

| type | dense | lexical | hybrid | hybrid+rerank | hybrid+rerank+recency |
|---|---|---|---|---|---|
| knowledge-update (n=10) | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |
| multi-session (n=10) | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |
| single-session-assistant (n=10) | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |
| single-session-preference (n=10) | 1.00 | 0.60 | 1.00 | 1.00 | 1.00 |
| single-session-user (n=10) | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |
| temporal-reasoning (n=10) | 1.00 | 1.00 | 1.00 | 1.00 | 1.00 |

## fixtures/real (same variants)

| variant | R@1 | R@5 | R@10 | MRR |
|---|---|---|---|---|
| dense | 0.909 | 1.000 | 1.000 | 0.944 |
| lexical | 0.455 | 0.576 | 0.667 | 0.510 |
| hybrid | 0.576 | 0.818 | 0.848 | 0.681 |
| hybrid+rerank | 0.909 | 1.000 | 1.000 | 0.942 |
| hybrid+rerank+recency | 0.909 | 1.000 | 1.000 | 0.942 |

## Hypotheses (fixed before the run)

| id | hypothesis | met | evidence |
|---|---|---|---|
| H1 | hybrid Recall@5 >= dense Recall@5 (LongMemEval, session level) | true | hybrid 1.000 vs dense 1.000 |
| H2 | hybrid+rerank Recall@1 > hybrid Recall@1 (LongMemEval, session level) | true | hybrid+rerank 0.967 vs hybrid 0.917 |
| H3 | fixtures/real: every variant Recall@10 = 1.0 and MRR >= dense MRR - 0.02 | false | dense R@10 1.000 MRR 0.944; lexical R@10 0.667 MRR 0.510; hybrid R@10 0.848 MRR 0.681; hybrid+rerank R@10 1.000 MRR 0.942; hybrid+rerank+recency R@10 1.000 MRR 0.942 |

Limits: 60-question subset of 500 (cost); dense-only embedding model nomic-embed-text-v1.5 Q8; one reranker; retrieval metrics only (no answer generation); LongMemEval histories are synthetic chat logs.
