// Command report evaluates the fixed decision gates (docs/gates.md) against
// the latest benchmark and real-mode results and writes docs/decision.md
// plus a machine-readable gates.json next to the benchmark results.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---- inputs (subset of bench/matrix and bench/real JSON) ----

type dist struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
}

type runSummary struct {
	Wall      dist    `json:"wall"`
	Native    dist    `json:"native"`
	QPS       float64 `json:"qps"`
	GPUDisp   uint64  `json:"gpu_dispatches"`
	CPUDisp   uint64  `json:"cpu_dispatches"`
	Effective string  `json:"effective_backends"`
	Errors    int     `json:"errors"`
	NatPeak   uint64  `json:"native_bytes_peak"`
}

type caseResult struct {
	Dataset     string       `json:"dataset"`
	N           int          `json:"n"`
	Dim         int          `json:"dim"`
	Layout      int          `json:"namespaces"`
	EligibleAvg float64      `json:"eligible_per_query"`
	Backend     string       `json:"backend"`
	Batch       int          `json:"batch"`
	Runs        []runSummary `json:"runs"`
	MedWallP95  float64      `json:"median_wall_p95_ms"`
	MedNatP95   float64      `json:"median_native_p95_ms"`
	MedQPS      float64      `json:"median_qps"`
	Errors      int          `json:"errors"`
}

type parity struct {
	Dataset        string  `json:"dataset"`
	Pair           string  `json:"pair"`
	Mismatches     int     `json:"mismatches"`
	CrossNamespace int     `json:"cross_namespace_hits"`
	TieOnly        int     `json:"tie_only_reorders"`
	MaxScoreDiff   float64 `json:"max_abs_score_diff"`
}

type service struct {
	Dataset   string  `json:"dataset"`
	Backend   string  `json:"backend"`
	Transport string  `json:"transport"`
	Query     string  `json:"query"`
	MedP50    float64 `json:"median_p50_ms"`
	MedP95    float64 `json:"median_p95_ms"`
	Errors    int     `json:"errors"`
}

type minute struct {
	Footprint uint64 `json:"phys_footprint_bytes"`
	Native    uint64 `json:"native_bytes"`
}

type sustained struct {
	Dataset   string   `json:"dataset"`
	Backend   string   `json:"backend"`
	Clients   int      `json:"clients"`
	Duration  string   `json:"duration"`
	QPS       float64  `json:"qps"`
	Overall   dist     `json:"latency"`
	Minutes   []minute `json:"per_interval"`
	SwapDelta int64    `json:"swap_delta_bytes"`
	Errors    int      `json:"errors"`
}

type appendRes struct {
	Dataset    string  `json:"dataset"`
	Backend    string  `json:"backend"`
	Events     int     `json:"events_per_append"`
	MedVisible float64 `json:"median_append_to_searchable_ms"`
	Correct    int     `json:"read_your_write_ok"`
	Runs       int     `json:"runs"`
}

type cold struct {
	Dataset string  `json:"dataset"`
	Backend string  `json:"backend"`
	MedOpen float64 `json:"median_open_ms"`
}

type contention struct {
	URL          string       `json:"llm_url"`
	LLMRSSBytes  uint64       `json:"llm_rss_bytes"`
	Completions  int64        `json:"completions_during_run"`
	LLMErrors    int64        `json:"llm_errors"`
	Cases        []caseResult `json:"cases"`
	SwapDelta    int64        `json:"swap_delta_bytes"`
	SkippedCause string       `json:"skipped"`
}

type matrix struct {
	RunID       string            `json:"run_id"`
	Environment map[string]string `json:"environment"`
	Skipped     []struct {
		Case, Reason string
	} `json:"skipped"`
	Cases       []caseResult `json:"cases"`
	Cold        []cold       `json:"cold_open"`
	Parity      []parity     `json:"parity"`
	Append      []appendRes  `json:"append"`
	Service     []service    `json:"service"`
	Sustained   []sustained  `json:"sustained"`
	Contention  *contention  `json:"contention"`
	SwapBefore  uint64       `json:"swap_used_before_bytes"`
	SwapAfter   uint64       `json:"swap_used_after_bytes"`
	TotalErrors int          `json:"total_errors"`
}

type realBackend struct {
	Effective string `json:"effective"`
	Overall   struct {
		Recall1  float64 `json:"recall_at_1"`
		Recall5  float64 `json:"recall_at_5"`
		Recall10 float64 `json:"recall_at_10"`
		MRR      float64 `json:"mrr"`
		Positive int     `json:"positive_queries"`
	} `json:"overall"`
	Leaks   int                           `json:"cross_namespace_hits"`
	Latency map[string]map[string]float64 `json:"latency_ms"`
}

type realRun struct {
	RunID        string `json:"run_id"`
	ProviderKind string `json:"provider_kind"`
	Provider     struct {
		ModelPath string `json:"model_path"`
	} `json:"provider"`
	Backends []realBackend      `json:"backends"`
	EmbedMs  map[string]float64 `json:"embedding_ms"`
	Parity   []struct {
		Pair       string `json:"pair"`
		Mismatches int    `json:"mismatches"`
	} `json:"backend_parity"`
	Environment map[string]string `json:"environment"`
}

// ---- gate model ----

type check struct {
	Gate   string `json:"gate"`
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

type outcome struct {
	Generated     string   `json:"generated_utc"`
	BenchRun      string   `json:"bench_run"`
	RealRun       string   `json:"real_run"`
	ContentionRun string   `json:"contention_run,omitempty"`
	CodeSHA       string   `json:"code_sha"`
	Verified      []string `json:"verified_targets"`
	Checks        []check  `json:"checks"`
	Correctness   bool     `json:"correctness_pass"`
	Practical     bool     `json:"practical_pass"`
	Product       bool     `json:"product_pass"`
	Quality       bool     `json:"quality_pass"`
	OnM2          bool     `json:"measured_on_m2"`
	Verdict       string   `json:"verdict"`
	Provisional   bool     `json:"provisional"`
	Qualifiers    []string `json:"qualifiers"`
	Sensitivity   []string `json:"sensitivity"`
	VerdictWhy    string   `json:"verdict_reason"`
}

func main() {
	results := flag.String("results", "", "bench/matrix results dir (default: latest in bench/results)")
	real := flag.String("real", "", "bench/real results dir (default: latest *-real)")
	contDir := flag.String("contention", "", "contention results dir (default: latest run with a measured contention section)")
	flag.StringVar(&v0Baseline, "v0-baseline", v0Baseline, "last full V0 matrix run, for the V0.1 comparison")
	verified := flag.String("verified", "", "comma-separated make targets that passed in this invocation")
	out := flag.String("out", "docs/decision.md", "decision document")
	flag.Parse()
	if err := run(*results, *real, *contDir, *verified, *out); err != nil {
		fmt.Fprintln(os.Stderr, "report:", err)
		os.Exit(1)
	}
}

// latest returns the newest results dir of a kind: "real" (bench/real),
// "matrix" (a bench/matrix run without a contention section) or
// "contention" (a bench/matrix run whose contention section was measured).
// latest returns the newest results dir of a kind:
//   - "real": bench/real runs (*-real)
//   - "agents": bench/agents runs (*-agents)
//   - "large": bench-large matrix runs (*-large)
//   - "matrix": full bench/matrix runs (no suffix, no contention section, has cases)
//   - "contention": bench/matrix runs whose contention section was measured
func latest(pattern, kind string) string {
	dirs, _ := filepath.Glob(pattern)
	var keep []string
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "results.json")); err != nil {
			continue
		}
		suffix := ""
		for _, sfx := range []string{"-real", "-agents", "-large", "-longmem"} {
			if strings.HasSuffix(d, sfx) {
				suffix = sfx
			}
		}
		switch kind {
		case "real", "agents", "large", "longmem":
			if suffix == "-"+kind {
				keep = append(keep, d)
			}
		case "matrix", "contention":
			if suffix != "" {
				continue
			}
			var m matrix
			if readJSON(filepath.Join(d, "results.json"), &m) != nil || len(m.Cases) == 0 {
				continue
			}
			measured := m.Contention != nil && m.Contention.SkippedCause == "" && len(m.Contention.Cases) > 0
			if (kind == "matrix" && m.Contention == nil) || (kind == "contention" && measured) {
				keep = append(keep, d)
			}
		}
	}
	sort.Strings(keep) // run IDs start with a UTC timestamp
	if len(keep) == 0 {
		return ""
	}
	return keep[len(keep)-1]
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func run(resultsDir, realDir, contDir, verified, out string) error {
	if resultsDir == "" {
		resultsDir = latest("bench/results/*", "matrix")
	}
	if realDir == "" {
		realDir = latest("bench/results/*", "real")
	}
	if contDir == "" {
		contDir = latest("bench/results/*", "contention")
	}
	var cm matrix
	haveC := contDir != "" && readJSON(filepath.Join(contDir, "results.json"), &cm) == nil
	// Latest real-mode run per embedding provider (older runs predate
	// provider_kind and are llama.cpp).
	realByProvider := map[string]realRun{}
	realDirs := map[string]string{}
	if dirs, _ := filepath.Glob("bench/results/*-real"); len(dirs) > 0 {
		sort.Strings(dirs)
		for _, d := range dirs {
			var r realRun
			if readJSON(filepath.Join(d, "results.json"), &r) == nil {
				if r.ProviderKind == "" {
					r.ProviderKind = "llamacpp"
				}
				// One entry per provider+model (latest run wins).
				k := r.ProviderKind + ":" + strings.TrimSuffix(filepath.Base(r.Provider.ModelPath), ".gguf")
				realByProvider[k] = r
				realDirs[k] = d
			}
		}
	}
	o := &outcome{Generated: time.Now().UTC().Format(time.RFC3339), CodeSHA: gitSHA()}
	for _, v := range strings.Split(verified, ",") {
		if v = strings.TrimSpace(v); v != "" {
			o.Verified = append(o.Verified, v)
		}
	}
	var m matrix
	var rr realRun
	haveM := resultsDir != "" && readJSON(filepath.Join(resultsDir, "results.json"), &m) == nil
	haveR := realDir != "" && readJSON(filepath.Join(realDir, "results.json"), &rr) == nil
	if haveM {
		o.BenchRun = m.RunID
		o.OnM2 = strings.Contains(m.Environment["cpu"], "Apple M2")
	}
	if haveR {
		o.RealRun = rr.RunID
	}
	add := func(gate, name string, pass bool, f string, a ...any) {
		o.Checks = append(o.Checks, check{Gate: gate, Name: name, Pass: pass, Detail: fmt.Sprintf(f, a...)})
	}

	// ---------------- correctness ----------------
	has := func(t string) bool {
		for _, v := range o.Verified {
			if v == t {
				return true
			}
		}
		return false
	}
	add("correctness", "automated tests pass (make verify: C core/parity/Metal, Go, smoke)", has("verify"),
		"verified in this invocation: %v", o.Verified)
	add("correctness", "no sanitizer errors (ASan/UBSan, TSan)", has("sanitize") && has("tsan"),
		"make sanitize=%v, make tsan=%v", has("sanitize"), has("tsan"))
	add("correctness", "durability: raw bytes/results survive restart, delete, interrupted transaction", has("verify"),
		"tests/c/test_core.c delete_and_restart, interrupted_transaction (fork + crash before commit), publish_failure_never_stale run under make verify")
	mism, cross := 0, 0
	for _, p := range m.Parity {
		mism += p.Mismatches
		cross += p.CrossNamespace
	}
	realLeaks, realMism := 0, 0
	for _, r := range realByProvider {
		for _, b := range r.Backends {
			realLeaks += b.Leaks
		}
		for _, p := range r.Parity {
			realMism += p.Mismatches
		}
	}
	add("correctness", "zero namespace leakage", haveM && haveR && cross == 0 && realLeaks == 0,
		"bench parity cross-namespace hits %d over %d pairs; real-mode cross-namespace hits %d", cross, len(m.Parity), realLeaks)
	add("correctness", "backend parity vs scalar reference", haveM && mism == 0 && realMism == 0,
		"bench mismatches %d (tie-aware, |score diff| <= 1e-4), real-mode mismatches %d", mism, realMism)
	gpuOK, gpuRuns := true, 0
	for _, c := range m.Cases {
		if c.Backend != "metal" {
			continue
		}
		for _, r := range c.Runs {
			gpuRuns++
			want := uint64(r.Native.N) // one dispatch per successful measured call
			if r.GPUDisp != want || r.CPUDisp != 0 || r.Effective != "metal" {
				gpuOK = false
			}
		}
	}
	add("correctness", "Metal dispatch verified (native counters + hardware check)", haveM && gpuOK && gpuRuns > 0 && has("verify"),
		"%d metal runs: GPU dispatches == measured queries and 0 CPU dispatches in each; tests/c/test_metal.c hardware check under make verify", gpuRuns)
	add("correctness", "benchmark error count is zero", haveM && m.TotalErrors == 0, "total errors %d", m.TotalErrors)
	o.Correctness = allPass(o.Checks, "correctness")

	// ---------------- practical ----------------
	type key struct {
		ds    string
		batch int
	}
	byKey := map[key]map[string]caseResult{}
	for _, c := range m.Cases {
		k := key{c.Dataset, c.Batch}
		if byKey[k] == nil {
			byKey[k] = map[string]caseResult{}
		}
		byKey[k][c.Backend] = c
	}
	// P1: 4K p95 warm native <= 10 ms (every backend, batch 1).
	p1, worst4k := true, 0.0
	n4k := 0
	for _, c := range m.Cases {
		if c.N == 4096 && c.Batch == 1 {
			n4k++
			worst4k = math.Max(worst4k, c.MedNatP95)
			if c.MedNatP95 > 10 {
				p1 = false
			}
		}
	}
	add("practical", "4K-vector p95 warm native search <= 10 ms", haveM && n4k > 0 && p1,
		"worst 4K batch-1 native p95 across %d cases: %.3f ms", n4k, worst4k)
	// P2: auto no regression > 20% where it chose CPU.
	p2, nAutoCPU, worstReg := true, 0, -1.0
	for k, bk := range byKey {
		a, ok := bk["auto"]
		cpu, ok2 := bk["cpu"]
		if !ok || !ok2 || k.batch != 1 || !allCPU(a) {
			continue
		}
		nAutoCPU++
		reg := a.MedNatP95/cpu.MedNatP95 - 1
		worstReg = math.Max(worstReg, reg)
		if reg > 0.20 {
			p2 = false
		}
	}
	add("practical", "auto: no regression > 20% vs optimized CPU when it chooses CPU", haveM && nAutoCPU > 0 && p2,
		"%d cases where auto ran entirely on CPU; worst auto/cpu native p95 change %+.1f%%", nAutoCPU, worstReg*100)
	// P3: Metal >= 2x native p95 at a 64K+ scan with a valid p95.
	type sp struct {
		ds      string
		batch   int
		x, wall float64
		valid   bool
		samples int
	}
	var sps []sp
	for k, bk := range byKey {
		cpu, ok1 := bk["cpu"]
		mt, ok2 := bk["metal"]
		if !ok1 || !ok2 || cpu.EligibleAvg < 65536 {
			continue
		}
		// Batch 1: per-query native p95. Batch > 1: the workload latency is
		// per batch (wall), with one sample per batch.
		samples := minSamples(mt)
		x := cpu.MedNatP95 / mt.MedNatP95
		if k.batch > 1 {
			x = cpu.MedWallP95 / mt.MedWallP95
		}
		sps = append(sps, sp{k.ds, k.batch, x, cpu.MedWallP95 / mt.MedWallP95, samples >= 100, samples})
	}
	sort.Slice(sps, func(i, j int) bool {
		if sps[i].batch != sps[j].batch {
			return sps[i].batch < sps[j].batch
		}
		return sps[i].ds < sps[j].ds
	})
	// Rule 11: a >=2x case must reproduce in another full run of the same
	// engine code.
	others := otherMatrixRuns(resultsDir, m.Environment["git_sha"])
	reproduced := func(ds string) (int, []string) {
		n := 0
		var seen []string
		for _, om := range others {
			var cpu, mt float64
			for _, c := range om.Cases {
				if c.Dataset == ds && c.Batch == 1 {
					switch c.Backend {
					case "cpu":
						cpu = c.MedNatP95
					case "metal":
						mt = c.MedNatP95
					}
				}
			}
			if cpu > 0 && mt > 0 {
				seen = append(seen, fmt.Sprintf("%s %.2fx", om.RunID, cpu/mt))
				if cpu/mt >= 2 {
					n++
				}
			}
		}
		return n, seen
	}
	best, bestDS := 0.0, ""
	bestAny, bestAnyDS := 0.0, ""
	var parts []string
	for _, s := range sps {
		metric := "native"
		if s.batch > 1 {
			metric = "per-batch wall"
		}
		parts = append(parts, fmt.Sprintf("%s b%d %s %.2fx (p95 from %d samples/run)", s.ds, s.batch, metric, s.x, s.samples))
		if s.valid && s.x > best {
			best, bestDS = s.x, fmt.Sprintf("%s batch %d", s.ds, s.batch)
		}
		if s.wall > bestAny {
			bestAny, bestAnyDS = s.wall, fmt.Sprintf("%s batch %d", s.ds, s.batch)
		}
	}
	// Among valid cases reaching 2x, keep the best one that reproduces.
	repBest, repDS := 0.0, ""
	var unrep []string
	for _, s := range sps {
		if !s.valid || s.x < 2 {
			continue
		}
		n, seen := reproduced(s.ds)
		if n > 0 {
			if s.x > repBest {
				repBest, repDS = s.x, fmt.Sprintf("%s batch %d", s.ds, s.batch)
			}
		} else {
			unrep = append(unrep, fmt.Sprintf("%s at %.2fx did not reproduce (other runs of the same engine code: %s)",
				s.ds, s.x, strings.Join(seen, ", ")))
		}
	}
	detail := fmt.Sprintf("best valid case %s at %.2fx", bestDS, best)
	if len(unrep) > 0 {
		detail += "; NOT REPRODUCED (rule 11): " + strings.Join(unrep, "; ")
	}
	if repDS != "" {
		detail += fmt.Sprintf("; reproduced: %s at %.2fx", repDS, repBest)
	}
	add("practical", "64K+ dataset: Metal >= 2x faster in p95 native search at one realistic workload (reproduced)", haveM && repBest >= 2,
		"%s. All 64K+ cases: %s", detail, strings.Join(parts, "; "))
	if len(unrep) > 0 {
		o.Sensitivity = append(o.Sensitivity, "Without rule 11 (reproducibility), this run alone would pass the 2x criterion: "+strings.Join(unrep, "; ")+".")
	}
	if best < 2 && bestAny >= 2 {
		o.Sensitivity = append(o.Sensitivity, fmt.Sprintf(
			"If batch-16 cases (about 13 batch samples per run, so their p95 is effectively a max) were admitted, %s would reach %.2fx in wall p95 and the 2x criterion would pass. Rule 3 in docs/gates.md excludes them; a native batched kernel measured with >= 100 samples per run would settle this.",
			bestAnyDS, bestAny))
	}
	// P4: crossover demonstrated.
	var cross4 []string
	crossOK := false
	for _, dim := range []int{384, 768} {
		for _, layout := range []int{1, 10} {
			var rows []caseResult
			for _, c := range m.Cases {
				if c.Dim == dim && c.Layout == layout && c.Batch == 1 && c.Backend == "cpu" {
					rows = append(rows, c)
				}
			}
			sort.Slice(rows, func(i, j int) bool { return rows[i].EligibleAvg < rows[j].EligibleAvg })
			first := ""
			cpuWinsSmall := false
			for i, c := range rows {
				mt := byKey[key{c.Dataset, 1}]["metal"]
				if i == 0 && c.MedNatP95 < mt.MedNatP95 {
					cpuWinsSmall = true
				}
				if first == "" && mt.MedNatP95 < c.MedNatP95 {
					first = fmt.Sprintf("%.0f vectors/scan", c.EligibleAvg)
				}
			}
			if len(rows) == 0 {
				continue
			}
			if first == "" {
				first = "none in range (CPU faster everywhere)"
			}
			if cpuWinsSmall {
				crossOK = true
			}
			cross4 = append(cross4, fmt.Sprintf("d%d ns%d: Metal first faster at %s", dim, layout, first))
		}
	}
	add("practical", "crossover (or its absence) demonstrated", haveM && len(cross4) > 0,
		"%s; CPU wins the smallest scan in at least one layout: %v", strings.Join(cross4, "; "), crossOK)
	o.Practical = allPass(o.Checks, "practical")

	// ---------------- product signal ----------------
	svc := map[string]service{}
	for _, s := range m.Service {
		svc[s.Dataset+"/"+s.Transport+"/"+s.Query+"/"+s.Backend] = s
	}
	var svcParts []string
	bestImp := -1.0
	for _, s := range m.Service {
		if s.Backend != "cpu" {
			continue
		}
		mt, ok := svc[s.Dataset+"/"+s.Transport+"/"+s.Query+"/metal"]
		if !ok {
			continue
		}
		imp := 1 - mt.MedP95/s.MedP95
		svcParts = append(svcParts, fmt.Sprintf("%s %s %s: cpu %.3f -> metal %.3f ms p95 (%+.0f%%)", s.Dataset, s.Transport, s.Query, s.MedP95, mt.MedP95, -imp*100))
		if s.Query == "cached_vector" {
			bestImp = math.Max(bestImp, imp)
		}
	}
	sustPass := false
	var sustDetail string
	var sc, sm *sustained
	for i := range m.Sustained {
		switch m.Sustained[i].Backend {
		case "cpu":
			sc = &m.Sustained[i]
		case "metal":
			sm = &m.Sustained[i]
		}
	}
	if sc != nil && sm != nil {
		ratio := sm.QPS / sc.QPS
		matched := sm.Overall.P95 <= 1.10*sc.Overall.P95
		sustPass = ratio >= 2 && matched
		sustDetail = fmt.Sprintf("sustained %s %s, %d clients: cpu %.0f QPS @ p95 %.1f ms, metal %.0f QPS @ p95 %.1f ms (%.2fx, p95 matched within 10%%: %v)",
			sc.Dataset, sc.Duration, sc.Clients, sc.QPS, sc.Overall.P95, sm.QPS, sm.Overall.P95, ratio, matched)
	}
	add("product", ">=20% p95 improvement in full cached-vector recall at representative scale, or >=2x sustained throughput at matched p95",
		haveM && (bestImp >= 0.20 || sustPass), "best cached-vector p95 improvement %.0f%%. %s. %s", bestImp*100, strings.Join(svcParts, "; "), sustDetail)
	// Text recall reported separately, embedding share.
	if haveR && len(rr.Backends) > 0 {
		var tp []string
		for _, b := range rr.Backends {
			full := b.Latency["full_text_search"]["p50"]
			nat := b.Latency["native_search"]["p50"]
			tp = append(tp, fmt.Sprintf("%s: full text p50 %.2f ms vs native %.3f ms", b.Effective, full, nat))
		}
		emb := rr.EmbedMs["query_p50"]
		add("product", "full text recall reported separately (does embedding swamp gains?)", true,
			"query embedding p50 %.2f ms. %s. Embedding swamps the engine at fixture scale; at 64K×768 service level see text rows above", emb, strings.Join(tp, "; "))
	}
	// Budget / swap / growth.
	var peak uint64
	for _, c := range m.Cases {
		for _, r := range c.Runs {
			if r.NatPeak > peak {
				peak = r.NatPeak
			}
		}
	}
	add("product", "budget <= 2 GiB native allocations in default runs", haveM && peak > 0 && peak <= 2<<30,
		"peak native bytes %.0f MiB (budget 2048 MiB); over-budget 1M×768 cases skipped before allocation", float64(peak)/(1<<20))
	swapOK, growthOK := len(m.Sustained) > 0, len(m.Sustained) > 0
	var sw []string
	for _, s := range m.Sustained {
		if s.SwapDelta > 64<<20 {
			swapOK = false
		}
		lo, hi := uint64(math.MaxUint64), uint64(0)
		nat := map[uint64]bool{}
		for _, mi := range s.Minutes {
			lo, hi = min(lo, mi.Footprint), max(hi, mi.Footprint)
			nat[mi.Native] = true
		}
		if len(nat) > 1 || (lo > 0 && float64(hi-lo) > 0.10*float64(lo)) {
			growthOK = false
		}
		sw = append(sw, fmt.Sprintf("%s swap delta %+d MiB, footprint %.0f–%.0f MiB, native bytes constant: %v",
			s.Backend, s.SwapDelta>>20, float64(lo)/(1<<20), float64(hi)/(1<<20), len(nat) == 1))
	}
	add("product", "no sustained swapping attributable to engine", haveM && swapOK, "%s; whole-run swap %.0f -> %.0f MiB (other applications active)",
		strings.Join(sw, "; "), float64(m.SwapBefore)/(1<<20), float64(m.SwapAfter)/(1<<20))
	add("product", "no unbounded growth", haveM && growthOK, "%s", strings.Join(sw, "; "))
	o.Product = allPass(o.Checks, "product")

	// ---------------- quality ----------------
	qOK := len(realByProvider) > 0
	var qp []string
	var provs []string
	for k := range realByProvider {
		provs = append(provs, k)
	}
	sort.Strings(provs)
	for _, k := range provs {
		r := realByProvider[k]
		if len(r.Backends) == 0 {
			qOK = false
		}
		for _, b := range r.Backends {
			if b.Overall.Recall10 < 0.8 || b.Leaks > 0 {
				qOK = false
			}
			qp = append(qp, fmt.Sprintf("%s/%s Recall@1 %.3f, @5 %.3f, @10 %.3f, MRR %.3f (%d labeled queries, run %s)", k, b.Effective,
				b.Overall.Recall1, b.Overall.Recall5, b.Overall.Recall10, b.Overall.MRR, b.Overall.Positive, r.RunID))
		}
	}
	add("quality", "real fixture Recall@10 >= 0.8 on every backend, embedding provider and model (real retrieval works)", qOK, "%s", strings.Join(qp, "; "))
	o.Quality = allPass(o.Checks, "quality")

	// ---------------- qualifiers ----------------
	if haveM {
		notes := m.Environment["notes"]
		if strings.Contains(strings.ToLower(notes), "not a clean baseline") {
			o.Qualifiers = append(o.Qualifiers, "Benchmark baseline was not clean (operator notes: "+notes+")")
		}
		if m.SwapBefore > 1<<30 {
			o.Qualifiers = append(o.Qualifiers, fmt.Sprintf("%.1f GiB of swap was already in use when the benchmark started", float64(m.SwapBefore)/(1<<30)))
		}
		if !haveC {
			o.Qualifiers = append(o.Qualifiers, "Contention run (local LLM active) has not been measured; run `make bench-contention` with the LLM server up")
		}
		if sha := strings.TrimSuffix(m.Environment["git_sha"], "-dirty"); sha != "" && !strings.HasPrefix(o.CodeSHA, sha) {
			// Only a qualifier if measured code changed since the benchmark commit.
			err := exec.Command("git", "diff", "--quiet", sha, "HEAD", "--", "src", "include", "bindings", "internal", "third_party").Run()
			if err != nil {
				o.Qualifiers = append(o.Qualifiers, fmt.Sprintf("Benchmark ran at commit %s, but engine/service code has changed since (HEAD %s); rerun `make bench`", m.Environment["git_sha"], o.CodeSHA))
			}
		}
		if strings.HasSuffix(m.Environment["git_sha"], "-dirty") {
			o.Qualifiers = append(o.Qualifiers, "Benchmark ran from a working tree with uncommitted changes")
		}
		for _, s := range m.Skipped {
			o.Qualifiers = append(o.Qualifiers, "Skipped "+s.Case+": "+s.Reason)
		}
	}
	o.Provisional = len(o.Qualifiers) > 0

	// ---------------- verdict (docs/gates.md rule 9) ----------------
	switch {
	case !o.Correctness:
		o.Verdict, o.VerdictWhy = "NO-GO", "correctness/durability/isolation checks failed"
	case !haveM || !o.OnM2:
		o.Verdict, o.VerdictWhy = "UNVALIDATED", "no benchmark measurements from an Apple M2"
	case o.Practical && o.Product && o.Quality:
		o.Verdict, o.VerdictWhy = "GO", "correctness, practical, product-signal and quality gates all pass"
	default:
		cpuWins4k := false
		if c, ok := byKey[key{"n4096-d384-ns1", 1}]; ok && c["cpu"].MedNatP95 < c["metal"].MedNatP95 {
			cpuWins4k = true
		}
		noBenefit := true
		for _, s := range sps {
			if s.batch == 1 && s.x >= 1.2 {
				noBenefit = false
			}
		}
		if cpuWins4k && noBenefit {
			o.Verdict, o.VerdictWhy = "PIVOT", "CPU wins at personal-memory scale and Metal gives < 1.2x at every 64K+ workload"
		} else {
			var failed []string
			for _, c := range o.Checks {
				if !c.Pass {
					failed = append(failed, c.Gate+": "+c.Name)
				}
			}
			o.Verdict = "ITERATE"
			o.VerdictWhy = "GPU benefit is real but below the fixed targets; failing checks: " + strings.Join(failed, "; ")
		}
	}

	js, _ := json.MarshalIndent(o, "", "  ")
	if haveM {
		_ = os.WriteFile(filepath.Join(resultsDir, "gates.json"), js, 0o644)
	}
	if haveC {
		o.ContentionRun = cm.RunID
	}
	doc := render(o, &m, &rr, resultsDir, realDir)
	var cur v01Matrix
	if haveM && readJSON(filepath.Join(resultsDir, "results.json"), &cur) == nil {
		doc += renderV01(&cur, resultsDir)
	}
	if haveC {
		doc += renderContention(&cm, contDir)
	}
	if lm := latest("bench/results/*", "longmem"); lm != "" {
		doc += renderLongmem(lm)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(doc), 0o644); err != nil {
		return err
	}
	prov := ""
	if o.Provisional {
		prov = " (provisional)"
	}
	fmt.Printf("verdict: %s%s — %s\nwrote %s\n", o.Verdict, prov, o.VerdictWhy, out)
	return nil
}

func allPass(cs []check, gate string) bool {
	n := 0
	for _, c := range cs {
		if c.Gate == gate {
			n++
			if !c.Pass {
				return false
			}
		}
	}
	return n > 0
}

func allCPU(c caseResult) bool {
	for _, r := range c.Runs {
		if !strings.HasPrefix(r.Effective, "cpu-") || strings.Contains(r.Effective, "+") {
			return false
		}
	}
	return len(c.Runs) > 0
}

func minSamples(c caseResult) int {
	n := math.MaxInt
	for _, r := range c.Runs {
		n = min(n, r.Wall.N)
	}
	if n == math.MaxInt {
		return 0
	}
	return n
}

func gitSHA() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// otherMatrixRuns returns full bench/matrix runs (no contention section)
// other than resultsDir whose engine code is identical to sha's.
func otherMatrixRuns(resultsDir, sha string) []matrix {
	sha = strings.TrimSuffix(sha, "-dirty")
	dirs, _ := filepath.Glob("bench/results/*")
	var out []matrix
	for _, d := range dirs {
		if d == resultsDir || strings.HasSuffix(d, "-real") || strings.HasSuffix(d, "-agents") ||
			strings.HasSuffix(d, "-large") || strings.HasSuffix(d, "-longmem") {
			continue
		}
		var om matrix
		if readJSON(filepath.Join(d, "results.json"), &om) != nil || om.Contention != nil || len(om.Cases) == 0 {
			continue
		}
		if strings.HasSuffix(om.Environment["git_sha"], "-dirty") {
			continue
		}
		osha := om.Environment["git_sha"]
		if exec.Command("git", "diff", "--quiet", osha, sha, "--", "src", "include", "third_party").Run() != nil {
			continue
		}
		out = append(out, om)
	}
	return out
}
