// Command bench-real evaluates dense retrieval quality on the checked-in
// synthetic fixture with real embeddings from a local llama.cpp server, for
// each backend, using identical chunks, document vectors and query vectors.
// It reports Recall@5/10 (recall_any: at least one acceptable evidence event
// in the top k), MRR and per-query results, and compares backends.
//
// This is not LLM answer accuracy and not a RAW-RAG reproduction (no
// reranker). Start the provider first: scripts/embed-server.sh start
package main

import (
	"context"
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
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// Per-provider defaults. llamacpp matches scripts/embed-server.sh; ollama
// matches `ollama pull nomic-embed-text` (digest pinned below).
var providerDefaults = map[string]map[string]string{
	"llamacpp": {
		"MEMORY_EMBED_URL":      "http://127.0.0.1:8092",
		"MEMORY_EMBED_MODEL":    "nomic-embed-text-v1.5",
		"MEMORY_EMBED_DIM":      "768",
		"MEMORY_EMBED_REVISION": "sha256:3e24342164b3d94991ba9692fdc0dd08e3fd7362e0aacc396a9a5c54a544c3b7",
		"MEMORY_PROFILE_ID":     "nomic-embed-text-v1.5-q8_0",
	},
	"llamacpp-bge-small": {
		"MEMORY_EMBED_URL":      "http://127.0.0.1:8094",
		"MEMORY_EMBED_MODEL":    "bge-small-en-v1.5",
		"MEMORY_EMBED_DIM":      "384",
		"MEMORY_EMBED_REVISION": "sha256:f046db1dc724cf4f6f0a0c5917e922823b73eb1d27b8f9a9c2797f7866974804",
		"MEMORY_PROFILE_ID":     "bge-small-en-v1.5-q8_0",
	},
	"ollama": {
		"MEMORY_EMBED_URL":      "http://127.0.0.1:11434",
		"MEMORY_EMBED_MODEL":    "nomic-embed-text",
		"MEMORY_EMBED_DIM":      "768",
		"MEMORY_EMBED_REVISION": "sha256:0a109f422b47e3a30ba2b10eca18548e944e8a23073ee3f3e947efcf3c45e59f",
		"MEMORY_PROFILE_ID":     "nomic-embed-text-ollama-f16",
	},
}

var defaults = providerDefaults["llamacpp"]

func env(k string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return defaults[k]
}

type fixture struct {
	Base       int64 `json:"base_created_at_ms"`
	Namespaces []struct {
		Namespace     string `json:"namespace"`
		Conversations []struct {
			ID    string `json:"conversation_id"`
			Turns []struct {
				ID   string `json:"id"`
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"turns"`
		} `json:"conversations"`
	} `json:"namespaces"`
}

type query struct {
	ID        string   `json:"id"`
	Namespace string   `json:"namespace"`
	Category  string   `json:"category"`
	Text      string   `json:"text"`
	Relevant  []string `json:"relevant"`
}

type hitOut struct {
	EventID string  `json:"event_id"`
	ChunkID int64   `json:"chunk_id"`
	Score   float32 `json:"score"`
	NS      string  `json:"namespace"`
}

type queryResult struct {
	ID         string   `json:"id"`
	Category   string   `json:"category"`
	Namespace  string   `json:"namespace"`
	Text       string   `json:"text"`
	Relevant   []string `json:"relevant"`
	Rank       int      `json:"rank"` // 1-based rank of first acceptable evidence; 0 = not in top k
	TopScore   float32  `json:"top_score"`
	Leaks      int      `json:"cross_namespace_hits"`
	Hits       []hitOut `json:"hits"`
	NativeNs   int64    `json:"native_search_ns"`
	FullTextNs int64    `json:"full_text_search_ns"`
}

type metrics struct {
	Positive  int     `json:"positive_queries"`
	Recall1   float64 `json:"recall_at_1"`
	Recall5   float64 `json:"recall_at_5"`
	Recall10  float64 `json:"recall_at_10"`
	MRR       float64 `json:"mrr"`
	Negatives int     `json:"no_evidence_queries"`
}

type backendResult struct {
	Requested  string                        `json:"requested"`
	Effective  string                        `json:"effective"`
	Device     string                        `json:"device"`
	Overall    metrics                       `json:"overall"`
	ByCategory map[string]metrics            `json:"by_category"`
	Leaks      int                           `json:"cross_namespace_hits"`
	Queries    []queryResult                 `json:"queries"`
	Latency    map[string]map[string]float64 `json:"latency_ms"`
	Stats      *memory.Stats                 `json:"engine_stats"`
}

type report struct {
	RunID        string             `json:"run_id"`
	Started      string             `json:"started_utc"`
	Environment  map[string]string  `json:"environment"`
	Provider     embed.ProviderInfo `json:"provider"`
	ProviderKind string             `json:"provider_kind"`
	ProfileID    string             `json:"profile_id"`
	Events       int                `json:"events"`
	Chunks       int                `json:"chunks"`
	MaxTokens    int                `json:"max_chunk_tokens_observed"`
	TotalTokens  int                `json:"total_tokens"`
	NSChunks     map[string]int     `json:"chunks_per_namespace"`
	TopK         int                `json:"top_k"`
	EmbedNs      map[string]float64 `json:"embedding_ms"`
	Backends     []backendResult    `json:"backends"`
	Parity       []parityResult     `json:"backend_parity"`
	Gate         map[string]any     `json:"quality_gate"`
}

type parityResult struct {
	A, B            string  `json:"-"`
	Pair            string  `json:"pair"`
	MaxScoreDiff    float64 `json:"max_abs_score_diff"`
	IdenticalLists  int     `json:"identical_topk_lists"`
	TieOnlyReorders int     `json:"tie_only_reorders"`
	RealMismatches  int     `json:"mismatches"`
	MetricsEqual    bool    `json:"metrics_equal"`
}

func main() {
	fixDir := flag.String("fixtures", "fixtures/real", "fixture directory")
	outDir := flag.String("out", "bench/results", "results directory")
	backends := flag.String("backends", "cpu,metal", "comma-separated backends to evaluate")
	topK := flag.Int("k", 10, "top k")
	runID := flag.String("run-id", "", "run ID (default: UTC timestamp + git sha)")
	provider := flag.String("provider", "llamacpp", "embedding provider: llamacpp | ollama")
	model := flag.String("model", "nomic", "llamacpp model: nomic | bge-small (scripts/embed-server.sh EMBED_MODEL)")
	flag.Parse()
	key := *provider
	if *provider == "llamacpp" && *model != "nomic" {
		key = "llamacpp-" + *model
	}
	d, ok := providerDefaults[key]
	if !ok {
		fmt.Fprintln(os.Stderr, "bench-real: -provider must be llamacpp or ollama; -model nomic or bge-small (llamacpp only)")
		os.Exit(2)
	}
	modelKey = *model
	defaults = d
	providerKind = *provider
	if err := run(*fixDir, *outDir, strings.Split(*backends, ","), *topK, *runID); err != nil {
		fmt.Fprintln(os.Stderr, "bench-real:", err)
		os.Exit(1)
	}
}

func cmdOut(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(b))
}

func environment() map[string]string {
	sha := cmdOut("git", "rev-parse", "--short", "HEAD")
	if cmdOut("git", "status", "--porcelain", "--untracked-files=no") != "" {
		sha += "-dirty"
	}
	e := map[string]string{
		"git_sha":      sha,
		"go":           runtime.Version(),
		"os":           runtime.GOOS + "/" + runtime.GOARCH,
		"native_build": memory.NativeBuildID(),
	}
	if runtime.GOOS == "darwin" {
		e["macos"] = cmdOut("sw_vers", "-productVersion")
		e["cpu"] = cmdOut("sysctl", "-n", "machdep.cpu.brand_string")
		e["mem_bytes"] = cmdOut("sysctl", "-n", "hw.memsize")
		e["power"] = cmdOut("sh", "-c", "pmset -g batt | head -1")
	}
	// Provider device: what llama.cpp reports as available. Actual offload is
	// not observable at the default log level; recorded as "available".
	if out, err := exec.Command("llama-server", "--list-devices").CombinedOutput(); err == nil {
		var devs []string
		for _, l := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(l, "  ") && strings.Contains(l, ":") {
				devs = append(devs, strings.TrimSpace(l))
			}
		}
		e["provider_device"] = "available: " + strings.Join(devs, "; ") + " (offload not verified)"
	}
	return e
}

func run(fixDir, outDir string, backends []string, topK int, runID string) error {
	ctx := context.Background()
	started := time.Now().UTC()
	envInfo := environment()
	if runID == "" {
		runID = started.Format("20060102T150405Z") + "-" + envInfo["git_sha"]
	}
	var fx fixture
	var qs struct {
		Queries []query `json:"queries"`
	}
	if err := readJSON(filepath.Join(fixDir, "conversations.json"), &fx); err != nil {
		return err
	}
	if err := readJSON(filepath.Join(fixDir, "queries.json"), &qs); err != nil {
		return err
	}
	var dim uint32
	fmt.Sscan(env("MEMORY_EMBED_DIM"), &dim)
	ecfg := embed.Config{Provider: providerKind, URL: env("MEMORY_EMBED_URL"), Model: env("MEMORY_EMBED_MODEL"),
		Dim: dim, Revision: env("MEMORY_EMBED_REVISION"), BatchSize: 16, Timeout: 120 * time.Second}
	var l provider
	switch providerKind {
	case "ollama":
		o, err := embed.NewOllama(ctx, ecfg)
		if err != nil {
			return fmt.Errorf("%w\n  real-mode evaluation stopped: start Ollama and `ollama pull nomic-embed-text`", err)
		}
		l = ollamaProvider{o}
	default:
		lc, err := embed.NewLlamaCpp(ctx, ecfg)
		if err != nil {
			return fmt.Errorf("%w\n  real-mode evaluation stopped: start the provider with scripts/embed-server.sh start", err)
		}
		l = llamaProvider{lc}
	}
	profile := &memory.Profile{ID: env("MEMORY_PROFILE_ID"), Dim: dim, Provider: providerKind, Model: ecfg.Model,
		Revision: ecfg.Revision, Tokenizer: l.Tokenizer(), Normalization: "l2-fp32"}

	// 1. Chunk and embed every event once (identical inputs for all backends).
	type evRef struct {
		ns  string
		rec *pb.Event
	}
	var evs []evRef
	var texts []string
	type pos struct{ ev, ch int }
	var where []pos
	rep := &report{RunID: runID, Started: started.Format(time.RFC3339), Environment: envInfo, Provider: l.info(), ProviderKind: providerKind,
		ProfileID: profile.ID, TopK: topK, EmbedNs: map[string]float64{}, NSChunks: map[string]int{}}
	t0 := time.Now()
	ord := int64(0)
	for _, ns := range fx.Namespaces {
		for _, c := range ns.Conversations {
			for i, t := range c.Turns {
				ord++
				created := fx.Base + ord*60000
				spans, err := l.Chunk(ctx, t.Text, memory.MaxChunkTokens)
				if err != nil {
					return fmt.Errorf("chunk %s: %w", t.ID, err)
				}
				e := &pb.Event{EventId: t.ID, ConversationId: c.ID, Ordinal: int64(i + 1), Role: t.Role, Text: t.Text,
					CreatedAtMs: &created, Tokenizer: l.Tokenizer()}
				for _, s := range spans {
					e.Chunks = append(e.Chunks, &pb.Chunk{ByteStart: s.Start, ByteEnd: s.End, TokenCount: s.Tokens})
					where = append(where, pos{len(evs), len(e.Chunks) - 1})
					texts = append(texts, t.Text[s.Start:s.End])
					rep.NSChunks[ns.Namespace]++
					rep.TotalTokens += int(s.Tokens)
					rep.MaxTokens = max(rep.MaxTokens, int(s.Tokens))
				}
				evs = append(evs, evRef{ns.Namespace, e})
			}
		}
	}
	rep.EmbedNs["chunking_total"] = ms(time.Since(t0))
	t0 = time.Now()
	vecs, err := l.Embed(ctx, embed.Document, texts)
	if err != nil {
		return fmt.Errorf("embed documents: %w", err)
	}
	rep.EmbedNs["documents_total"] = ms(time.Since(t0))
	for i, w := range where {
		evs[w.ev].rec.Chunks[w.ch].Vector = vecs[i]
	}
	rep.Events, rep.Chunks = len(evs), len(texts)

	qtexts := make([]string, len(qs.Queries))
	for i, q := range qs.Queries {
		qtexts[i] = q.Text
	}
	qvecs := make([][]float32, len(qtexts))
	var qlat []float64
	for i, qt := range qtexts { // one at a time: per-query embedding latency
		t := time.Now()
		v, err := l.Embed(ctx, embed.Query, []string{qt})
		if err != nil {
			return fmt.Errorf("embed query: %w", err)
		}
		qlat = append(qlat, ms(time.Since(t)))
		qvecs[i] = v[0]
	}
	rep.EmbedNs["query_p50"] = pct(qlat, 50)
	rep.EmbedNs["query_p95"] = pct(qlat, 95)

	// 2. Evaluate each backend on identical data.
	tmp, err := os.MkdirTemp("", "memdb-bench-real-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, bname := range backends {
		bname = strings.TrimSpace(bname)
		bk, err := memory.ParseBackend(bname)
		if err != nil {
			return err
		}
		db, err := memory.Open(memory.Options{Path: filepath.Join(tmp, bname+".db"), Backend: bk, Profile: profile})
		if err != nil {
			return fmt.Errorf("open %s: %w", bname, err)
		}
		svc := service.New(db, service.Options{Embedder: l, Logger: log})
		byNS := map[string][]*pb.Event{}
		var order []string
		for _, e := range evs {
			if _, ok := byNS[e.ns]; !ok {
				order = append(order, e.ns)
			}
			byNS[e.ns] = append(byNS[e.ns], e.rec)
		}
		for _, ns := range order {
			if _, err := svc.Append(ctx, &pb.AppendRequest{Namespace: ns, Events: byNS[ns], ProfileId: profile.ID}); err != nil {
				db.Close()
				return fmt.Errorf("%s append: %w", bname, err)
			}
		}
		br := backendResult{Requested: bname, ByCategory: map[string]metrics{}, Latency: map[string]map[string]float64{}}
		var nat, full []float64
		for i, q := range qs.Queries {
			t := time.Now()
			r, err := db.Search(memory.SearchRequest{Namespace: q.Namespace, Query: qvecs[i], TopK: topK})
			if err != nil {
				db.Close()
				return fmt.Errorf("%s search %s: %w", bname, q.ID, err)
			}
			natNs := time.Since(t)
			// Full text-to-results through the service (includes embedding).
			t = time.Now()
			if _, err := svc.Search(ctx, &pb.SearchRequest{Namespace: q.Namespace, TopK: uint32(topK),
				Query: &pb.SearchRequest_Text{Text: q.Text}}); err != nil {
				db.Close()
				return fmt.Errorf("%s text search %s: %w", bname, q.ID, err)
			}
			fullNs := time.Since(t)
			nat = append(nat, ms(natNs))
			full = append(full, ms(fullNs))
			br.Effective = r.Backend
			qr := queryResult{ID: q.ID, Category: q.Category, Namespace: q.Namespace, Text: q.Text, Relevant: q.Relevant,
				NativeNs: natNs.Nanoseconds(), FullTextNs: fullNs.Nanoseconds()}
			rel := map[string]bool{}
			for _, id := range q.Relevant {
				rel[id] = true
			}
			for j, h := range r.Hits {
				qr.Hits = append(qr.Hits, hitOut{EventID: h.EventID, ChunkID: h.ChunkID, Score: h.Score, NS: h.Namespace})
				if h.Namespace != q.Namespace {
					qr.Leaks++
				}
				if qr.Rank == 0 && rel[h.EventID] {
					qr.Rank = j + 1
				}
			}
			if len(r.Hits) > 0 {
				qr.TopScore = r.Hits[0].Score
			}
			br.Leaks += qr.Leaks
			br.Queries = append(br.Queries, qr)
		}
		br.Overall = score(br.Queries, "")
		for _, c := range []string{"exact", "paraphrase", "multi_turn", "changed_preference", "negative", "namespace"} {
			br.ByCategory[c] = score(br.Queries, c)
		}
		br.Latency["native_search"] = map[string]float64{"p50": pct(nat, 50), "p95": pct(nat, 95), "p99": pct(nat, 99)}
		br.Latency["full_text_search"] = map[string]float64{"p50": pct(full, 50), "p95": pct(full, 95), "p99": pct(full, 99)}
		br.Stats, _ = db.Stats()
		if br.Stats != nil {
			br.Device = br.Stats.BackendDevice
		}
		db.Close()
		rep.Backends = append(rep.Backends, br)
	}

	// 3. Backend parity on identical query vectors.
	for i := 1; i < len(rep.Backends); i++ {
		rep.Parity = append(rep.Parity, compare(rep.Backends[0], rep.Backends[i]))
	}
	pass := true
	for _, b := range rep.Backends {
		if b.Overall.Recall10 < 0.8 || b.Leaks > 0 {
			pass = false
		}
	}
	for _, p := range rep.Parity {
		if p.RealMismatches > 0 || !p.MetricsEqual {
			pass = false
		}
	}
	rep.Gate = map[string]any{"recall_at_10_target": 0.8, "pass": pass,
		"note": "diagnostic target on a small synthetic fixture; dense-only, no reranker; not RAW-RAG equivalence"}

	suffix := "-real"
	if providerKind != "llamacpp" {
		suffix = "-" + providerKind + "-real"
	} else if modelKey != "nomic" {
		suffix = "-" + modelKey + "-real"
	}
	dir := filepath.Join(outDir, runID+suffix)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "results.json"), b, 0o644); err != nil {
		return err
	}
	md := markdown(rep)
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Print(md)
	fmt.Printf("\nwrote %s\n", dir)
	return nil
}

func score(qr []queryResult, cat string) metrics {
	var m metrics
	var r1, r5, r10, mrr float64
	for _, q := range qr {
		if cat != "" && q.Category != cat {
			continue
		}
		if len(q.Relevant) == 0 {
			m.Negatives++
			continue
		}
		m.Positive++
		if q.Rank == 1 {
			r1++
		}
		if q.Rank >= 1 && q.Rank <= 5 {
			r5++
		}
		if q.Rank >= 1 && q.Rank <= 10 {
			r10++
		}
		if q.Rank > 0 {
			mrr += 1 / float64(q.Rank)
		}
	}
	if m.Positive > 0 {
		n := float64(m.Positive)
		m.Recall1, m.Recall5, m.Recall10, m.MRR = r1/n, r5/n, r10/n, mrr/n
	}
	return m
}

func compare(a, b backendResult) parityResult {
	p := parityResult{Pair: a.Effective + " vs " + b.Effective, MetricsEqual: a.Overall == b.Overall}
	for i := range a.Queries {
		ha, hb := a.Queries[i].Hits, b.Queries[i].Hits
		same := len(ha) == len(hb)
		tieOnly := true
		for j := 0; j < len(ha) && j < len(hb); j++ {
			d := math.Abs(float64(ha[j].Score - hb[j].Score))
			p.MaxScoreDiff = math.Max(p.MaxScoreDiff, d)
			if ha[j].ChunkID != hb[j].ChunkID {
				same = false
				if d > 1e-4 || !(nearTie(ha, j) || nearTie(hb, j)) {
					tieOnly = false
				}
			}
		}
		switch {
		case same:
			p.IdenticalLists++
		case tieOnly && len(ha) == len(hb):
			p.TieOnlyReorders++
		default:
			p.RealMismatches++
		}
	}
	return p
}

func nearTie(h []hitOut, j int) bool {
	return (j > 0 && math.Abs(float64(h[j].Score-h[j-1].Score)) <= 2e-4) ||
		(j+1 < len(h) && math.Abs(float64(h[j].Score-h[j+1].Score)) <= 2e-4)
}

func markdown(r *report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Real-mode retrieval evaluation — %s\n\n", r.RunID)
	fmt.Fprintf(&b, "Dense-only exact retrieval on the synthetic fixture (`fixtures/real`). Recall@k = at least one acceptable evidence event in the top k (recall_any). Not LLM answer accuracy; no reranker; not a RAW-RAG reproduction.\n\n")
	fmt.Fprintf(&b, "- Provider: %s `%s`, model `%s` (sha256 `%s`), tokenizer `%s`, dim %d, prefixes `%s` / `%s`\n",
		r.ProviderKind, r.Provider.BuildInfo, filepath.Base(r.Provider.ModelPath), r.Provider.ModelSHA256, r.Provider.TokenizerTag, r.Provider.Dim,
		strings.TrimSpace(r.Provider.DocPrefix), strings.TrimSpace(r.Provider.QueryPrefix))
	if d := r.Environment["provider_device"]; d != "" {
		fmt.Fprintf(&b, "- Provider device (llama-server --list-devices): `%s` — provider acceleration is not engine acceleration\n", d)
	}
	fmt.Fprintf(&b, "- Corpus: %d events, %d chunks, %d tokens (max %d per chunk), profile `%s`, k=%d\n", r.Events, r.Chunks, r.TotalTokens, r.MaxTokens, r.ProfileID, r.TopK)
	fmt.Fprintf(&b, "- Chunks per namespace: %v (with k=%d a random ranking would already find a single relevant chunk with probability k/N; Recall@1 and MRR are the more discriminating metrics on a fixture this small)\n", r.NSChunks, r.TopK)
	fmt.Fprintf(&b, "- Env: %s, macOS %s, %s, git %s\n\n", r.Environment["cpu"], r.Environment["macos"], r.Environment["go"], r.Environment["git_sha"])
	fmt.Fprintf(&b, "| backend | device | queries (+/none) | Recall@1 | Recall@5 | Recall@10 | MRR | cross-ns hits | native p50/p95 ms | full text p50/p95 ms |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, br := range r.Backends {
		fmt.Fprintf(&b, "| %s | %s | %d/%d | %.3f | %.3f | %.3f | %.3f | %d | %.3f / %.3f | %.2f / %.2f |\n", br.Effective, br.Device,
			br.Overall.Positive, br.Overall.Negatives, br.Overall.Recall1, br.Overall.Recall5, br.Overall.Recall10, br.Overall.MRR, br.Leaks,
			br.Latency["native_search"]["p50"], br.Latency["native_search"]["p95"],
			br.Latency["full_text_search"]["p50"], br.Latency["full_text_search"]["p95"])
	}
	fmt.Fprintf(&b, "\nQuery embedding latency p50/p95: %.2f / %.2f ms (dominates full text search).\n\n", r.EmbedNs["query_p50"], r.EmbedNs["query_p95"])
	if len(r.Backends) > 0 {
		fmt.Fprintf(&b, "## By category (%s)\n\n| category | positive | Recall@5 | Recall@10 | MRR |\n|---|---|---|---|---|\n", r.Backends[0].Effective)
		cats := make([]string, 0)
		for c := range r.Backends[0].ByCategory {
			cats = append(cats, c)
		}
		sort.Strings(cats)
		for _, c := range cats {
			m := r.Backends[0].ByCategory[c]
			if m.Positive == 0 {
				fmt.Fprintf(&b, "| %s | 0 (%d no-evidence) | – | – | – |\n", c, m.Negatives)
				continue
			}
			fmt.Fprintf(&b, "| %s | %d | %.3f | %.3f | %.3f |\n", c, m.Positive, m.Recall5, m.Recall10, m.MRR)
		}
	}
	if len(r.Parity) > 0 {
		fmt.Fprintf(&b, "\n## Backend parity (identical query vectors)\n\n| pair | identical top-k | tie-only reorders | mismatches | max abs score diff | metrics equal |\n|---|---|---|---|---|---|\n")
		for _, p := range r.Parity {
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %.2e | %v |\n", p.Pair, p.IdenticalLists, p.TieOnlyReorders, p.RealMismatches, p.MaxScoreDiff, p.MetricsEqual)
		}
	}
	if len(r.Backends) > 0 {
		fmt.Fprintf(&b, "\n## Per-query results (%s)\n\n| id | category | ns | query | relevant | rank | top hit (score) |\n|---|---|---|---|---|---|---|\n", r.Backends[0].Effective)
		for _, q := range r.Backends[0].Queries {
			top := "–"
			if len(q.Hits) > 0 {
				top = fmt.Sprintf("%s (%.3f)", q.Hits[0].EventID, q.Hits[0].Score)
			}
			rank := "miss"
			if len(q.Relevant) == 0 {
				rank = "n/a"
			} else if q.Rank > 0 {
				rank = fmt.Sprint(q.Rank)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", q.ID, q.Category, q.Namespace, q.Text, strings.Join(q.Relevant, ","), rank, top)
		}
	}
	fmt.Fprintf(&b, "\nQuality gate (Recall@10 >= 0.8 on every backend, zero cross-namespace hits, backend parity): **%v**\n", r.Gate["pass"])
	return b.String()
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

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

var (
	providerKind = "llamacpp"
	modelKey     = "nomic"
)

// provider is the subset of the embedding adapters used by the evaluation.
type provider interface {
	embed.Embedder
	info() embed.ProviderInfo
}

type llamaProvider struct{ *embed.LlamaCpp }

func (p llamaProvider) info() embed.ProviderInfo { return p.Info }

type ollamaProvider struct{ *embed.Ollama }

func (p ollamaProvider) info() embed.ProviderInfo { return p.Info }
