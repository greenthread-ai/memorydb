// Command bench-matrix runs the deterministic MemoryDB benchmark matrix on
// the local machine and writes JSON, CSV and a human-readable report to
// bench/results/<run-id>/. It never infers performance: every number is
// measured here, and cases that would exceed the native budget or risk
// swapping are skipped with a recorded reason.
//
// Sections: native search matrix (cpu / metal / auto; batch 1 and 16;
// 1 and 10 namespaces; cold open + warm), cpu-ref parity, append-to-
// searchable, service-level HTTP/gRPC (+ text if a provider is running),
// sustained closed-loop, and optional contention with a local LLM.
package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
)

type options struct {
	Out, Data       string
	Seed            uint64
	Runs            int
	Queries         int
	Warmup          int
	Sizes, Dims     []int
	Layouts         []int
	Backends        []string
	Batches         []int
	Budget          uint64
	ParityQueries   int
	Service         bool
	Append          bool
	Sustain         time.Duration
	SustainDataset  string
	SustainClients  int
	Contention      bool
	ContentionURL   string
	ContentionKey   string // path to an API key file; the key is never logged or recorded
	Notes           string
	RunID           string
	BuildFlags      string
	BuildOnly       bool
	RunSuffix       string
	MemoryHeadroom  uint64
	ServiceDatasets []string
	ConcDatasets    []string
	ConcClients     []int
	ConcDuration    time.Duration
	BatchMax        uint
	ConcBatchAB     bool
}

func parseInts(s string) []int {
	var out []int
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			v, err := strconv.Atoi(f)
			if err != nil {
				fmt.Fprintln(os.Stderr, "bad integer list:", s)
				os.Exit(2)
			}
			out = append(out, v)
		}
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func main() {
	var o options
	var sizes, dims, layouts, backends, batches, svc string
	var budgetMiB, headroomMiB uint64
	flag.StringVar(&o.Out, "out", "bench/results", "results directory")
	flag.StringVar(&o.Data, "data", "bench/data", "dataset cache directory (git-ignored)")
	flag.Uint64Var(&o.Seed, "seed", 20261130, "generator seed")
	flag.IntVar(&o.Runs, "runs", 3, "independent runs per case")
	flag.IntVar(&o.Queries, "queries", 200, "measured queries per run per case")
	flag.IntVar(&o.Warmup, "warmup", 20, "warm-up queries per open")
	flag.StringVar(&sizes, "sizes", "4096,16384,65536,262144,1048576", "vector counts")
	flag.StringVar(&dims, "dims", "384,768", "dimensions")
	flag.StringVar(&layouts, "layouts", "1,10", "namespace layouts (1 = single tenant)")
	flag.StringVar(&backends, "backends", "cpu,metal,auto", "backends (auto runs batch 1 only)")
	flag.StringVar(&batches, "batches", "1,16", "query batch sizes (16 = 16 sequential calls)")
	flag.Uint64Var(&budgetMiB, "budget-mib", 2048, "native memory budget (MiB)")
	flag.Uint64Var(&headroomMiB, "headroom-mib", 1024, "extra available memory required beyond 2x snapshot")
	flag.IntVar(&o.ParityQueries, "parity-queries", 20, "queries for cpu-ref parity per dataset")
	flag.BoolVar(&o.Service, "service", true, "run service-level HTTP/gRPC benchmark")
	flag.StringVar(&svc, "service-datasets", "n65536-d768-ns1,n262144-d384-ns1", "datasets for service/append benchmarks")
	flag.BoolVar(&o.Append, "append", true, "run append-to-searchable benchmark")
	var conc, concClients string
	flag.StringVar(&conc, "concurrency-datasets", "n4096-d384-ns1,n65536-d384-ns1,n262144-d384-ns1", "datasets for the concurrent-search benchmark ('' = skip)")
	flag.StringVar(&concClients, "concurrency-clients", "1,2,4,8", "closed-loop client counts")
	flag.DurationVar(&o.ConcDuration, "concurrency-duration", 5*time.Second, "measurement time per client level per run")
	flag.UintVar(&o.BatchMax, "batch-max", 0, "engine batch_max for all opens (0 = default 16, 1 = off)")
	flag.BoolVar(&o.ConcBatchAB, "concurrency-batch-ab", true, "also run the concurrency section with batching off (batch_max=1) as an A/B control")
	flag.DurationVar(&o.Sustain, "sustain", 10*time.Minute, "sustained run duration per backend (0 = skip)")
	flag.StringVar(&o.SustainDataset, "sustain-dataset", "n262144-d384-ns1", "dataset for sustained run")
	flag.IntVar(&o.SustainClients, "sustain-clients", 4, "closed-loop clients in sustained run")
	flag.BoolVar(&o.Contention, "contention", false, "run the contention case (local LLM generating)")
	flag.StringVar(&o.ContentionURL, "contention-url", "http://127.0.0.1:8091", "local LLM server (llama-server API)")
	flag.StringVar(&o.ContentionKey, "contention-key-file", "", "file whose first non-empty line is a bearer API key for the LLM (e.g. lfm's .api-keys)")
	flag.StringVar(&o.Notes, "notes", "", "ambient/thermal/operator notes recorded in the report")
	flag.StringVar(&o.RunID, "run-id", "", "run ID (default UTC timestamp + git sha)")
	flag.StringVar(&o.BuildFlags, "build-flags", buildFlags, "native build flags (set by Makefile)")
	flag.StringVar(&o.RunSuffix, "run-suffix", "", "appended to the run ID (e.g. -large) so reports can tell run kinds apart")
	flag.BoolVar(&o.BuildOnly, "build-only", false, "only build/verify the datasets (prints their paths) and exit")
	flag.Parse()
	o.Sizes, o.Dims, o.Layouts, o.Batches = parseInts(sizes), parseInts(dims), parseInts(layouts), parseInts(batches)
	o.Backends, o.ServiceDatasets = splitList(backends), splitList(svc)
	o.ConcDatasets, o.ConcClients = splitList(conc), parseInts(concClients)
	o.Budget = budgetMiB << 20
	o.MemoryHeadroom = headroomMiB << 20
	if err := run(&o); err != nil {
		fmt.Fprintln(os.Stderr, "bench-matrix:", err)
		os.Exit(1)
	}
}

// buildFlags is injected by the Makefile (-X main.buildFlags=...).
var buildFlags = "unknown"

// ---------------------------------------------------------------- results

type sample struct {
	Section, Dataset, Backend, Effective string
	Batch, Run, Seq, BatchIdx            int
	Namespace                            string
	WallNs, NativeNs, ScoreNs            int64
	DispatchNs, SyncNs, TopKNs, GPUNs    int64
	HydrateNs                            int64
	Eligible                             uint64
}

type dist struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

type runSummary struct {
	Run        int     `json:"run"`
	Order      int     `json:"order_in_run"`
	Wall       dist    `json:"wall"`
	Native     dist    `json:"native"`
	Score      dist    `json:"score"`
	TopK       dist    `json:"topk"`
	Dispatch   dist    `json:"dispatch"`
	Sync       dist    `json:"sync"`
	GPU        dist    `json:"gpu_supplementary"`
	QPS        float64 `json:"qps"`
	Errors     int     `json:"errors"`
	Footprint  uint64  `json:"phys_footprint_bytes"`
	NativeCur  uint64  `json:"native_bytes"`
	NativePeak uint64  `json:"native_bytes_peak"`
	NativeAllc uint64  `json:"native_allocs"`
	GPUDisp    uint64  `json:"gpu_dispatches"`
	CPUDisp    uint64  `json:"cpu_dispatches"`
	Effective  string  `json:"effective_backends"`
}

type caseResult struct {
	Dataset     string       `json:"dataset"`
	N           int          `json:"n"`
	Dim         int          `json:"dim"`
	Layout      int          `json:"namespaces"`
	EligibleAvg float64      `json:"eligible_per_query"`
	Backend     string       `json:"backend"`
	Batch       int          `json:"batch"`
	BatchNote   string       `json:"batch_note,omitempty"`
	Runs        []runSummary `json:"runs"`
	// Medians across runs.
	MedWallP50 float64 `json:"median_wall_p50_ms"`
	MedWallP95 float64 `json:"median_wall_p95_ms"`
	MedWallP99 float64 `json:"median_wall_p99_ms"`
	MedNatP95  float64 `json:"median_native_p95_ms"`
	MedQPS     float64 `json:"median_qps"`
	Errors     int     `json:"errors"`
}

type coldResult struct {
	Dataset   string    `json:"dataset"`
	Backend   string    `json:"backend"`
	OpenMs    []float64 `json:"open_ms"`
	FirstMs   []float64 `json:"first_query_ms"`
	MedOpen   float64   `json:"median_open_ms"`
	MedFirst  float64   `json:"median_first_query_ms"`
	DBBytes   uint64    `json:"db_bytes"`
	Rebuilds  uint64    `json:"snapshot_rebuilds"`
	Footprint uint64    `json:"phys_footprint_after_open"`
}

type parityResult struct {
	Dataset         string  `json:"dataset"`
	Pair            string  `json:"pair"`
	Queries         int     `json:"queries"`
	MaxScoreDiff    float64 `json:"max_abs_score_diff"`
	Identical       int     `json:"identical_topk"`
	TieOnlyReorders int     `json:"tie_only_reorders"`
	Mismatches      int     `json:"mismatches"`
	CrossNamespace  int     `json:"cross_namespace_hits"`
}

type skipResult struct {
	Case   string `json:"case"`
	Reason string `json:"reason"`
}

type datasetInfo struct {
	Name     string   `json:"name"`
	Manifest manifest `json:"manifest"`
	Reused   bool     `json:"reused_cached_build"`
	Estimate uint64   `json:"snapshot_estimate_bytes"`
}

type report struct {
	RunID       string            `json:"run_id"`
	Started     string            `json:"started_utc"`
	Finished    string            `json:"finished_utc"`
	Environment map[string]string `json:"environment"`
	Options     map[string]any    `json:"options"`
	Datasets    []datasetInfo     `json:"datasets"`
	Skipped     []skipResult      `json:"skipped"`
	Cases       []*caseResult     `json:"cases"`
	Cold        []*coldResult     `json:"cold_open"`
	Parity      []parityResult    `json:"parity"`
	Append      []appendResult    `json:"append"`
	Service     []serviceResult   `json:"service"`
	Concurrency []concResult      `json:"concurrency"`
	Sustained   []sustainResult   `json:"sustained"`
	Contention  *contentionResult `json:"contention,omitempty"`
	PeakRSS     uint64            `json:"process_peak_rss_bytes"`
	SwapBefore  uint64            `json:"swap_used_before_bytes"`
	SwapAfter   uint64            `json:"swap_used_after_bytes"`
	TotalErrors int               `json:"total_errors"`
}

type bench struct {
	o       *options
	rep     *report
	samples []sample
	logf    func(string, ...any)
	log     *slog.Logger
	queries map[int][][]float32
	sets    map[string]*dataset
}

func run(o *options) error {
	start := time.Now().UTC()
	env := environment(o)
	if o.RunID == "" {
		o.RunID = start.Format("20060102T150405Z") + "-" + env["git_sha"]
	}
	o.RunID += o.RunSuffix
	b := &bench{o: o, queries: map[int][][]float32{}, sets: map[string]*dataset{},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		logf: func(f string, a ...any) {
			fmt.Fprintf(os.Stderr, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(f, a...))
		}}
	b.rep = &report{RunID: o.RunID, Started: start.Format(time.RFC3339), Environment: env, SwapBefore: swapUsedBytes(),
		Options: map[string]any{"seed": o.Seed, "runs": o.Runs, "queries": o.Queries, "warmup": o.Warmup, "k": 10,
			"sizes": o.Sizes, "dims": o.Dims, "layouts": o.Layouts, "backends": o.Backends, "batches": o.Batches,
			"budget_bytes": o.Budget, "batch_max": o.BatchMax, "parity_queries": o.ParityQueries, "sustain": o.Sustain.String(),
			"sustain_dataset": o.SustainDataset, "sustain_clients": o.SustainClients, "notes": o.Notes}}
	if o.BuildOnly {
		for _, dim := range o.Dims {
			for _, layout := range o.Layouts {
				for _, n := range o.Sizes {
					d := &dataset{N: n, Dim: dim, Layout: layout, Seed: o.Seed}
					d.Dir = filepath.Join(o.Data, fmt.Sprintf("%s-s%d", d.name(), o.Seed))
					if reason := b.admissible(d); reason != "" {
						b.skip(d.name(), reason)
						continue
					}
					if _, err := d.ensure(o.Budget, b.logf); err != nil {
						return err
					}
					fmt.Printf("%s %s %s\n", d.name(), d.path(), d.Manifest.VectorSHA256)
				}
			}
		}
		return nil
	}
	outDir := filepath.Join(o.Out, o.RunID)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, dim := range o.Dims {
		b.queries[dim] = queryVectors(o.Seed, 4096, dim)
	}

	// Native matrix, smallest first.
	for _, dim := range o.Dims {
		for _, layout := range o.Layouts {
			for _, n := range o.Sizes {
				d := &dataset{N: n, Dim: dim, Layout: layout, Seed: o.Seed}
				d.Dir = filepath.Join(o.Data, fmt.Sprintf("%s-s%d", d.name(), o.Seed))
				if reason := b.admissible(d); reason != "" {
					b.skip(d.name(), reason)
					continue
				}
				if err := b.matrix(d); err != nil {
					return err
				}
				b.sets[d.name()] = d
				b.flush(outDir) // keep partial results if interrupted
			}
		}
	}
	if o.Append {
		for _, name := range o.ServiceDatasets {
			if d := b.sets[name]; d != nil && d.Layout == 1 {
				if err := b.appendBench(d); err != nil {
					return err
				}
			} else {
				b.skip("append "+name, "dataset not built in this run")
			}
		}
	}
	for _, name := range o.ConcDatasets {
		if d := b.sets[name]; d != nil {
			if err := b.concurrency(d); err != nil {
				return err
			}
		} else {
			b.skip("concurrency "+name, "dataset not built in this run")
		}
	}
	if o.Service {
		for _, name := range o.ServiceDatasets {
			if d := b.sets[name]; d != nil {
				if err := b.serviceBench(d); err != nil {
					return err
				}
			} else {
				b.skip("service "+name, "dataset not built in this run")
			}
		}
	}
	b.flush(outDir)
	if o.Sustain > 0 {
		if d := b.sets[o.SustainDataset]; d != nil {
			if err := b.sustained(d, outDir); err != nil {
				return err
			}
		} else {
			b.skip("sustained "+o.SustainDataset, "dataset not built in this run")
		}
	}
	if o.Contention {
		if err := b.contention(); err != nil {
			return err
		}
	}
	b.rep.Finished = time.Now().UTC().Format(time.RFC3339)
	b.rep.PeakRSS = maxRSS()
	b.rep.SwapAfter = swapUsedBytes()
	b.flush(outDir)
	md := markdownReport(b.rep)
	if err := os.WriteFile(filepath.Join(outDir, "report.md"), []byte(md), 0o644); err != nil {
		return err
	}
	b.logf("wrote %s", outDir)
	fmt.Println(outDir)
	return nil
}

func (b *bench) skip(c, reason string) {
	b.logf("SKIP %s: %s", c, reason)
	b.rep.Skipped = append(b.rep.Skipped, skipResult{Case: c, Reason: reason})
}

// admissible applies the safety rules before any allocation.
func (b *bench) admissible(d *dataset) string {
	est := snapshotEstimate(d.N, d.Dim)
	if est > b.o.Budget {
		return fmt.Sprintf("snapshot estimate %.2f GiB (%d x %d FP32 = %.2f GB raw) exceeds the native budget %.2f GiB; "+
			"not run (re-run with a higher -budget-mib only if available memory allows)",
			gib(est), d.N, d.Dim, float64(d.N)*float64(d.Dim)*4/1e9, gib(b.o.Budget))
	}
	// The engine frees the old snapshot before each rebuild and ingest holds
	// only one 25K-event batch of copies, so peak is ~snapshot + small
	// batches. Require 1.25 x snapshot + headroom available to stay out of swap.
	if need := est + est/4 + b.o.MemoryHeadroom; availableBytes() > 0 && availableBytes() < need {
		return fmt.Sprintf("available memory %.2f GiB < 1.25 x snapshot %.2f GiB + headroom %.2f GiB; skipped to avoid swapping",
			gib(availableBytes()), gib(est), gib(b.o.MemoryHeadroom))
	}
	return ""
}

func gib(v uint64) float64 { return float64(v) / (1 << 30) }

func backendKind(name string) memory.Backend {
	k, err := memory.ParseBackend(name)
	if err != nil {
		panic(err)
	}
	return k
}

// matrix builds/verifies a dataset and runs all native cases on it.
func (b *bench) matrix(d *dataset) error {
	reused, err := d.ensure(b.o.Budget, b.logf)
	if err != nil {
		return err
	}
	b.rep.Datasets = append(b.rep.Datasets, datasetInfo{Name: d.name(), Manifest: d.Manifest, Reused: reused,
		Estimate: snapshotEstimate(d.N, d.Dim)})
	b.logf("dataset %s ready (reused=%v, sha256 %s…)", d.name(), reused, d.Manifest.VectorSHA256[:12])

	cases := map[string]*caseResult{}
	colds := map[string]*coldResult{}
	key := func(be string, batch int) string { return be + "/" + strconv.Itoa(batch) }
	for run := 0; run < b.o.Runs; run++ {
		order := rotate(b.o.Backends, run)
		for pos, be := range order {
			runtime.GC()
			t0 := time.Now()
			db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
			if err != nil {
				if be == "metal" || memory.StatusOf(err) != memory.StatusUnavailable {
					return fmt.Errorf("%s open %s: %w", d.name(), be, err)
				}
				b.skip(d.name()+" "+be, err.Error())
				continue
			}
			openMs := ms(time.Since(t0))
			q0 := b.queries[d.Dim][0]
			t1 := time.Now()
			_, ferr := db.Search(memory.SearchRequest{Namespace: "ns0", Query: q0, TopK: 10})
			firstMs := ms(time.Since(t1))
			c := colds[be]
			if c == nil {
				c = &coldResult{Dataset: d.name(), Backend: be}
				colds[be] = c
			}
			c.OpenMs = append(c.OpenMs, openMs)
			c.FirstMs = append(c.FirstMs, firstMs)
			if ferr != nil {
				b.rep.TotalErrors++
			}
			for w := 0; w < b.o.Warmup; w++ {
				_, _ = db.Search(memory.SearchRequest{Namespace: nsFor(d, w), Query: b.queries[d.Dim][(w+1)%len(b.queries[d.Dim])], TopK: 10})
			}
			st, _ := db.Stats()
			if st != nil {
				c.DBBytes, c.Rebuilds, c.Footprint = st.DBBytes, st.SnapshotRebuilds, physFootprint()
			}
			for _, batch := range b.o.Batches {
				if be == "auto" && batch != 1 {
					continue
				}
				k := key(be, batch)
				cr := cases[k]
				if cr == nil {
					cr = &caseResult{Dataset: d.name(), N: d.N, Dim: d.Dim, Layout: d.Layout, Backend: be, Batch: batch}
					if batch > 1 {
						cr.BatchNote = fmt.Sprintf("%d sequential single-query calls per batch; latency is per batch", batch)
					}
					cases[k] = cr
				}
				rs := b.measure(db, d, be, batch, run, pos)
				cr.Runs = append(cr.Runs, rs)
				cr.Errors += rs.Errors
			}
			db.Close()
		}
	}
	for _, be := range b.o.Backends {
		for _, batch := range b.o.Batches {
			cr := cases[key(be, batch)]
			if cr == nil || len(cr.Runs) == 0 {
				continue
			}
			var p50, p95, p99, n95, qps []float64
			for _, r := range cr.Runs {
				p50, p95, p99 = append(p50, r.Wall.P50), append(p95, r.Wall.P95), append(p99, r.Wall.P99)
				n95, qps = append(n95, r.Native.P95), append(qps, r.QPS)
			}
			cr.MedWallP50, cr.MedWallP95, cr.MedWallP99 = median(p50), median(p95), median(p99)
			cr.MedNatP95, cr.MedQPS = median(n95), median(qps)
			cr.EligibleAvg = float64(d.N) / float64(d.Layout)
			b.rep.Cases = append(b.rep.Cases, cr)
			b.rep.TotalErrors += cr.Errors
		}
		if c := colds[be]; c != nil {
			c.MedOpen, c.MedFirst = median(c.OpenMs), median(c.FirstMs)
			b.rep.Cold = append(b.rep.Cold, c)
		}
	}
	return b.parity(d)
}

func nsFor(d *dataset, i int) string { return "ns" + strconv.Itoa(i%d.Layout) }

func rotate(s []string, r int) []string {
	out := make([]string, len(s))
	for i := range s {
		out[i] = s[(i+r)%len(s)]
	}
	return out
}

// measure runs one (backend, batch) run on an open database.
func (b *bench) measure(db *memory.DB, d *dataset, be string, batch, run, pos int) runSummary {
	qs := b.queries[d.Dim]
	var wall, nat, score, topk, disp, sync, gpu []float64
	rs := runSummary{Run: run, Order: pos}
	before, _ := db.Stats()
	effective := map[string]bool{}
	nBatches := int(math.Ceil(float64(b.o.Queries) / float64(batch)))
	start := time.Now()
	seq := 0
	for bi := 0; bi < nBatches; bi++ {
		bt := time.Now()
		for j := 0; j < batch; j++ {
			qi := (run*b.o.Queries + seq) % len(qs)
			ns := nsFor(d, seq)
			t := time.Now()
			r, err := db.Search(memory.SearchRequest{Namespace: ns, Query: qs[qi], TopK: 10})
			w := time.Since(t)
			if err != nil || len(r.Hits) == 0 {
				rs.Errors++
				seq++
				continue
			}
			effective[r.Backend] = true
			b.samples = append(b.samples, sample{Section: "native", Dataset: d.name(), Backend: be, Effective: r.Backend,
				Batch: batch, Run: run, Seq: seq, BatchIdx: bi, Namespace: ns, WallNs: w.Nanoseconds(),
				NativeNs: r.Timings.Total.Nanoseconds(), ScoreNs: r.Timings.Score.Nanoseconds(),
				DispatchNs: r.Timings.Dispatch.Nanoseconds(), SyncNs: r.Timings.Sync.Nanoseconds(),
				TopKNs: r.Timings.TopK.Nanoseconds(), GPUNs: r.Timings.GPU.Nanoseconds(),
				HydrateNs: r.Timings.Hydrate.Nanoseconds(), Eligible: r.Eligible})
			nat, score, topk = append(nat, ms(r.Timings.Total)), append(score, ms(r.Timings.Score)), append(topk, ms(r.Timings.TopK))
			disp, sync, gpu = append(disp, ms(r.Timings.Dispatch)), append(sync, ms(r.Timings.Sync)), append(gpu, ms(r.Timings.GPU))
			if batch == 1 {
				wall = append(wall, ms(w))
			}
			seq++
		}
		if batch > 1 {
			wall = append(wall, ms(time.Since(bt)))
		}
	}
	elapsed := time.Since(start).Seconds()
	rs.QPS = float64(seq-rs.Errors) / elapsed
	rs.Wall, rs.Native, rs.Score, rs.TopK = mkdist(wall), mkdist(nat), mkdist(score), mkdist(topk)
	rs.Dispatch, rs.Sync, rs.GPU = mkdist(disp), mkdist(sync), mkdist(gpu)
	rs.Footprint = physFootprint()
	if after, err := db.Stats(); err == nil {
		rs.NativeCur, rs.NativePeak, rs.NativeAllc = after.NativeBytes, after.NativeBytesPeak, after.NativeAllocs
		if before != nil {
			rs.GPUDisp, rs.CPUDisp = after.GPUDispatches-before.GPUDispatches, after.CPUDispatches-before.CPUDispatches
		}
	}
	var eff []string
	for k := range effective {
		eff = append(eff, k)
	}
	sort.Strings(eff)
	rs.Effective = strings.Join(eff, "+")
	return rs
}

// parity compares cpu and metal against the scalar reference on identical
// queries and filters.
func (b *bench) parity(d *dataset) error {
	if b.o.ParityQueries <= 0 {
		return nil
	}
	results := map[string][]*memory.Results{}
	for _, be := range append([]string{"cpu-ref"}, b.o.Backends...) {
		if be == "auto" {
			continue
		}
		db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
		if err != nil {
			return fmt.Errorf("parity open %s: %w", be, err)
		}
		for i := 0; i < b.o.ParityQueries; i++ {
			r, err := db.Search(memory.SearchRequest{Namespace: nsFor(d, i), Query: b.queries[d.Dim][1000+i], TopK: 10})
			if err != nil {
				db.Close()
				return fmt.Errorf("parity search %s: %w", be, err)
			}
			results[be] = append(results[be], r)
		}
		db.Close()
	}
	ref := results["cpu-ref"]
	for _, be := range b.o.Backends {
		got := results[be]
		if got == nil {
			continue
		}
		p := parityResult{Dataset: d.name(), Pair: "cpu-ref vs " + be, Queries: len(got)}
		for i := range got {
			a, c := ref[i].Hits, got[i].Hits
			refScore := map[int64]float32{}
			for _, h := range a {
				refScore[h.ChunkID] = h.Score
			}
			same, tieOnly := len(a) == len(c), len(a) == len(c)
			for j := range c {
				if c[j].Namespace != nsFor(d, i) {
					p.CrossNamespace++
				}
				if s, ok := refScore[c[j].ChunkID]; ok {
					p.MaxScoreDiff = math.Max(p.MaxScoreDiff, math.Abs(float64(s-c[j].Score)))
				}
				if j < len(a) && a[j].ChunkID != c[j].ChunkID {
					same = false
					if math.Abs(float64(a[j].Score-c[j].Score)) > 1e-4 || !(nearTie(a, j) || nearTie(c, j)) {
						tieOnly = false
					}
				}
			}
			switch {
			case same:
				p.Identical++
			case tieOnly:
				p.TieOnlyReorders++
			default:
				p.Mismatches++
			}
		}
		b.rep.Parity = append(b.rep.Parity, p)
	}
	return nil
}

func nearTie(h []memory.Hit, j int) bool {
	return (j > 0 && math.Abs(float64(h[j].Score-h[j-1].Score)) <= 2e-4) ||
		(j+1 < len(h) && math.Abs(float64(h[j].Score-h[j+1].Score)) <= 2e-4)
}

// ---------------------------------------------------------------- output

func (b *bench) flush(dir string) {
	js, _ := json.MarshalIndent(b.rep, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "results.json"), js, 0o644)
	f, err := os.Create(filepath.Join(dir, "samples.csv"))
	if err != nil {
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"section", "dataset", "backend", "effective", "batch", "run", "seq", "batch_idx", "namespace",
		"wall_ns", "native_ns", "score_ns", "dispatch_ns", "sync_ns", "topk_ns", "gpu_ns", "hydrate_ns", "eligible"})
	for _, s := range b.samples {
		_ = w.Write([]string{s.Section, s.Dataset, s.Backend, s.Effective, strconv.Itoa(s.Batch), strconv.Itoa(s.Run),
			strconv.Itoa(s.Seq), strconv.Itoa(s.BatchIdx), s.Namespace, i64(s.WallNs), i64(s.NativeNs), i64(s.ScoreNs),
			i64(s.DispatchNs), i64(s.SyncNs), i64(s.TopKNs), i64(s.GPUNs), i64(s.HydrateNs), strconv.FormatUint(s.Eligible, 10)})
	}
	w.Flush()
}

func i64(v int64) string { return strconv.FormatInt(v, 10) }

func ms(d time.Duration) float64 { return float64(d.Nanoseconds()) / 1e6 }

func pct(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	idx := int(math.Ceil(p/100*float64(len(s)))) - 1
	return s[max(0, min(idx, len(s)-1))]
}

func mkdist(v []float64) dist {
	if len(v) == 0 {
		return dist{}
	}
	return dist{N: len(v), P50: pct(v, 50), P95: pct(v, 95), P99: pct(v, 99), Max: pct(v, 100)}
}

func median(v []float64) float64 { return pct(v, 50) }

func cmdOut(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func environment(o *options) map[string]string {
	sha := cmdOut("git", "rev-parse", "--short", "HEAD")
	if cmdOut("git", "status", "--porcelain", "--untracked-files=no") != "" {
		sha += "-dirty"
	}
	gpuCores := "unknown"
	for _, l := range strings.Split(cmdOut("system_profiler", "SPDisplaysDataType"), "\n") {
		if strings.Contains(l, "Total Number of Cores") {
			gpuCores = strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
		}
	}
	return map[string]string{
		"git_sha":             sha,
		"macos":               cmdOut("sw_vers", "-productVersion") + " (" + cmdOut("sw_vers", "-buildVersion") + ")",
		"cpu":                 cmdOut("sysctl", "-n", "machdep.cpu.brand_string"),
		"model":               cmdOut("sysctl", "-n", "hw.model"),
		"cpu_cores_perf":      cmdOut("sysctl", "-n", "hw.perflevel0.physicalcpu"),
		"cpu_cores_eff":       cmdOut("sysctl", "-n", "hw.perflevel1.physicalcpu"),
		"gpu_cores":           gpuCores,
		"mem_bytes":           cmdOut("sysctl", "-n", "hw.memsize"),
		"available_mem_bytes": strconv.FormatUint(availableBytes(), 10),
		"swap_used_bytes":     strconv.FormatUint(swapUsedBytes(), 10),
		"compiler":            strings.SplitN(cmdOut("cc", "--version"), "\n", 2)[0],
		"native_build_flags":  o.BuildFlags,
		"native_build":        memory.NativeBuildID(),
		"go":                  runtime.Version(),
		"power":               strings.SplitN(cmdOut("pmset", "-g", "batt"), "\n", 2)[0],
		"low_power_mode":      grepLine(cmdOut("pmset", "-g"), "lowpowermode"),
		"thermal":             thermalState(),
		"competing_processes": topProcesses(5),
		"seed":                strconv.FormatUint(o.Seed, 10),
		"embedding_profile":   "synthetic (seeded splitmix64 uniform, generator " + generatorVersion + "); not evidence of semantic quality",
		"notes":               o.Notes,
	}
}

func grepLine(s, key string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, key) {
			return strings.TrimSpace(l)
		}
	}
	return "unknown"
}

// topProcesses lists the largest other processes by RSS (recorded because
// the baseline should have no competing applications).
func topProcesses(n int) string {
	out := cmdOut("ps", "-axo", "rss=,comm=", "-m")
	var parts []string
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		kb, _ := strconv.ParseFloat(f[0], 64)
		name := filepath.Base(strings.Join(f[1:], " "))
		parts = append(parts, fmt.Sprintf("%s %.0fMB", name, kb/1024))
		if len(parts) == n {
			break
		}
	}
	return strings.Join(parts, "; ")
}
