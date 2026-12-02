package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Long-memory retrieval quality (V0.3 Phase 4): reported beside the gates,
// never changing them. Hypotheses were fixed in .klaudia/GOAL.md before the run.

type lmAgg struct {
	N           int     `json:"n"`
	Recall1     float64 `json:"recall_at_1"`
	Recall5     float64 `json:"recall_at_5"`
	Recall10    float64 `json:"recall_at_10"`
	RecallAll10 float64 `json:"recall_all_at_10"`
	NDCG10      float64 `json:"ndcg_at_10"`
	MRR         float64 `json:"mrr_at_10"`
}

type lmVariant struct {
	Variant       string           `json:"variant"`
	Session       lmAgg            `json:"session_level"`
	SessionByType map[string]lmAgg `json:"session_level_by_type"`
	Turn          lmAgg            `json:"turn_level"`
	LatencyP50    float64          `json:"latency_p50_ms"`
	LatencyP95    float64          `json:"latency_p95_ms"`
	Fixture       lmAgg            `json:"fixture_real"`
}

type lmRun struct {
	RunID      string         `json:"run_id"`
	Official   bool           `json:"official_fixed_design"`
	Design     map[string]any `json:"design"`
	Selected   []string       `json:"selected_question_ids"`
	Ingest     map[string]any `json:"ingest"`
	Variants   []lmVariant    `json:"variants"`
	Hypotheses []struct {
		ID, Text, Evidence string
		Met                bool
	} `json:"hypotheses"`
}

func renderLongmem(dir string) string {
	var r lmRun
	if readJSON(filepath.Join(dir, "results.json"), &r) != nil || len(r.Variants) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## Long-memory retrieval quality (V0.3; supplementary, gates unchanged)\n\n")
	fmt.Fprintf(&b, "From `%s`: LongMemEval cleaned S (`%v`, MIT), a seeded stratified subset of %d questions (10 per type), each haystack turn ingested as a raw event (%v turns, %v chunks). The design and hypotheses were fixed before the run (`.klaudia/GOAL.md` Phase 4). Session level is primary (relevant = answer sessions); turn level is secondary (relevant = has_answer turns). Recall@k = at least one relevant unit in the top k.\n\n",
		dir, r.Design["dataset"], len(r.Selected), r.Ingest["turns"], r.Ingest["chunks"])
	if !r.Official {
		b.WriteString("**Not the fixed design (smoke run): do not cite.**\n\n")
	}
	fmt.Fprintf(&b, "| variant | session R@1 | session R@5 | session NDCG@10 | session MRR | turn R@1 | turn R@5 | turn MRR | fixture R@10 | fixture MRR | p50 ms | p95 ms |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, v := range r.Variants {
		fmt.Fprintf(&b, "| %s | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.0f | %.0f |\n", v.Variant,
			v.Session.Recall1, v.Session.Recall5, v.Session.NDCG10, v.Session.MRR,
			v.Turn.Recall1, v.Turn.Recall5, v.Turn.MRR, v.Fixture.Recall10, v.Fixture.MRR, v.LatencyP50, v.LatencyP95)
	}
	b.WriteString("\n**Hypotheses (fixed before the run):**\n\n")
	for _, h := range r.Hypotheses {
		mark := "NOT MET"
		if h.Met {
			mark = "MET"
		}
		fmt.Fprintf(&b, "- %s: %s — **%s** (%s)\n", h.ID, h.Text, mark, h.Evidence)
	}
	// Plain-language reading computed from the numbers.
	get := func(n string) lmVariant {
		for _, v := range r.Variants {
			if v.Variant == n {
				return v
			}
		}
		return lmVariant{}
	}
	d, h, hr := get("dense"), get("hybrid"), get("hybrid+rerank")
	b.WriteString("\n**Reading:**\n\n")
	if d.Session.Recall5 == 1 && h.Session.Recall5 == 1 {
		b.WriteString("- Session-level Recall@5 is at its ceiling (1.0) for dense and hybrid on this subset, so H1 cannot discriminate between them; Recall@1, NDCG and MRR are the informative metrics.\n")
	}
	fmt.Fprintf(&b, "- Hybrid vs dense: session R@1 %.3f vs %.3f, turn R@1 %.3f vs %.3f.\n", h.Session.Recall1, d.Session.Recall1, h.Turn.Recall1, d.Turn.Recall1)
	fmt.Fprintf(&b, "- Reranking: session R@1 %.3f → %.3f, but turn R@1 %.3f → %.3f, at p50 %.0f ms → %.0f ms. The reranker is better at picking the right conversation than the exact evidence turn, and it is expensive on this machine.\n",
		h.Session.Recall1, hr.Session.Recall1, h.Turn.Recall1, hr.Turn.Recall1, h.LatencyP50, hr.LatencyP50)
	if h.Fixture.Recall10 < d.Fixture.Recall10 {
		fmt.Fprintf(&b, "- On the small fixtures/real suite, hybrid (R@10 %.3f) and lexical (%.3f) fall below dense (%.3f); hybrid+rerank recovers (%.3f). Hybrid was the default for text queries when this was measured; as a result the default is now dense (user decision 2026-12-02).\n",
			h.Fixture.Recall10, get("lexical").Fixture.Recall10, d.Fixture.Recall10, hr.Fixture.Recall10)
	}
	types := make([]string, 0)
	for t := range d.SessionByType {
		types = append(types, t)
	}
	sort.Strings(types)
	var weak []string
	for _, t := range types {
		if l := get("lexical").SessionByType[t].Recall5; l < 1 {
			weak = append(weak, fmt.Sprintf("%s %.2f", t, l))
		}
	}
	if len(weak) > 0 {
		fmt.Fprintf(&b, "- Lexical alone misses at session R@5 on: %s.\n", strings.Join(weak, ", "))
	}
	b.WriteString("- Limits: 60 of 500 questions; one embedding model and one reranker; retrieval metrics only, no answer generation.\n")
	return b.String()
}
