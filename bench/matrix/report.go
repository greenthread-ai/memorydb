package main

import (
	"fmt"
	"strings"
)

func mb(v uint64) float64 { return float64(v) / (1 << 20) }

// markdownReport renders the human-readable report. It states what was
// measured and how, and never draws the GO/ITERATE/PIVOT conclusion (that
// is `make report` / docs/decision.md).
func markdownReport(r *report) string {
	var b strings.Builder
	e := r.Environment
	fmt.Fprintf(&b, "# MemoryDB benchmark — %s\n\n", r.RunID)
	fmt.Fprintf(&b, "Deterministic synthetic vectors (seed %s, %s). Measured on this machine only; nothing is inferred or extrapolated.\n\n",
		e["seed"], generatorVersion)
	fmt.Fprintf(&b, "## Environment\n\n| | |\n|---|---|\n")
	for _, k := range []string{"model", "cpu", "cpu_cores_perf", "cpu_cores_eff", "gpu_cores", "mem_bytes", "available_mem_bytes",
		"swap_used_bytes", "macos", "compiler", "native_build_flags", "go", "git_sha", "power", "low_power_mode", "thermal",
		"competing_processes", "embedding_profile", "notes"} {
		fmt.Fprintf(&b, "| %s | %s |\n", k, strings.ReplaceAll(e[k], "|", "/"))
	}
	fmt.Fprintf(&b, "\nStarted %s, finished %s. Process peak RSS %.0f MiB. Swap used before/after: %.0f / %.0f MiB. Errors: %d.\n\n",
		r.Started, r.Finished, mb(r.PeakRSS), mb(r.SwapBefore), mb(r.SwapAfter), r.TotalErrors)

	fmt.Fprintf(&b, "## Method\n\n")
	fmt.Fprintf(&b, "- k=10, %v independent runs per case, %v measured queries per run after %v warm-up queries; backend order rotates each run (alternating).\n",
		r.Options["runs"], r.Options["queries"], r.Options["warmup"])
	fmt.Fprintf(&b, "- *wall* = Go monotonic clock around one `mem_search` call through cgo (includes result copy); *native* = engine-internal monotonic time. GPU time is supplementary; conclusions use wall clock.\n")
	fmt.Fprintf(&b, "- Batch 16 = 16 sequential single-query calls; its latency is per batch of 16 (no native batched kernel yet).\n")
	fmt.Fprintf(&b, "- `cpu` = single-threaded NEON backend; `metal` = GPU dot products + CPU top-k; `auto` = metal for scans >= its threshold, cpu below.\n")
	fmt.Fprintf(&b, "- 10-namespace layout: N vectors spread round-robin over 10 namespaces; each query filters to one namespace and scans N/10 (filter before scoring).\n")
	fmt.Fprintf(&b, "- *Cold open* = process-level `mem_open` (snapshot rebuild from SQLite + backend init incl. Metal shader compile) with the OS page cache warm; not a cold-boot disk read.\n")
	fmt.Fprintf(&b, "- Tokens are not vectors: 1M raw tokens is only ~3,907 chunks of 256 tokens under ideal packing; the real fixture has 96 events / 96 chunks. The 4K case covers personal-memory scale.\n\n")

	if len(r.Skipped) > 0 {
		fmt.Fprintf(&b, "## Skipped\n\n| case | reason |\n|---|---|\n")
		for _, s := range r.Skipped {
			fmt.Fprintf(&b, "| %s | %s |\n", s.Case, s.Reason)
		}
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "## Datasets\n\n| dataset | vector sha256 | build s | ingest vectors/s | DB MiB | snapshot est MiB | reused |\n|---|---|---|---|---|---|---|\n")
	for _, d := range r.Datasets {
		m := d.Manifest
		fmt.Fprintf(&b, "| %s | `%s` | %.1f | %.0f | %.0f | %.0f | %v |\n", d.Name, m.VectorSHA256[:16], m.BuildSeconds,
			m.IngestVectorsSec, mb(m.DBBytes), mb(d.Estimate), d.Reused)
	}

	fmt.Fprintf(&b, "\n## Native search (median across runs)\n\n| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range r.Cases {
		var fp, nb uint64
		eff := ""
		if len(c.Runs) > 0 {
			last := c.Runs[len(c.Runs)-1]
			fp, nb, eff = last.Footprint, last.NativeCur, last.Effective
		}
		fmt.Fprintf(&b, "| %s | %.0f | %s | %d | %.3f | %.3f | %.3f | %.3f | %.0f | %.0f | %.0f | %s | %d |\n", c.Dataset, c.EligibleAvg,
			c.Backend, c.Batch, c.MedWallP50, c.MedWallP95, c.MedWallP99, c.MedNatP95, c.MedQPS, mb(fp), mb(nb), eff, c.Errors)
	}

	// Speedup table: metal vs cpu p95 wall, per dataset and batch.
	fmt.Fprintf(&b, "\n## Metal vs optimized CPU (p95 wall, median across runs)\n\n| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |\n|---|---|---|---|---|---|---|\n")
	type key struct {
		d string
		b int
	}
	idx := map[key]map[string]*caseResult{}
	var keys []key
	for _, c := range r.Cases {
		k := key{c.Dataset, c.Batch}
		if idx[k] == nil {
			idx[k] = map[string]*caseResult{}
			keys = append(keys, k)
		}
		idx[k][c.Backend] = c
	}
	for _, k := range keys {
		cpu, metal, auto := idx[k]["cpu"], idx[k]["metal"], idx[k]["auto"]
		if cpu == nil || metal == nil {
			continue
		}
		autoS, autoR := "–", "–"
		if auto != nil {
			autoS = fmt.Sprintf("%.3f", auto.MedWallP95)
			autoR = fmt.Sprintf("%+.0f%%", (auto.MedWallP95/cpu.MedWallP95-1)*100)
		}
		fmt.Fprintf(&b, "| %s | %d | %.3f | %.3f | %.2fx | %s | %s |\n", k.d, k.b, cpu.MedWallP95, metal.MedWallP95,
			cpu.MedWallP95/metal.MedWallP95, autoS, autoR)
	}

	fmt.Fprintf(&b, "\n## Metal time breakdown (median of run p50s, ms)\n\n| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |\n|---|---|---|---|---|---|---|\n")
	for _, c := range r.Cases {
		if c.Backend != "metal" || c.Batch != 1 {
			continue
		}
		var sc, di, sy, tk, gp []float64
		for _, run := range c.Runs {
			sc, di, sy = append(sc, run.Score.P50), append(di, run.Dispatch.P50), append(sy, run.Sync.P50)
			tk, gp = append(tk, run.TopK.P50), append(gp, run.GPU.P50)
		}
		fmt.Fprintf(&b, "| %s | %d | %.3f | %.3f | %.3f | %.3f | %.3f |\n", c.Dataset, c.Batch, median(sc), median(di), median(sy), median(tk), median(gp))
	}

	fmt.Fprintf(&b, "\n## Cold open\n\n| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |\n|---|---|---|---|---|---|\n")
	for _, c := range r.Cold {
		fmt.Fprintf(&b, "| %s | %s | %.1f | %.3f | %.0f | %.0f |\n", c.Dataset, c.Backend, c.MedOpen, c.MedFirst, mb(c.DBBytes), mb(c.Footprint))
	}

	fmt.Fprintf(&b, "\n## Parity vs scalar reference (identical data, filters, k)\n\n| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |\n|---|---|---|---|---|---|---|---|\n")
	for _, p := range r.Parity {
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %d | %.2e | %d |\n", p.Dataset, p.Pair, p.Queries, p.Identical, p.TieOnlyReorders, p.Mismatches, p.MaxScoreDiff, p.CrossNamespace)
	}

	if len(r.Append) > 0 {
		fmt.Fprintf(&b, "\n## Append to searchable\n\n| dataset | backend | events/append | median append ms | median append-to-searchable ms | read-your-write ok |\n|---|---|---|---|---|---|\n")
		for _, a := range r.Append {
			fmt.Fprintf(&b, "| %s | %s | %d | %.1f | %.1f | %d/%d |\n", a.Dataset, a.Backend, a.Events, a.MedAppend, a.MedVisible, a.Correct, a.Runs)
		}
		fmt.Fprintf(&b, "\n%s.\n", r.Append[0].Note)
	}

	if len(r.Concurrency) > 0 {
		fmt.Fprintf(&b, "\n## Concurrent search (closed loop, one handle, median across runs)\n\n| dataset | backend | batching | clients | QPS | vs 1 client | p50 ms | p95 ms | p99 ms | errors |\n|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range r.Concurrency {
			for _, lv := range c.Levels {
				fmt.Fprintf(&b, "| %s | %s | %s | %d | %.0f | %.2fx | %.3f | %.3f | %.3f | %d |\n", c.Dataset, c.Backend, c.Batching, lv.Clients, lv.MedQPS, lv.Scaling, lv.MedP50, lv.MedP95, lv.MedP99, lv.Errors)
			}
		}
	}

	if len(r.Service) > 0 {
		fmt.Fprintf(&b, "\n## Service level (loopback TCP, sequential client, median across runs)\n\n| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, s := range r.Service {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %.3f | %.3f | %.3f | %d | %s |\n", s.Dataset, s.Backend, s.Transport, s.Query, s.MedP50, s.MedP95, s.MedP99, s.Errors, s.Note)
		}
	}

	if len(r.Sustained) > 0 {
		fmt.Fprintf(&b, "\n## Sustained closed loop\n\n| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, s := range r.Sustained {
			fmt.Fprintf(&b, "| %s | %s | %d | %s | %.0f | %.3f | %.3f | %.3f | %d | %.0f–%.0f | %d |\n", s.Dataset, s.Backend, s.Clients, s.Duration,
				s.QPS, s.Overall.P50, s.Overall.P95, s.Overall.P99, s.Errors, mb(s.FootprintLo), mb(s.FootprintHi), s.SwapDelta>>20)
		}
		for _, s := range r.Sustained {
			fmt.Fprintf(&b, "\n%s per interval: ", s.Backend)
			var parts []string
			for _, m := range s.Minutes {
				parts = append(parts, fmt.Sprintf("%.0f qps/p95 %.2fms", m.QPS, m.P95))
			}
			b.WriteString(strings.Join(parts, "; "))
			if len(s.Minutes) > 0 {
				fmt.Fprintf(&b, ". Thermal at end: %s", s.Minutes[len(s.Minutes)-1].Thermal)
			}
			b.WriteString("\n")
		}
	}

	if c := r.Contention; c != nil {
		fmt.Fprintf(&b, "\n## Contention (local LLM generating)\n\n")
		if c.SkippedCause != "" {
			fmt.Fprintf(&b, "Skipped: %s\n", c.SkippedCause)
		} else {
			fmt.Fprintf(&b, "LLM at %s, RSS %.0f MiB, %d completions (%d errors) during the run, swap delta %d MiB.\n\n| dataset | backend | p50 | p95 | p99 | QPS |\n|---|---|---|---|---|---|\n",
				c.URL, mb(c.LLMRSSBytes), c.Completions, c.LLMErrors, c.SwapDelta>>20)
			for _, cc := range c.Cases {
				fmt.Fprintf(&b, "| %s | %s | %.3f | %.3f | %.3f | %.0f |\n", cc.Dataset, cc.Backend, cc.MedWallP50, cc.MedWallP95, cc.MedWallP99, cc.MedQPS)
			}
		}
	}
	fmt.Fprintf(&b, "\nRaw per-query samples: `samples.csv`; sustained samples: `sustained.csv`; everything else: `results.json`.\n")
	return b.String()
}
