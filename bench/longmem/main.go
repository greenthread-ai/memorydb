// Command bench-longmem evaluates retrieval on the LongMemEval benchmark
// (cleaned S release) with the fixed design recorded in .klaudia/GOAL.md
// Phase 4 before any result was seen: a seeded stratified subset (10
// questions per type), raw turns as events, five variants measured in one
// run on the same database, session-level primary metrics, turn-level
// secondary metrics, and the same variants on fixtures/real.
//
// Needs the embedding server (scripts/embed-server.sh) and the reranker
// (scripts/rerank-server.sh). The dataset is downloaded on demand.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/rerank"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// Fixed design (GOAL.md Phase 4).
const (
	datasetRepo   = "xiaowu0162/longmemeval-cleaned"
	datasetRev    = "98d7416c24c778c2fee6e6f3006e7a073259d48f"
	datasetFile   = "longmemeval_s_cleaned.json"
	datasetSHA256 = "d6f21ea9d60a0d56f34a05b609c79c88a451d2ae03597821ea3d5a9678c3a442"
	fixedSeed     = "20261202"
	fixedPerType  = 10
	topK          = 10
	halfLifeDays  = 30
)

type variant struct {
	Name     string
	Mode     string
	Rerank   bool
	HalfLife float64
}

var variants = []variant{
	{"dense", "dense", false, 0},
	{"lexical", "lexical", false, 0},
	{"hybrid", "hybrid", false, 0},
	{"hybrid+rerank", "hybrid", true, 0},
	{"hybrid+rerank+recency", "hybrid", true, halfLifeDays},
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	data := flag.String("data", "bench/data/longmem", "dataset / cache / scratch directory (git-ignored)")
	out := flag.String("out", "bench/results", "results directory")
	perType := flag.Int("per-type", fixedPerType, "questions per type (the fixed design is 10; other values are smoke runs)")
	fixtures := flag.String("fixtures", "fixtures/real", "fixture suite also evaluated with the same variants")
	flag.Parse()
	if err := run(*data, *out, *fixtures, *perType); err != nil {
		fmt.Fprintln(os.Stderr, "bench-longmem:", err)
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

func logf(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(f, a...))
}

func ensureDataset(dir string) (string, error) {
	path := filepath.Join(dir, datasetFile)
	if _, err := os.Stat(path); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		url := fmt.Sprintf("https://huggingface.co/datasets/%s/resolve/%s/%s", datasetRepo, datasetRev, datasetFile)
		logf("downloading %s", url)
		resp, err := http.Get(url)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("download: HTTP %d", resp.StatusCode)
		}
		f, err := os.Create(path + ".part")
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(f, resp.Body); err != nil {
			f.Close()
			return "", err
		}
		f.Close()
		if err := os.Rename(path+".part", path); err != nil {
			return "", err
		}
	}
	got, err := fileSHA256(path)
	if err != nil {
		return "", err
	}
	if got != datasetSHA256 {
		return "", fmt.Errorf("%s sha256 %s != pinned %s", path, got, datasetSHA256)
	}
	return path, nil
}

// ---- metrics ----

type qmetrics struct {
	Rank1       int     `json:"first_relevant_rank"` // 0 = none in top k
	Recall1     float64 `json:"recall_at_1"`
	Recall5     float64 `json:"recall_at_5"`
	Recall10    float64 `json:"recall_at_10"`
	RecallAll5  float64 `json:"recall_all_at_5"`
	RecallAll10 float64 `json:"recall_all_at_10"`
	NDCG10      float64 `json:"ndcg_at_10"`
	MRR         float64 `json:"mrr_at_10"`
}

// score computes binary-relevance metrics over a ranked list of distinct
// units (sessions or events).
func score(ranked []string, relevant map[string]bool) qmetrics {
	var m qmetrics
	found := 0
	dcg := 0.0
	for i, u := range ranked {
		if i >= topK {
			break
		}
		if relevant[u] {
			found++
			dcg += 1 / math.Log2(float64(i+2))
			if m.Rank1 == 0 {
				m.Rank1 = i + 1
			}
		}
		if i+1 == 5 {
			m.RecallAll5 = frac(found, len(relevant))
		}
	}
	if len(ranked) < 5 {
		m.RecallAll5 = frac(found, len(relevant))
	}
	m.RecallAll10 = frac(found, len(relevant))
	ideal := 0.0
	for i := 0; i < min(len(relevant), topK); i++ {
		ideal += 1 / math.Log2(float64(i+2))
	}
	if ideal > 0 {
		m.NDCG10 = dcg / ideal
	}
	if m.Rank1 > 0 {
		m.MRR = 1 / float64(m.Rank1)
	}
	b := func(c bool) float64 {
		if c {
			return 1
		}
		return 0
	}
	m.Recall1, m.Recall5, m.Recall10 = b(m.Rank1 == 1), b(m.Rank1 >= 1 && m.Rank1 <= 5), b(m.Rank1 >= 1)
	return m
}

func frac(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

type agg struct {
	N           int     `json:"n"`
	Recall1     float64 `json:"recall_at_1"`
	Recall5     float64 `json:"recall_at_5"`
	Recall10    float64 `json:"recall_at_10"`
	RecallAll5  float64 `json:"recall_all_at_5"`
	RecallAll10 float64 `json:"recall_all_at_10"`
	NDCG10      float64 `json:"ndcg_at_10"`
	MRR         float64 `json:"mrr_at_10"`
}

func average(ms []qmetrics) agg {
	a := agg{N: len(ms)}
	for _, m := range ms {
		a.Recall1 += m.Recall1
		a.Recall5 += m.Recall5
		a.Recall10 += m.Recall10
		a.RecallAll5 += m.RecallAll5
		a.RecallAll10 += m.RecallAll10
		a.NDCG10 += m.NDCG10
		a.MRR += m.MRR
	}
	if a.N > 0 {
		n := float64(a.N)
		a.Recall1, a.Recall5, a.Recall10 = a.Recall1/n, a.Recall5/n, a.Recall10/n
		a.RecallAll5, a.RecallAll10, a.NDCG10, a.MRR = a.RecallAll5/n, a.RecallAll10/n, a.NDCG10/n, a.MRR/n
	}
	return a
}

// ---- run ----

type questionResult struct {
	QuestionID string              `json:"question_id"`
	Type       string              `json:"question_type"`
	Sessions   map[string]qmetrics `json:"session_level"` // by variant
	Turns      map[string]qmetrics `json:"turn_level,omitempty"`
	LatencyMs  map[string]float64  `json:"latency_ms"`
}

type variantSummary struct {
	Variant       string         `json:"variant"`
	Session       agg            `json:"session_level"`
	SessionByType map[string]agg `json:"session_level_by_type"`
	Turn          agg            `json:"turn_level"`
	TurnByType    map[string]agg `json:"turn_level_by_type"`
	LatencyP50    float64        `json:"latency_p50_ms"`
	LatencyP95    float64        `json:"latency_p95_ms"`
	Fixture       agg            `json:"fixture_real"`
}

type report struct {
	RunID       string            `json:"run_id"`
	Official    bool              `json:"official_fixed_design"`
	Started     string            `json:"started_utc"`
	Finished    string            `json:"finished_utc"`
	Environment map[string]string `json:"environment"`
	Design      map[string]any    `json:"design"`
	Selected    []string          `json:"selected_question_ids"`
	Ingest      map[string]any    `json:"ingest"`
	Summaries   []variantSummary  `json:"variants"`
	Questions   []questionResult  `json:"questions"`
	Hypotheses  []hypothesis      `json:"hypotheses"`
}

type hypothesis struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Met      bool   `json:"met"`
	Evidence string `json:"evidence"`
}

func pctl(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[max(0, min(len(s)-1, int(math.Ceil(p/100*float64(len(s))))-1))]
}

func run(dataDir, outDir, fixturesDir string, perType int) error {
	ctx := context.Background()
	started := time.Now().UTC()
	official := perType == fixedPerType
	sha := cmdOut("git", "rev-parse", "--short", "HEAD")
	if cmdOut("git", "status", "--porcelain", "--untracked-files=no") != "" {
		sha += "-dirty"
	}
	runID := started.Format("20060102T150405Z") + "-" + sha
	if !official {
		runID += fmt.Sprintf("-smoke%d", perType)
	}
	path, err := ensureDataset(dataDir)
	if err != nil {
		return err
	}
	sel, ids, err := selectSubset(path, fixedSeed, perType)
	if err != nil {
		return err
	}
	logf("selected %d questions (seed %s, %d per type)", len(ids), fixedSeed, perType)

	// Providers (pinned; see scripts/embed-server.sh and scripts/rerank-server.sh).
	ecfg := embed.Config{Provider: "llamacpp", URL: env("MEMORY_EMBED_URL", "http://127.0.0.1:8092"),
		Model: "nomic-embed-text-v1.5", Dim: 768,
		Revision:  "sha256:3e24342164b3d94991ba9692fdc0dd08e3fd7362e0aacc396a9a5c54a544c3b7",
		BatchSize: 32, Timeout: 180 * time.Second}
	emb, err := embed.NewLlamaCpp(ctx, ecfg)
	if err != nil {
		return fmt.Errorf("%w (start scripts/embed-server.sh)", err)
	}
	rr, err := rerank.NewLlamaCpp(ctx, rerank.Config{Provider: "llamacpp", URL: env("MEMORY_RERANK_URL", "http://127.0.0.1:8095"),
		Model: "bge-reranker-v2-m3", Revision: "sha256:a43c7c9b11a4c1517e5bf95151960e1621d1b72f7a493364b01e386cf1aaa1d3",
		Timeout: 180 * time.Second})
	if err != nil {
		return fmt.Errorf("%w (start scripts/rerank-server.sh)", err)
	}
	cache, err := openCache(filepath.Join(dataDir, "embed-cache-nomic-v1.5-q8.bin"), "nomic-embed-text-v1.5-q8_0", emb)
	if err != nil {
		return err
	}
	defer cache.Close()

	dbPath := filepath.Join(dataDir, "run-"+runID+".db")
	defer func() {
		for _, s := range []string{"", "-wal", "-shm"} {
			os.Remove(dbPath + s)
		}
	}()
	db, err := memory.Open(memory.Options{Path: dbPath, Backend: memory.BackendAuto,
		Profile: &memory.Profile{ID: "nomic-embed-text-v1.5-q8_0", Dim: 768, Provider: "llamacpp", Model: ecfg.Model,
			Revision: ecfg.Revision, Tokenizer: emb.Tokenizer(), Normalization: "l2-fp32"}})
	if err != nil {
		return err
	}
	defer db.Close()
	now := time.Now()
	svc := service.New(db, service.Options{Embedder: cache, Reranker: rr, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxInFlight: 4, MaxQueue: 64, Now: func() time.Time { return now }})

	// ---- ingest + evaluate LongMemEval questions ----
	rep := &report{RunID: runID, Official: official, Started: started.Format(time.RFC3339),
		Environment: map[string]string{"git_sha": sha, "go": runtime.Version(), "cpu": cmdOut("sysctl", "-n", "machdep.cpu.brand_string"),
			"macos": cmdOut("sw_vers", "-productVersion"), "embed_build": emb.Info.BuildInfo, "rerank_build": rr.BuildInfo,
			"rerank_model_sha256": rr.ModelSHA256, "embed_model_sha256": emb.Info.ModelSHA256},
		Design: map[string]any{"dataset": datasetRepo + "@" + datasetRev + "/" + datasetFile, "dataset_sha256": datasetSHA256,
			"license": "MIT", "seed": fixedSeed, "per_type": perType, "k": topK, "rerank_candidates": 30,
			"recency_half_life_days": halfLifeDays, "variants": variants,
			"primary":   "session level: recall_any@1/5/10, NDCG@10, MRR@10 over distinct sessions; relevant = answer_session_ids",
			"secondary": "turn level: same over distinct events; relevant = has_answer turns"},
		Selected: ids}
	var ingestDur time.Duration
	turns, chunks := 0, 0
	lat := map[string][]float64{}
	err = streamQuestions(path, func(q *lmeQuestion) error {
		if !sel[q.QuestionID] {
			return nil
		}
		ns := "q/" + q.QuestionID
		t0 := time.Now()
		evidenceTurns := map[string]bool{}
		occurrence := map[string]int{} // 13 of 500 haystacks repeat a session (same content, another date)
		for si, sess := range q.HaystackSessions {
			sid := q.HaystackSessionIDs[si]
			occ := occurrence[sid]
			occurrence[sid]++
			base, err := parseLMEDate(q.HaystackDates[si])
			if err != nil {
				return fmt.Errorf("%s: %w", q.QuestionID, err)
			}
			var evs []*pb.Event
			for ti, t := range sess {
				id := fmt.Sprintf("%s@%d#%d", sid, occ, ti) // conversation stays sid: session metrics unchanged
				if t.HasAnswer {
					evidenceTurns[id] = true
				}
				created := base.Add(time.Duration(ti) * time.Second).UnixMilli()
				evs = append(evs, &pb.Event{EventId: id, ConversationId: sid, Ordinal: int64(ti), Role: t.Role,
					Text: t.Content, CreatedAtMs: &created})
				turns++
			}
			resp, err := svc.Append(ctx, &pb.AppendRequest{Namespace: ns, Events: evs})
			if err != nil {
				return fmt.Errorf("%s session %s: %w", q.QuestionID, sid, err)
			}
			for _, r := range resp.Results {
				chunks += len(r.ChunkIds)
			}
		}
		ingestDur += time.Since(t0)
		qnow, err := parseLMEDate(q.QuestionDate)
		if err != nil {
			return err
		}
		now = qnow
		relSess := map[string]bool{}
		for _, s := range q.AnswerSessionIDs {
			relSess[s] = true
		}
		qr := questionResult{QuestionID: q.QuestionID, Type: q.QuestionType, Sessions: map[string]qmetrics{},
			Turns: map[string]qmetrics{}, LatencyMs: map[string]float64{}}
		for _, v := range variants {
			b := v.Rerank
			t1 := time.Now()
			resp, err := svc.Search(ctx, &pb.SearchRequest{Namespace: ns, TopK: topK, Mode: v.Mode, Rerank: &b,
				RecencyHalfLifeDays: v.HalfLife, Query: &pb.SearchRequest_Text{Text: q.Question}})
			if err != nil {
				return fmt.Errorf("%s %s: %w", q.QuestionID, v.Name, err)
			}
			ms := float64(time.Since(t1).Microseconds()) / 1000
			qr.LatencyMs[v.Name] = ms
			lat[v.Name] = append(lat[v.Name], ms)
			var sessRank, evRank []string
			seenS, seenE := map[string]bool{}, map[string]bool{}
			for _, h := range resp.Hits {
				sid := h.ConversationId
				if !seenS[sid] {
					seenS[sid] = true
					sessRank = append(sessRank, sid)
				}
				if !seenE[h.EventId] {
					seenE[h.EventId] = true
					evRank = append(evRank, h.EventId)
				}
			}
			qr.Sessions[v.Name] = score(sessRank, relSess)
			if len(evidenceTurns) > 0 {
				qr.Turns[v.Name] = score(evRank, evidenceTurns)
			}
		}
		rep.Questions = append(rep.Questions, qr)
		logf("%3d/%d %s (%s): %d sessions ingested in %.1fs; cache hits %d misses %d", len(rep.Questions), len(ids),
			q.QuestionID, q.QuestionType, len(q.HaystackSessions), time.Since(t0).Seconds(), cache.hits, cache.misses)
		return nil
	})
	if err != nil {
		return err
	}
	rep.Ingest = map[string]any{"questions": len(rep.Questions), "turns": turns, "chunks": chunks,
		"seconds": ingestDur.Seconds(), "embed_cache_hits": cache.hits, "embed_cache_misses": cache.misses}

	// ---- fixtures/real with the same variants ----
	fx, err := runFixture(ctx, svc, fixturesDir, &now)
	if err != nil {
		return err
	}

	// ---- aggregate ----
	for _, v := range variants {
		vs := variantSummary{Variant: v.Name, SessionByType: map[string]agg{}, TurnByType: map[string]agg{},
			LatencyP50: pctl(lat[v.Name], 50), LatencyP95: pctl(lat[v.Name], 95), Fixture: fx[v.Name]}
		var all, allT []qmetrics
		byT, byTT := map[string][]qmetrics{}, map[string][]qmetrics{}
		for _, q := range rep.Questions {
			all = append(all, q.Sessions[v.Name])
			byT[q.Type] = append(byT[q.Type], q.Sessions[v.Name])
			if m, ok := q.Turns[v.Name]; ok {
				allT = append(allT, m)
				byTT[q.Type] = append(byTT[q.Type], m)
			}
		}
		vs.Session, vs.Turn = average(all), average(allT)
		for t, ms := range byT {
			vs.SessionByType[t] = average(ms)
		}
		for t, ms := range byTT {
			vs.TurnByType[t] = average(ms)
		}
		rep.Summaries = append(rep.Summaries, vs)
	}
	get := func(name string) variantSummary {
		for _, s := range rep.Summaries {
			if s.Variant == name {
				return s
			}
		}
		return variantSummary{}
	}
	d, h, hr := get("dense"), get("hybrid"), get("hybrid+rerank")
	rep.Hypotheses = []hypothesis{
		{"H1", "hybrid Recall@5 >= dense Recall@5 (LongMemEval, session level)", h.Session.Recall5 >= d.Session.Recall5,
			fmt.Sprintf("hybrid %.3f vs dense %.3f", h.Session.Recall5, d.Session.Recall5)},
		{"H2", "hybrid+rerank Recall@1 > hybrid Recall@1 (LongMemEval, session level)", hr.Session.Recall1 > h.Session.Recall1,
			fmt.Sprintf("hybrid+rerank %.3f vs hybrid %.3f", hr.Session.Recall1, h.Session.Recall1)},
	}
	h3 := true
	var ev []string
	for _, s := range rep.Summaries {
		ok := s.Fixture.Recall10 == 1.0 && s.Fixture.MRR >= d.Fixture.MRR-0.02
		h3 = h3 && ok
		ev = append(ev, fmt.Sprintf("%s R@10 %.3f MRR %.3f", s.Variant, s.Fixture.Recall10, s.Fixture.MRR))
	}
	rep.Hypotheses = append(rep.Hypotheses, hypothesis{"H3",
		"fixtures/real: every variant Recall@10 = 1.0 and MRR >= dense MRR - 0.02", h3, strings.Join(ev, "; ")})

	rep.Finished = time.Now().UTC().Format(time.RFC3339)
	dir := filepath.Join(outDir, runID+"-longmem")
	if !official {
		dir = filepath.Join("build", "longmem-smoke", runID)
	}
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
	fmt.Println("\nwrote", dir)
	return nil
}

// ---- fixtures/real ----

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

type fxQuery struct {
	ID        string   `json:"id"`
	Namespace string   `json:"namespace"`
	Text      string   `json:"text"`
	Relevant  []string `json:"relevant"`
}

func runFixture(ctx context.Context, svc *service.Service, dir string, now *time.Time) (map[string]agg, error) {
	var fx fixture
	var qs struct {
		Queries []fxQuery `json:"queries"`
	}
	for f, v := range map[string]any{"conversations.json": &fx, "queries.json": &qs} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, v); err != nil {
			return nil, err
		}
	}
	ord := int64(0)
	for _, ns := range fx.Namespaces {
		for _, c := range ns.Conversations {
			var evs []*pb.Event
			for i, t := range c.Turns {
				ord++
				created := fx.Base + ord*60000
				evs = append(evs, &pb.Event{EventId: t.ID, ConversationId: c.ID, Ordinal: int64(i), Role: t.Role,
					Text: t.Text, CreatedAtMs: &created})
			}
			if _, err := svc.Append(ctx, &pb.AppendRequest{Namespace: "fx/" + ns.Namespace, Events: evs}); err != nil {
				return nil, err
			}
		}
	}
	*now = time.UnixMilli(fx.Base + (ord+1)*60000).Add(24 * time.Hour)
	out := map[string]agg{}
	for _, v := range variants {
		var ms []qmetrics
		for _, q := range qs.Queries {
			if len(q.Relevant) == 0 {
				continue // no-evidence queries have no recall
			}
			b := v.Rerank
			resp, err := svc.Search(ctx, &pb.SearchRequest{Namespace: "fx/" + q.Namespace, TopK: topK, Mode: v.Mode, Rerank: &b,
				RecencyHalfLifeDays: v.HalfLife, Query: &pb.SearchRequest_Text{Text: q.Text}})
			if err != nil {
				return nil, fmt.Errorf("fixture %s %s: %w", q.ID, v.Name, err)
			}
			var rank []string
			seen := map[string]bool{}
			for _, h := range resp.Hits {
				if !seen[h.EventId] {
					seen[h.EventId] = true
					rank = append(rank, h.EventId)
				}
			}
			rel := map[string]bool{}
			for _, r := range q.Relevant {
				rel[r] = true
			}
			ms = append(ms, score(rank, rel))
		}
		out[v.Name] = average(ms)
	}
	return out, nil
}

func markdown(r *report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Long-memory retrieval evaluation — %s\n\n", r.RunID)
	if !r.Official {
		b.WriteString("**Smoke run (not the fixed design): do not cite.**\n\n")
	}
	fmt.Fprintf(&b, "LongMemEval cleaned S (`%s`, sha256 `%s`, MIT), seeded stratified subset: %d questions (seed %s, %v per type; abstention and no-evidence questions excluded). Each haystack turn is one raw event; k=%d; reranker candidates 30; recency half-life %d days with now = question date. Primary metrics are session level (relevant = answer sessions); secondary are turn level (relevant = has_answer turns). Recall@k = at least one relevant unit in the top k.\n\n",
		r.Design["dataset"], datasetSHA256, len(r.Questions), fixedSeed, r.Design["per_type"], topK, halfLifeDays)
	fmt.Fprintf(&b, "Ingest: %v\n\n", r.Ingest)
	fmt.Fprintf(&b, "## Session level (primary)\n\n| variant | R@1 | R@5 | R@10 | recall_all@10 | NDCG@10 | MRR | p50 ms | p95 ms |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range r.Summaries {
		a := s.Session
		fmt.Fprintf(&b, "| %s | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.0f | %.0f |\n", s.Variant, a.Recall1, a.Recall5, a.Recall10,
			a.RecallAll10, a.NDCG10, a.MRR, s.LatencyP50, s.LatencyP95)
	}
	fmt.Fprintf(&b, "\n## Turn level (secondary, n = %d questions with has_answer turns)\n\n| variant | R@1 | R@5 | R@10 | NDCG@10 | MRR |\n|---|---|---|---|---|---|\n", r.Summaries[0].Turn.N)
	for _, s := range r.Summaries {
		a := s.Turn
		fmt.Fprintf(&b, "| %s | %.3f | %.3f | %.3f | %.3f | %.3f |\n", s.Variant, a.Recall1, a.Recall5, a.Recall10, a.NDCG10, a.MRR)
	}
	types := make([]string, 0)
	for t := range r.Summaries[0].SessionByType {
		types = append(types, t)
	}
	sort.Strings(types)
	fmt.Fprintf(&b, "\n## Session-level Recall@5 by question type\n\n| type |")
	for _, s := range r.Summaries {
		fmt.Fprintf(&b, " %s |", s.Variant)
	}
	b.WriteString("\n|---|" + strings.Repeat("---|", len(r.Summaries)) + "\n")
	for _, t := range types {
		fmt.Fprintf(&b, "| %s (n=%d) |", t, r.Summaries[0].SessionByType[t].N)
		for _, s := range r.Summaries {
			fmt.Fprintf(&b, " %.2f |", s.SessionByType[t].Recall5)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\n## fixtures/real (same variants)\n\n| variant | R@1 | R@5 | R@10 | MRR |\n|---|---|---|---|---|\n")
	for _, s := range r.Summaries {
		fmt.Fprintf(&b, "| %s | %.3f | %.3f | %.3f | %.3f |\n", s.Variant, s.Fixture.Recall1, s.Fixture.Recall5, s.Fixture.Recall10, s.Fixture.MRR)
	}
	fmt.Fprintf(&b, "\n## Hypotheses (fixed before the run)\n\n| id | hypothesis | met | evidence |\n|---|---|---|---|\n")
	for _, h := range r.Hypotheses {
		fmt.Fprintf(&b, "| %s | %s | %v | %s |\n", h.ID, h.Text, h.Met, h.Evidence)
	}
	b.WriteString("\nLimits: 60-question subset of 500 (cost); dense-only embedding model nomic-embed-text-v1.5 Q8; one reranker; retrieval metrics only (no answer generation); LongMemEval histories are synthetic chat logs.\n")
	return b.String()
}
