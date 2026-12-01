package main

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// V0.1 measurements: write-to-searchable, concurrent search, the agent
// benchmark and the large tier, compared with the V0 baseline run. Reported
// alongside the fixed gates; never changes the verdict.

// v0Baseline is the last full V0 matrix run (engine before incremental
// publication and concurrent search).
var v0Baseline = "bench/results/20261130T223516Z-d3dd439"

type concLevel struct {
	Clients int     `json:"clients"`
	MedQPS  float64 `json:"median_qps"`
	MedP95  float64 `json:"median_p95_ms"`
	Scaling float64 `json:"qps_vs_1_client"`
}

type concResult struct {
	Dataset  string      `json:"dataset"`
	Backend  string      `json:"backend"`
	Batching string      `json:"batching"` // "on", "off", or "" (runs before Phase 5)
	Levels   []concLevel `json:"levels"`
}

type v01Matrix struct {
	RunID       string            `json:"run_id"`
	Environment map[string]string `json:"environment"`
	Append      []struct {
		Dataset    string  `json:"dataset"`
		Backend    string  `json:"backend"`
		Events     int     `json:"events_per_append"`
		MedAppend  float64 `json:"median_append_ms"`
		MedVisible float64 `json:"median_append_to_searchable_ms"`
	} `json:"append"`
	Concurrency []concResult                    `json:"concurrency"`
	Sustained   []sustained                     `json:"sustained"`
	Cases       []caseResult                    `json:"cases"`
	Skipped     []struct{ Case, Reason string } `json:"skipped"`
}

type agentCase struct {
	Size      int     `json:"size"`
	Dim       int     `json:"dim"`
	Backend   string  `json:"backend"`
	Agents    int     `json:"agents"`
	OpsPerS   float64 `json:"median_ops_per_s"`
	RecallP50 float64 `json:"median_recall_p50_ms"`
	RecallP95 float64 `json:"median_recall_p95_ms"`
	W2RP50    float64 `json:"median_write_to_recall_p50_ms"`
	W2RP95    float64 `json:"median_write_to_recall_p95_ms"`
	Errors    int     `json:"errors"`
}

type agentsRun struct {
	RunID       string            `json:"run_id"`
	Environment map[string]string `json:"environment"`
	Cases       []agentCase       `json:"cases"`
}

func renderV01(cur *v01Matrix, curDir string) string {
	var v0 v01Matrix
	haveV0 := readJSON(filepath.Join(v0Baseline, "results.json"), &v0) == nil
	agentsDir := latest("bench/results/*", "agents")
	var ag agentsRun
	haveAg := agentsDir != "" && readJSON(filepath.Join(agentsDir, "results.json"), &ag) == nil
	largeDir := latest("bench/results/*", "large")
	var lg v01Matrix
	haveLg := largeDir != "" && readJSON(filepath.Join(largeDir, "results.json"), &lg) == nil

	var b strings.Builder
	fmt.Fprintf(&b, "\n## V0.1 measurements (supplementary; the gates above are unchanged)\n\n")
	fmt.Fprintf(&b, "Sources: matrix `%s`", curDir)
	if haveV0 {
		fmt.Fprintf(&b, ", V0 baseline `%s`", v0Baseline)
	}
	if haveAg {
		fmt.Fprintf(&b, ", agents `%s`", agentsDir)
	}
	if haveLg {
		fmt.Fprintf(&b, ", large tier `%s`", largeDir)
	}
	b.WriteString(".\n")

	// 1. Write-to-searchable.
	if len(cur.Append) > 0 {
		fmt.Fprintf(&b, "\n### Write-to-searchable (median)\n\n*Append* = acknowledged (committed and published, so searchable by contract). *Visible* = append plus one verifying search of the whole namespace (V0's metric; at 256K the scan itself is ~5–10 ms).\n\n")
		fmt.Fprintf(&b, "| dataset | backend | events | V0 visible ms | V0.1 append ms | V0.1 visible ms | speedup (visible) |\n|---|---|---|---|---|---|---|\n")
		for _, a := range cur.Append {
			old := math.NaN()
			for _, o := range v0.Append {
				if o.Dataset == a.Dataset && o.Backend == a.Backend && o.Events == a.Events {
					old = o.MedVisible
				}
			}
			sp := "–"
			if !math.IsNaN(old) && a.MedVisible > 0 {
				sp = fmt.Sprintf("%.0fx", old/a.MedVisible)
			}
			fmt.Fprintf(&b, "| %s | %s | %d | %s | %.2f | %.2f | %s |\n", a.Dataset, a.Backend, a.Events, fmtMs(old), a.MedAppend, a.MedVisible, sp)
		}
	}

	// 2. Concurrent native search.
	if len(cur.Concurrency) > 0 {
		fmt.Fprintf(&b, "\n### Concurrent native search (closed loop, one handle)\n\nBatching *off* (batch_max=1) is the same-build control for Phase 5.\n\n| dataset | backend | batching | 1 client QPS | 4 clients QPS (scaling) | 8 clients QPS (scaling) | p95 @ 4 clients ms |\n|---|---|---|---|---|---|---|\n")
		for _, c := range cur.Concurrency {
			l := map[int]concLevel{}
			for _, x := range c.Levels {
				l[x.Clients] = x
			}
			bt := c.Batching
			if bt == "" {
				bt = "n/a"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %.0f | %.0f (%.2fx) | %.0f (%.2fx) | %.2f |\n", c.Dataset, c.Backend, bt, l[1].MedQPS,
				l[4].MedQPS, l[4].Scaling, l[8].MedQPS, l[8].Scaling, l[4].MedP95)
		}
		b.WriteString(phase2Criterion(cur.Concurrency))
		fmt.Fprintf(&b, "\nBrute-force exact search reads the whole eligible matrix per query, so concurrent throughput is bounded by memory bandwidth once the corpus no longer fits in cache (M2: ~100 GB/s shared by CPU and GPU). Cache-resident corpora scale with cores.\n")
	}

	// 3. Sustained 4-client (V0 serialized every call).
	if len(cur.Sustained) > 0 {
		fmt.Fprintf(&b, "\n### Sustained closed loop\n\n| dataset | backend | clients | V0 QPS | V0 p95 ms | V0.1 QPS | V0.1 p95 ms |\n|---|---|---|---|---|---|---|\n")
		for _, s := range cur.Sustained {
			oq, op := math.NaN(), math.NaN()
			for _, o := range v0.Sustained {
				if o.Dataset == s.Dataset && o.Backend == s.Backend && o.Clients == s.Clients {
					oq, op = o.QPS, o.Overall.P95
				}
			}
			fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %.0f | %.1f |\n", s.Dataset, s.Backend, s.Clients, fmtNum(oq), fmtMs(op), s.QPS, s.Overall.P95)
		}
	}

	// 4. Agents.
	if haveAg {
		fmt.Fprintf(&b, "\n### Multi-agent benchmark (Python SDK over HTTP, separate processes, 80/20 recall/remember)\n\n| corpus | backend | agents | ops/s | recall p50 | recall p95 | write→recall p50 | write→recall p95 | errors |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range ag.Cases {
			fmt.Fprintf(&b, "| %dx%d | %s | %d | %.0f | %.2f | %.2f | %.2f | %.2f | %d |\n", c.Size, c.Dim, c.Backend, c.Agents, c.OpsPerS,
				c.RecallP50, c.RecallP95, c.W2RP50, c.W2RP95, c.Errors)
		}
		if n := ag.Environment["notes"]; n != "" {
			fmt.Fprintf(&b, "\nRun notes: %s\n", n)
		}
	}

	// 5. Large tier.
	if haveLg {
		fmt.Fprintf(&b, "\n### Large synthetic tier (batch 1, median of per-run p95)\n\n| dataset | cpu p95 ms | metal p95 ms | metal speedup |\n|---|---|---|---|\n")
		for _, r := range speedups(lg.Cases) {
			fmt.Fprintf(&b, "| %s | %.2f | %.2f | %.2fx |\n", r.ds, r.cpu, r.metal, r.cpu/r.metal)
		}
		for _, s := range lg.Skipped {
			fmt.Fprintf(&b, "\nSkipped %s: %s\n", s.Case, s.Reason)
		}
	} else {
		fmt.Fprintf(&b, "\n### Large synthetic tier\n\nNot measured yet (`make bench-large` on a machine with ~6 GiB available).\n")
	}

	if hasBatchAB(cur.Concurrency) {
		b.WriteString(cycleOutcome(cur.Concurrency))
	} else {
		b.WriteString(recommendation(cur, &ag, haveAg, &lg, haveLg))
	}
	return b.String()
}

type speedRow struct {
	ds         string
	n          int
	cpu, metal float64
}

func speedups(cases []caseResult) []speedRow {
	m := map[string]*speedRow{}
	for _, c := range cases {
		if c.Batch != 1 {
			continue
		}
		r := m[c.Dataset]
		if r == nil {
			r = &speedRow{ds: c.Dataset, n: c.N}
			m[c.Dataset] = r
		}
		switch c.Backend {
		case "cpu":
			r.cpu = c.MedNatP95
		case "metal":
			r.metal = c.MedNatP95
		}
	}
	var out []speedRow
	for _, r := range m {
		if r.cpu > 0 && r.metal > 0 {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].n < out[j].n || (out[i].n == out[j].n && out[i].ds < out[j].ds) })
	return out
}

// recommendation states, from the measurements, whether the one allowed
// optimization cycle should be the batched-GPU dispatch.
func recommendation(cur *v01Matrix, ag *agentsRun, haveAg bool, lg *v01Matrix, haveLg bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n### Recommendation: batched-GPU optimization cycle\n\n")
	var evidence, missing []string
	signals, sources := 0, 0
	// a) Agent workload: Metal vs CPU aggregate throughput at the largest corpus, most agents.
	if haveAg {
		best := map[string]agentCase{}
		maxSize, maxAgents := 0, 0
		for _, c := range ag.Cases {
			maxSize, maxAgents = max(maxSize, c.Size), max(maxAgents, c.Agents)
		}
		for _, c := range ag.Cases {
			if c.Size == maxSize && c.Agents == maxAgents {
				best[c.Backend] = c
			}
		}
		if cp, mt := best["cpu"], best["metal"]; cp.OpsPerS > 0 && mt.OpsPerS > 0 {
			sources++
			r := mt.OpsPerS / cp.OpsPerS
			evidence = append(evidence, fmt.Sprintf("with %d agents at %dx%d, Metal sustains %.2fx the CPU's throughput (p95 recall %.0f vs %.0f ms)",
				maxAgents, maxSize, cp.Dim, r, mt.RecallP95, cp.RecallP95))
			if r >= 1.2 {
				signals++
			}
		}
	}
	// b) Large tier single-query speedup.
	if haveLg {
		rows := speedups(lg.Cases)
		if len(rows) > 0 {
			sources++
			top := rows[len(rows)-1]
			evidence = append(evidence, fmt.Sprintf("largest measured corpus %s: Metal %.2fx faster per query", top.ds, top.cpu/top.metal))
			if top.cpu/top.metal >= 1.8 {
				signals++
			}
		}
	}
	if !haveAg {
		missing = append(missing, "multi-agent benchmark (make bench-agents)")
	}
	if !haveLg {
		missing = append(missing, "large tier (make bench-large)")
	}
	// c) Native concurrency: does Metal saturate while queries queue?
	concSeen, concFlat := false, false
	for _, c := range cur.Concurrency {
		if c.Backend == "metal" && c.Batching != "off" && len(c.Levels) > 0 {
			last := c.Levels[len(c.Levels)-1]
			if strings.Contains(c.Dataset, "n65536") || strings.Contains(c.Dataset, "n262144") {
				concSeen = true
				evidence = append(evidence, fmt.Sprintf("Metal at %s scales only %.2fx from 1 to %d concurrent clients: concurrent queries each pay a full matrix read",
					c.Dataset, last.Scaling, last.Clients))
				if last.Scaling < 2 {
					concFlat = true // one signal for the concurrency source, however many datasets
				}
			}
		}
	}
	if concFlat {
		signals++
	}
	if concSeen {
		sources++
	} else {
		missing = append(missing, "native concurrency section (make bench at V0.1)")
	}
	b.WriteString("Evidence:\n\n")
	if len(evidence) == 0 {
		b.WriteString("- none yet\n")
	}
	for _, e := range evidence {
		fmt.Fprintf(&b, "- %s.\n", e)
	}
	if sources < 3 {
		fmt.Fprintf(&b, "\n**Pending:** %d of 3 evidence sources measured; missing: %s.\n", sources, strings.Join(missing, ", "))
		return b.String()
	}
	fmt.Fprintf(&b, "\nSignals: %d of 3 (agents: Metal >= 1.2x CPU throughput; large tier: Metal >= 1.8x per query; concurrency: Metal scales < 2x with clients).\n", signals)
	if signals >= 2 {
		b.WriteString("\n**Recommended.** Concurrent agents already produce natural batches. Scoring Q queued queries in one Metal dispatch reads the matrix once for all Q (a matrix-matrix product), which addresses both the fixed per-query command-buffer cost and the shared memory-bandwidth ceiling that caps concurrent throughput. Measure it against the same matrix, agent and large-tier runs. CPU blocked scoring is the matching control.\n")
	} else {
		b.WriteString("\n**Not recommended yet.** The measurements do not show a GPU advantage large enough under concurrency or at scale to justify the cycle; keep the CPU path as the default.\n")
	}
	return b.String()
}

func fmtMs(v float64) string {
	if math.IsNaN(v) {
		return "–"
	}
	return fmt.Sprintf("%.2f", v)
}

func fmtNum(v float64) string {
	if math.IsNaN(v) {
		return "–"
	}
	return fmt.Sprintf("%.0f", v)
}

// phase2Criterion evaluates the unchanged V0.1 Phase 2 criterion: CPU
// throughput at 4 concurrent clients >= 2.5x single-client throughput at
// 64K x 384, with the engine defaults (batching on when measured).
func phase2Criterion(cs []concResult) string {
	for _, want := range []string{"on", ""} {
		for _, c := range cs {
			if c.Dataset != "n65536-d384-ns1" || c.Backend != "cpu" || c.Batching != want {
				continue
			}
			var one, four concLevel
			for _, l := range c.Levels {
				switch l.Clients {
				case 1:
					one = l
				case 4:
					four = l
				}
			}
			if one.MedQPS == 0 || four.MedQPS == 0 {
				continue
			}
			x := four.MedQPS / one.MedQPS
			verdict := "NOT MET"
			if x >= 2.5 {
				verdict = "MET"
			}
			return fmt.Sprintf("\n**V0.1 Phase 2 criterion** (CPU, 64K×384, 4 clients ≥ 2.5× single-client throughput, engine defaults): %.0f vs %.0f QPS = **%.2fx — %s**.\n",
				four.MedQPS, one.MedQPS, x, verdict)
		}
	}
	return ""
}

func hasBatchAB(cs []concResult) bool {
	for _, c := range cs {
		if c.Batching == "off" {
			return true
		}
	}
	return false
}

// cycleOutcome reports the batched-scoring optimization cycle (V0.1 Phase 5)
// as a same-build A/B: batching on (engine default) vs off (batch_max=1).
func cycleOutcome(cs []concResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n### Optimization cycle outcome: batched scoring (same-build A/B, median across runs)\n\n")
	fmt.Fprintf(&b, "| dataset | backend | 4 clients off → on QPS | change | 8 clients off → on QPS | change | p95 @ 8 clients off → on ms |\n|---|---|---|---|---|---|---|\n")
	type key struct{ ds, be string }
	on, off := map[key]concResult{}, map[key]concResult{}
	var keys []key
	for _, c := range cs {
		k := key{c.Dataset, c.Backend}
		switch c.Batching {
		case "on":
			on[k] = c
			keys = append(keys, k)
		case "off":
			off[k] = c
		}
	}
	lv := func(c concResult, n int) concLevel {
		for _, l := range c.Levels {
			if l.Clients == n {
				return l
			}
		}
		return concLevel{}
	}
	for _, k := range keys {
		a, ok := off[k]
		if !ok {
			continue
		}
		o4, n4, o8, n8 := lv(a, 4), lv(on[k], 4), lv(a, 8), lv(on[k], 8)
		if o4.MedQPS == 0 || o8.MedQPS == 0 {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %.0f → %.0f | %+.0f%% | %.0f → %.0f | %+.0f%% | %.1f → %.1f |\n", k.ds, k.be,
			o4.MedQPS, n4.MedQPS, (n4.MedQPS/o4.MedQPS-1)*100, o8.MedQPS, n8.MedQPS, (n8.MedQPS/o8.MedQPS-1)*100,
			o8.MedP95, n8.MedP95)
	}
	b.WriteString("\nThe gates allow at most one targeted optimization cycle before reassessment; this report is that reassessment. ")
	b.WriteString("Batched scoring reads the matrix once per batch, so it raises concurrent throughput and cuts tail latency; ")
	b.WriteString("it does not change single-query latency, which is what the practical 2x gate measures.\n")
	return b.String()
}
