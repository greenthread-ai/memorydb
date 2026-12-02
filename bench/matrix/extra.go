package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/httpapi"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// ---------------------------------------------------------------- append

type appendResult struct {
	Dataset      string    `json:"dataset"`
	Backend      string    `json:"backend"`
	Events       int       `json:"events_per_append"`
	AppendMs     []float64 `json:"append_ms"`
	SearchableMs []float64 `json:"append_to_searchable_ms"`
	MedAppend    float64   `json:"median_append_ms"`
	MedVisible   float64   `json:"median_append_to_searchable_ms"`
	Correct      int       `json:"read_your_write_ok"`
	Runs         int       `json:"runs"`
	Note         string    `json:"note"`
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// appendBench measures append latency and append-to-searchable latency
// (append returns only after commit + snapshot publication, then one search
// must return the new vector) on a private copy of the dataset.
func (b *bench) appendBench(d *dataset) error {
	for _, be := range []string{"cpu", "metal"} {
		if !contains(b.o.Backends, be) {
			continue
		}
		tmp := filepath.Join(b.o.Data, fmt.Sprintf("append-%s-%s.db", be, b.o.RunID))
		os.Remove(tmp)
		if err := copyFile(d.path(), tmp); err != nil {
			return err
		}
		db, err := memory.Open(memory.Options{Path: tmp, Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
		if err != nil {
			return err
		}
		vec := make([]float32, d.Dim)
		next := d.N
		for _, n := range []int{1, 100, 1000} {
			ar := appendResult{Dataset: d.name(), Backend: be, Events: n, Runs: b.o.Runs,
				Note: "V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size"}
			for run := 0; run < b.o.Runs; run++ {
				evs := make([]memory.Event, n)
				for k := range evs {
					vectorFor(b.o.Seed^0x5555, next, d.Dim, vec)
					text := []byte(fmt.Sprintf("appended event %d", next))
					evs[k] = memory.Event{Namespace: "ns0", EventID: fmt.Sprintf("app-%d", next), ConversationID: "c0",
						Ordinal: int64(next), Role: "user", Text: text, CreatedAtMs: 1767225600000, Tokenizer: "none",
						ProfileID: profileFor(d.Dim).ID,
						Chunks:    []memory.Chunk{{ByteStart: 0, ByteEnd: uint32(len(text)), TokenCount: 1, Vector: append([]float32(nil), vec...)}}}
					next++
				}
				last := evs[n-1].Chunks[0].Vector
				t0 := time.Now()
				res, err := db.Append(evs)
				t1 := time.Now()
				if err != nil {
					db.Close()
					return fmt.Errorf("append bench: %w", err)
				}
				r, err := db.Search(memory.SearchRequest{Namespace: "ns0", Query: last, TopK: 1})
				t2 := time.Now()
				if err == nil && len(r.Hits) == 1 && r.Hits[0].ChunkID == res[n-1].FirstChunkID {
					ar.Correct++
				} else {
					b.rep.TotalErrors++
				}
				ar.AppendMs = append(ar.AppendMs, ms(t1.Sub(t0)))
				ar.SearchableMs = append(ar.SearchableMs, ms(t2.Sub(t0)))
			}
			ar.MedAppend, ar.MedVisible = median(ar.AppendMs), median(ar.SearchableMs)
			b.rep.Append = append(b.rep.Append, ar)
			b.logf("append %s %s n=%d: median %.1f ms to searchable", d.name(), be, n, ar.MedVisible)
		}
		db.Close()
		for _, suf := range []string{"", "-wal", "-shm"} {
			os.Remove(tmp + suf)
		}
	}
	return nil
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- service

type serviceResult struct {
	Dataset   string  `json:"dataset"`
	Backend   string  `json:"backend"`
	Transport string  `json:"transport"`
	Query     string  `json:"query"` // cached_vector | text
	Runs      []dist  `json:"runs"`
	MedP50    float64 `json:"median_p50_ms"`
	MedP95    float64 `json:"median_p95_ms"`
	MedP99    float64 `json:"median_p99_ms"`
	MedQPS    float64 `json:"median_qps"`
	Errors    int     `json:"errors"`
	Note      string  `json:"note,omitempty"`
}

func vectorJSON(v []float32) string {
	var sb strings.Builder
	for i, x := range v {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	return sb.String()
}

// serviceBench measures full request latency through the real HTTP and
// gRPC stacks over loopback TCP with a cached query vector, and (if a local
// embedding provider is running and dimensions match) full text queries.
func (b *bench) serviceBench(d *dataset) error {
	var emb *embed.LlamaCpp
	var texts []string
	if d.Dim == 768 {
		cfg := embed.Config{Provider: "llamacpp", URL: envOr("MEMORY_EMBED_URL", "http://127.0.0.1:8092"),
			Model: envOr("MEMORY_EMBED_MODEL", "nomic-embed-text-v1.5"), Dim: 768,
			Revision:  envOr("MEMORY_EMBED_REVISION", "sha256:3e24342164b3d94991ba9692fdc0dd08e3fd7362e0aacc396a9a5c54a544c3b7"),
			BatchSize: 16, Timeout: 30 * time.Second}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		l, err := embed.NewLlamaCpp(ctx, cfg)
		cancel()
		if err == nil {
			emb = l
			texts = fixtureQueries()
		} else {
			b.skip("service text "+d.name(), "embedding provider not available: "+err.Error())
		}
	}
	for _, be := range []string{"cpu", "metal"} {
		if !contains(b.o.Backends, be) {
			continue
		}
		results := map[string]*serviceResult{}
		get := func(transport, q string) *serviceResult {
			k := transport + "/" + q
			if results[k] == nil {
				results[k] = &serviceResult{Dataset: d.name(), Backend: be, Transport: transport, Query: q}
			}
			return results[k]
		}
		for run := 0; run < b.o.Runs; run++ {
			db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
			if err != nil {
				return err
			}
			var e embed.Embedder
			if emb != nil {
				e = emb
			}
			svc := service.New(db, service.Options{Embedder: e, Logger: b.log, MaxInFlight: 4, MaxQueue: 64})
			hl, _ := net.Listen("tcp", "127.0.0.1:0")
			gl, _ := net.Listen("tcp", "127.0.0.1:0")
			hs := &http.Server{Handler: httpapi.New(svc, httpapi.Options{MaxBodyBytes: 8 << 20, RequestTimeout: 30 * time.Second})}
			gs := grpc.NewServer()
			pb.RegisterMemoryServiceServer(gs, &service.GRPC{S: svc})
			go hs.Serve(hl)
			go gs.Serve(gl)
			client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 4}}
			conn, err := grpc.NewClient(gl.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				return err
			}
			gc := pb.NewMemoryServiceClient(conn)
			url := "http://" + hl.Addr().String() + "/v1/search"
			qs := b.queries[d.Dim]

			httpOnce := func(body string) error {
				resp, err := client.Post(url, "application/json", strings.NewReader(body))
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				var out struct {
					Hits []json.RawMessage `json:"hits"`
				}
				if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.Hits) == 0 {
					return fmt.Errorf("http %d", resp.StatusCode)
				}
				return nil
			}
			grpcOnce := func(q []float32) error {
				r, err := gc.Search(context.Background(), &pb.SearchRequest{Namespace: "ns0", TopK: 10,
					Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: q}}})
				if err == nil && len(r.Hits) == 0 {
					err = fmt.Errorf("no hits")
				}
				return err
			}
			measure := func(sr *serviceResult, fn func(i int) error) {
				for w := 0; w < b.o.Warmup; w++ {
					_ = fn(w)
				}
				var lat []float64
				start := time.Now()
				for i := 0; i < b.o.Queries; i++ {
					t := time.Now()
					if err := fn(b.o.Warmup + i); err != nil {
						sr.Errors++
						continue
					}
					lat = append(lat, ms(time.Since(t)))
				}
				sr.Runs = append(sr.Runs, mkdist(lat))
				_ = start
			}
			bodies := make([]string, len(qs))
			for i := range bodies {
				bodies[i] = `{"namespace":"ns0","top_k":10,"vector":{"values":[` + vectorJSON(qs[i]) + `]}}`
			}
			order := []string{"http", "grpc"}
			if run%2 == 1 {
				order = []string{"grpc", "http"}
			}
			for _, tr := range order {
				sr := get(tr, "cached_vector")
				if tr == "http" {
					measure(sr, func(i int) error { return httpOnce(bodies[(run*b.o.Queries+i)%len(bodies)]) })
				} else {
					measure(sr, func(i int) error { return grpcOnce(qs[(run*b.o.Queries+i)%len(qs)]) })
				}
			}
			if emb != nil {
				sr := get("http", "text")
				sr.Note = "timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful)"
				measure(sr, func(i int) error {
					tb, _ := json.Marshal(texts[i%len(texts)])
					return httpOnce(`{"namespace":"ns0","top_k":10,"text":` + string(tb) + `}`)
				})
			}
			conn.Close()
			gs.GracefulStop()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			hs.Shutdown(ctx)
			cancel()
			db.Close()
		}
		for _, k := range []string{"http/cached_vector", "grpc/cached_vector", "http/text"} {
			sr := results[k]
			if sr == nil {
				continue
			}
			var p50, p95, p99 []float64
			for _, r := range sr.Runs {
				p50, p95, p99 = append(p50, r.P50), append(p95, r.P95), append(p99, r.P99)
			}
			sr.MedP50, sr.MedP95, sr.MedP99 = median(p50), median(p95), median(p99)
			if sr.MedP50 > 0 {
				sr.MedQPS = 1000 / sr.MedP50 // sequential client: QPS ~ 1/latency
			}
			b.rep.Service = append(b.rep.Service, *sr)
			b.rep.TotalErrors += sr.Errors
			b.logf("service %s %s %s: p50 %.3f p95 %.3f ms", d.name(), be, k, sr.MedP50, sr.MedP95)
		}
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fixtureQueries() []string {
	var qs struct {
		Queries []struct {
			Text string `json:"text"`
		} `json:"queries"`
	}
	data, err := os.ReadFile("fixtures/real/queries.json")
	if err != nil || json.Unmarshal(data, &qs) != nil {
		return []string{"what is my dog called"}
	}
	var out []string
	for _, q := range qs.Queries {
		out = append(out, q.Text)
	}
	return out
}

// ---------------------------------------------------------------- sustained

type minuteSample struct {
	Minute    int     `json:"minute"`
	Queries   int     `json:"queries"`
	QPS       float64 `json:"qps"`
	P50       float64 `json:"p50_ms"`
	P95       float64 `json:"p95_ms"`
	P99       float64 `json:"p99_ms"`
	Footprint uint64  `json:"phys_footprint_bytes"`
	Native    uint64  `json:"native_bytes"`
	SwapUsed  uint64  `json:"swap_used_bytes"`
	Thermal   string  `json:"thermal"`
}

type sustainResult struct {
	Dataset     string         `json:"dataset"`
	Backend     string         `json:"backend"`
	Clients     int            `json:"clients"`
	Duration    string         `json:"duration"`
	Queries     int            `json:"queries"`
	Errors      int            `json:"errors"`
	QPS         float64        `json:"qps"`
	Overall     dist           `json:"latency"`
	Minutes     []minuteSample `json:"per_interval"`
	SwapDelta   int64          `json:"swap_delta_bytes"`
	FootprintLo uint64         `json:"footprint_min_bytes"`
	FootprintHi uint64         `json:"footprint_max_bytes"`
}

// sustained runs a closed loop of concurrent clients for the configured
// duration per backend, sampling latency, memory and thermal state each
// interval (1 minute, or duration/10 for short runs).
func (b *bench) sustained(d *dataset, outDir string) error {
	f, err := os.Create(filepath.Join(outDir, "sustained.csv"))
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	_ = w.Write([]string{"backend", "client", "t_ms", "wall_ns", "native_ns"})
	interval := time.Minute
	if b.o.Sustain < 10*time.Minute {
		interval = b.o.Sustain / 10
	}
	for _, be := range []string{"cpu", "metal"} {
		if !contains(b.o.Backends, be) {
			continue
		}
		db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
		if err != nil {
			return err
		}
		b.logf("sustained %s %s for %s with %d clients", d.name(), be, b.o.Sustain, b.o.SustainClients)
		res := sustainResult{Dataset: d.name(), Backend: be, Clients: b.o.SustainClients, Duration: b.o.Sustain.String()}
		swap0 := swapUsedBytes()
		start := time.Now()
		deadline := start.Add(b.o.Sustain)
		var mu sync.Mutex
		var bucket []float64
		var all []float64
		var errs atomic.Int64
		var rows [][]string
		var wg sync.WaitGroup
		qs := b.queries[d.Dim]
		for c := 0; c < b.o.SustainClients; c++ {
			wg.Add(1)
			go func(c int) {
				defer wg.Done()
				for i := 0; time.Now().Before(deadline); i++ {
					t := time.Now()
					r, err := db.Search(memory.SearchRequest{Namespace: nsFor(d, i), Query: qs[(c*997+i)%len(qs)], TopK: 10})
					wl := time.Since(t)
					if err != nil {
						errs.Add(1)
						continue
					}
					mu.Lock()
					bucket = append(bucket, ms(wl))
					all = append(all, ms(wl))
					rows = append(rows, []string{be, strconv.Itoa(c), strconv.FormatInt(t.Sub(start).Milliseconds(), 10),
						i64(wl.Nanoseconds()), i64(r.Timings.Total.Nanoseconds())})
					mu.Unlock()
				}
			}(c)
		}
		tick := time.NewTicker(interval)
		minute := 0
		sample := func() {
			mu.Lock()
			bk := bucket
			bucket = nil
			mu.Unlock()
			st, _ := db.Stats()
			ms := minuteSample{Minute: minute, Queries: len(bk), QPS: float64(len(bk)) / interval.Seconds(),
				P50: pct(bk, 50), P95: pct(bk, 95), P99: pct(bk, 99), Footprint: physFootprint(), SwapUsed: swapUsedBytes(),
				Thermal: thermalState()}
			if st != nil {
				ms.Native = st.NativeBytes
			}
			res.Minutes = append(res.Minutes, ms)
			minute++
		}
		for time.Now().Before(deadline) {
			<-tick.C
			sample()
		}
		tick.Stop()
		wg.Wait()
		if len(bucket) > 0 {
			sample()
		}
		el := time.Since(start).Seconds()
		res.Queries, res.Errors = len(all), int(errs.Load())
		res.QPS = float64(len(all)) / el
		res.Overall = mkdist(all)
		res.SwapDelta = int64(swapUsedBytes()) - int64(swap0)
		for i, m := range res.Minutes {
			if i == 0 || m.Footprint < res.FootprintLo {
				res.FootprintLo = m.Footprint
			}
			if m.Footprint > res.FootprintHi {
				res.FootprintHi = m.Footprint
			}
		}
		for _, r := range rows {
			_ = w.Write(r)
		}
		b.rep.Sustained = append(b.rep.Sustained, res)
		b.rep.TotalErrors += res.Errors
		b.logf("sustained %s: %.0f QPS, p95 %.3f ms, swap delta %d MB", be, res.QPS, res.Overall.P95, res.SwapDelta>>20)
		db.Close()
		b.flush(outDir)
	}
	return nil
}

// ---------------------------------------------------------------- contention

type contentionResult struct {
	URL          string        `json:"llm_url"`
	LLMRSSBytes  uint64        `json:"llm_rss_bytes"`
	Completions  int64         `json:"completions_during_run"`
	LLMErrors    int64         `json:"llm_errors"`
	Cases        []*caseResult `json:"cases"`
	SwapDelta    int64         `json:"swap_delta_bytes"`
	SkippedCause string        `json:"skipped,omitempty"`
}

// contention repeats the batch-1 native cases on the service datasets while
// a separately started local LLM (e.g. ~/Projects/liquidlfm3 `lfm start`)
// continuously generates text.
func (b *bench) contention() error {
	cr := &contentionResult{URL: b.o.ContentionURL}
	b.rep.Contention = cr
	resp, err := http.Get(b.o.ContentionURL + "/health")
	if err != nil || resp.StatusCode != 200 {
		cr.SkippedCause = "local LLM not reachable at " + b.o.ContentionURL + " (start it with `lfm start` in ~/Projects/liquidlfm3)"
		b.skip("contention", cr.SkippedCause)
		return nil
	}
	resp.Body.Close()
	cr.LLMRSSBytes = llmRSS()
	auth := ""
	if b.o.ContentionKey != "" {
		data, err := os.ReadFile(b.o.ContentionKey)
		if err != nil {
			return fmt.Errorf("contention key file: %w", err)
		}
		for _, l := range strings.Split(string(data), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				auth = "Bearer " + l
				break
			}
		}
		if auth == "" {
			return fmt.Errorf("contention key file %s has no key", b.o.ContentionKey)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var done, errs atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		body := `{"messages":[{"role":"user","content":"Write a detailed story about a lighthouse keeper."}],"max_tokens":128}`
		for ctx.Err() == nil {
			req, _ := http.NewRequestWithContext(ctx, "POST", b.o.ContentionURL+"/v1/chat/completions", bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				if ctx.Err() == nil {
					errs.Add(1)
					time.Sleep(time.Second)
				}
				continue
			}
			io.Copy(io.Discard, r.Body)
			r.Body.Close()
			if r.StatusCode == 200 {
				done.Add(1)
			} else {
				errs.Add(1)
			}
		}
	}()
	time.Sleep(3 * time.Second) // let generation start
	swap0 := swapUsedBytes()
	for _, name := range b.o.ServiceDatasets {
		d := b.sets[name]
		if d == nil {
			continue
		}
		if reason := b.admissible(d); reason != "" {
			b.skip("contention "+name, reason)
			continue
		}
		for _, be := range []string{"cpu", "metal"} {
			c := &caseResult{Dataset: d.name(), N: d.N, Dim: d.Dim, Layout: d.Layout, Backend: be + " (llm active)", Batch: 1,
				EligibleAvg: float64(d.N / d.Layout)}
			for run := 0; run < b.o.Runs; run++ {
				db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: uint32(b.o.BatchMax)})
				if err != nil {
					cancel()
					wg.Wait()
					return err
				}
				for w := 0; w < b.o.Warmup; w++ {
					_, _ = db.Search(memory.SearchRequest{Namespace: "ns0", Query: b.queries[d.Dim][w], TopK: 10})
				}
				c.Runs = append(c.Runs, b.measure(db, d, be, 1, run, 0))
				db.Close()
			}
			var p50, p95, p99, qps []float64
			for _, r := range c.Runs {
				p50, p95, p99, qps = append(p50, r.Wall.P50), append(p95, r.Wall.P95), append(p99, r.Wall.P99), append(qps, r.QPS)
			}
			c.MedWallP50, c.MedWallP95, c.MedWallP99, c.MedQPS = median(p50), median(p95), median(p99), median(qps)
			cr.Cases = append(cr.Cases, c)
			b.logf("contention %s %s: p95 %.3f ms", d.name(), be, c.MedWallP95)
		}
	}
	cancel()
	wg.Wait()
	cr.Completions, cr.LLMErrors = done.Load(), errs.Load()
	cr.SwapDelta = int64(swapUsedBytes()) - int64(swap0)
	return nil
}

// llmRSS sums the RSS of llama-server processes other than the embedding
// server on port 8092.
func llmRSS() uint64 {
	out := cmdOut("ps", "-axo", "rss=,args=")
	var total uint64
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "llama-server") && !strings.Contains(l, "8092") {
			f := strings.Fields(l)
			if v, err := strconv.ParseUint(f[0], 10, 64); err == nil {
				total += v * 1024
			}
		}
	}
	return total
}

// ---------------------------------------------------------------- concurrency

type concLevel struct {
	Clients int       `json:"clients"`
	QPS     []float64 `json:"qps_runs"`
	P50     []float64 `json:"p50_ms_runs"`
	P95     []float64 `json:"p95_ms_runs"`
	P99     []float64 `json:"p99_ms_runs"`
	MedQPS  float64   `json:"median_qps"`
	MedP50  float64   `json:"median_p50_ms"`
	MedP95  float64   `json:"median_p95_ms"`
	MedP99  float64   `json:"median_p99_ms"`
	Scaling float64   `json:"qps_vs_1_client"`
	Errors  int       `json:"errors"`
}

type concResult struct {
	Dataset  string      `json:"dataset"`
	Backend  string      `json:"backend"`
	Batching string      `json:"batching"` // "on" (default batch_max) or "off" (batch_max=1)
	Duration string      `json:"duration_per_level"`
	Levels   []concLevel `json:"levels"`
}

// concurrency runs closed-loop native searches with 1..N goroutines (each
// a separate cgo caller) sharing one handle, per backend, for a fixed time
// per level, repeated o.Runs times with rotating backend order.
func (b *bench) concurrency(d *dataset) error {
	qs := b.queries[d.Dim]
	res := map[string]*concResult{}
	modes := []string{"on"}
	if b.o.ConcBatchAB {
		modes = append(modes, "off")
	}
	type variant struct{ be, mode string }
	var variants []variant
	for _, be := range []string{"cpu", "metal"} {
		if contains(b.o.Backends, be) {
			for _, m := range modes {
				variants = append(variants, variant{be, m})
			}
		}
	}
	for run := 0; run < b.o.Runs; run++ {
		for vi := range variants {
			v := variants[(vi+run)%len(variants)]
			be := v.be
			bm := uint32(b.o.BatchMax)
			if v.mode == "off" {
				bm = 1
			}
			key := be + "/" + v.mode
			db, err := memory.Open(memory.Options{Path: d.path(), Backend: backendKind(be), MaxNativeBytes: b.o.Budget, BatchMax: bm})
			if err != nil {
				return err
			}
			for w := 0; w < b.o.Warmup; w++ {
				_, _ = db.Search(memory.SearchRequest{Namespace: "ns0", Query: qs[w], TopK: 10})
			}
			cr := res[key]
			if cr == nil {
				cr = &concResult{Dataset: d.name(), Backend: be, Batching: v.mode, Duration: b.o.ConcDuration.String()}
				for _, c := range b.o.ConcClients {
					cr.Levels = append(cr.Levels, concLevel{Clients: c})
				}
				res[key] = cr
			}
			for li, clients := range b.o.ConcClients {
				var mu sync.Mutex
				var lat []float64
				var errs atomic.Int64
				deadline := time.Now().Add(b.o.ConcDuration)
				start := time.Now()
				var wg sync.WaitGroup
				for c := 0; c < clients; c++ {
					wg.Add(1)
					go func(c int) {
						defer wg.Done()
						local := make([]float64, 0, 4096)
						for i := 0; time.Now().Before(deadline); i++ {
							t := time.Now()
							r, err := db.Search(memory.SearchRequest{Namespace: nsFor(d, i), Query: qs[(c*7919+i)%len(qs)], TopK: 10})
							if err != nil || len(r.Hits) == 0 {
								errs.Add(1)
								continue
							}
							local = append(local, ms(time.Since(t)))
						}
						mu.Lock()
						lat = append(lat, local...)
						mu.Unlock()
					}(c)
				}
				wg.Wait()
				el := time.Since(start).Seconds()
				lv := &cr.Levels[li]
				lv.QPS = append(lv.QPS, float64(len(lat))/el)
				lv.P50 = append(lv.P50, pct(lat, 50))
				lv.P95 = append(lv.P95, pct(lat, 95))
				lv.P99 = append(lv.P99, pct(lat, 99))
				lv.Errors += int(errs.Load())
			}
			db.Close()
		}
	}
	for _, v := range variants {
		cr := res[v.be+"/"+v.mode]
		if cr == nil || cr.Levels[0].MedQPS == 0 && cr.Levels[0].QPS == nil {
			continue
		}
		for i := range cr.Levels {
			lv := &cr.Levels[i]
			lv.MedQPS, lv.MedP50, lv.MedP95, lv.MedP99 = median(lv.QPS), median(lv.P50), median(lv.P95), median(lv.P99)
			if cr.Levels[0].MedQPS > 0 {
				lv.Scaling = lv.MedQPS / cr.Levels[0].MedQPS
			}
			b.rep.TotalErrors += lv.Errors
		}
		b.rep.Concurrency = append(b.rep.Concurrency, *cr)
		var parts []string
		for _, lv := range cr.Levels {
			parts = append(parts, fmt.Sprintf("%dc %.0f qps (%.2fx) p95 %.2f ms", lv.Clients, lv.MedQPS, lv.Scaling, lv.MedP95))
		}
		b.logf("concurrency %s %s batching=%s: %s", d.name(), v.be, v.mode, strings.Join(parts, "; "))
	}
	return nil
}
