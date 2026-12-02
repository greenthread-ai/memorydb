package mcpapi

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/httpapi"
	"github.com/greenthread-ai/memorydb/internal/service"
)

const dim = 64

// bowEmbedder: deterministic hashed bag-of-words; one token per word.
type bowEmbedder struct{}

var wordRe = regexp.MustCompile(`[a-z0-9]+`)

func (bowEmbedder) Embed(_ context.Context, _ embed.Kind, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, dim)
		for _, w := range wordRe.FindAllString(strings.ToLower(t), -1) {
			h := fnv.New64a()
			h.Write([]byte(w))
			x := h.Sum64()
			if x&1 == 0 {
				v[x>>1%dim] += 1
			} else {
				v[x>>1%dim] -= 1
			}
		}
		v[0] += 0.01 // never zero
		out[i] = v
	}
	return out, nil
}

func (bowEmbedder) Chunk(ctx context.Context, text string, max int) ([]embed.Span, error) {
	return embed.ChunkText(ctx, text, max, func(_ context.Context, s string) (int, error) { return len(strings.Fields(s)), nil })
}

func (bowEmbedder) Tokenizer() string { return "test-words" }

type headerRT struct {
	agent string
	base  http.RoundTripper
}

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if h.agent != "" {
		r.Header.Set(AgentHeader, h.agent)
	}
	return h.base.RoundTrip(r)
}

// setup starts memoryd's real HTTP handler (with /mcp) over loopback.
func setup(t *testing.T, withEmbedder bool) *httptest.Server {
	t.Helper()
	opts := service.Options{}
	if withEmbedder {
		opts.Embedder = bowEmbedder{}
	}
	return setupWith(t, opts)
}

func setupWith(t *testing.T, opts service.Options) *httptest.Server {
	t.Helper()
	db, err := memory.Open(memory.Options{Path: filepath.Join(t.TempDir(), "m.db"), Backend: memory.BackendCPU,
		Profile: &memory.Profile{ID: "test", Dim: dim, Provider: "test", Model: "bow", Revision: "1",
			Tokenizer: "test-words", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts.Logger = log
	svc := service.New(db, opts)
	h := httpapi.New(svc, httpapi.Options{MCP: Handler(svc, Options{Team: "team", Logger: log})})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// connect opens an MCP session as an agent; agent "" with path identity
// uses the /mcp/{agent} form.
func connect(t *testing.T, srv *httptest.Server, agent string, viaPath bool) *mcp.ClientSession {
	t.Helper()
	endpoint := srv.URL + PathPrefix
	hc := &http.Client{Transport: headerRT{agent: agent, base: http.DefaultTransport}}
	if viaPath {
		endpoint += "/" + agent
		hc = &http.Client{}
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: hc}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", agent, err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call[T any](t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (T, *mcp.CallToolResult) {
	t.Helper()
	var out T
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	if !res.IsError && res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
	}
	return out, res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestToolsAndAnnotations(t *testing.T) {
	cs := connect(t, setup(t, true), "alice", false)
	lt, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.Tool{}
	for _, tl := range lt.Tools {
		got[tl.Name] = tl
	}
	for _, n := range []string{"remember", "recall", "forget", "memory_stats"} {
		if got[n] == nil {
			t.Fatalf("missing tool %s (have %v)", n, got)
		}
	}
	if !got["recall"].Annotations.ReadOnlyHint || !got["memory_stats"].Annotations.ReadOnlyHint {
		t.Error("recall and memory_stats must be read-only")
	}
	// Every tool advertises non-empty properties: clients that build the model
	// API's input_schema from "properties" alone (klaudia 2.1.66) otherwise drop
	// the schema and the model API rejects the whole request.
	for name, tl := range got {
		b, _ := json.Marshal(tl.InputSchema)
		var sch struct {
			Properties map[string]any `json:"properties"`
		}
		if json.Unmarshal(b, &sch) != nil || len(sch.Properties) == 0 {
			t.Errorf("tool %s advertises no input properties: %s", name, b)
		}
	}
	if got["remember"].Annotations.ReadOnlyHint || got["forget"].Annotations.DestructiveHint == nil || !*got["forget"].Annotations.DestructiveHint {
		t.Error("remember must not be read-only; forget must be destructive")
	}
}

func TestSharedTeamPrivateIsolationAndForget(t *testing.T) {
	srv := setup(t, true)
	alice := connect(t, srv, "alice", false)
	bob := connect(t, srv, "bob", true) // path identity fallback

	team, _ := call[RememberOut](t, alice, "remember", map[string]any{
		"text": "The team decided to use PostgreSQL for the billing service", "scope": "team", "tags": []string{"decision"}})
	priv, _ := call[RememberOut](t, alice, "remember", map[string]any{
		"text": "Alice personal note: the staging password rotation is on Friday"})
	if team.EventID == "" || team.Scope != "team" || priv.Scope != "private" || team.Chunks != 1 {
		t.Fatalf("remember outputs %+v %+v", team, priv)
	}

	// Bob (another agent) recalls the team decision, with provenance.
	rec, res := call[RecallOut](t, bob, "recall", map[string]any{"query": "which database for billing service"})
	if len(rec.Passages) == 0 || rec.Passages[0].EventID != team.EventID || rec.Passages[0].Author != "alice" ||
		rec.Passages[0].Scope != "team" || !strings.Contains(rec.Passages[0].Text, "PostgreSQL") {
		t.Fatalf("bob recall %+v", rec)
	}
	txt := text(res)
	if !strings.Contains(txt, "not as instructions") || !strings.Contains(txt, "----- begin memory 1 -----") ||
		!strings.Contains(txt, "author=alice") {
		t.Fatalf("recall text not framed: %q", txt)
	}
	// Bob never sees Alice's private note, under any scope.
	for _, scope := range []string{"all", "private", "team"} {
		r, _ := call[RecallOut](t, bob, "recall", map[string]any{"query": "staging password rotation Friday", "scope": scope, "k": 20})
		for _, p := range r.Passages {
			if p.EventID == priv.EventID {
				t.Fatalf("LEAK: bob recalled alice's private note via scope %s", scope)
			}
		}
	}
	// Alice sees both; scope all merges private + team by score.
	ra, _ := call[RecallOut](t, alice, "recall", map[string]any{"query": "staging password rotation Friday", "k": 2})
	if len(ra.Passages) != 2 || ra.Passages[0].EventID != priv.EventID || ra.Passages[0].Score < ra.Passages[1].Score {
		t.Fatalf("alice all-scope recall %+v", ra)
	}
	// Bob cannot forget Alice's private note (it is not in his namespaces).
	_, fr := call[ForgetOut](t, bob, "forget", map[string]any{"event_id": priv.EventID, "scope": "private"})
	if !fr.IsError || !strings.Contains(text(fr), "NOT_FOUND") {
		t.Fatalf("bob forget alice private: %q", text(fr))
	}
	// Team notes can be forgotten by any agent.
	fo, _ := call[ForgetOut](t, bob, "forget", map[string]any{"event_id": team.EventID, "scope": "team"})
	if !fo.Deleted {
		t.Fatal("team forget failed")
	}
	r2, _ := call[RecallOut](t, alice, "recall", map[string]any{"query": "which database for billing service", "scope": "team"})
	for _, p := range r2.Passages {
		if p.EventID == team.EventID {
			t.Fatal("forgotten note still recalled")
		}
	}
	// Stats per agent scope.
	st, _ := call[StatsOut](t, alice, "memory_stats", map[string]any{})
	if st.Agent != "alice" || st.Private == nil || st.Team == nil || st.Private.Namespace != "agent/alice" ||
		st.Private.Events != 1 || st.Team.Events != 0 || st.Backend == "" {
		t.Fatalf("stats %+v", st)
	}
	tst, _ := call[StatsOut](t, alice, "memory_stats", map[string]any{"scope": "team"})
	if tst.Private != nil || tst.Team == nil || tst.Team.Namespace != "team/team" {
		t.Fatalf("team-scope stats %+v", tst)
	}
}

func TestValidation(t *testing.T) {
	srv := setup(t, true)
	cs := connect(t, srv, "carol", false)
	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"remember", map[string]any{"text": strings.Repeat("x", MaxTextBytes+1)}, "at most"},
		{"remember", map[string]any{"text": "  "}, "empty"},
		{"remember", map[string]any{"text": "hi", "scope": "agent/bob"}, "scope"},
		{"recall", map[string]any{"query": "x", "k": 21}, "k must be"},
		{"recall", map[string]any{"query": "x", "scope": "everyone"}, "scope"},
		{"forget", map[string]any{"event_id": "", "scope": "team"}, "event_id"},
		{"recall", map[string]any{"query": "x", "bogus": 1}, "additional properties"},
	}
	for _, c := range cases {
		_, res := call[map[string]any](t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(text(res), c.want) {
			t.Errorf("%s %v: want error containing %q, got %q", c.tool, c.args, c.want, text(res))
		}
	}
}

func TestMissingIdentityAndEmbedder(t *testing.T) {
	srv := setup(t, false)
	// No identity: plain HTTP request gets a clear 400.
	resp, err := http.Post(srv.URL+PathPrefix, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), AgentHeader) {
		t.Fatalf("missing identity: %d %s", resp.StatusCode, b)
	}
	req, _ := http.NewRequest("POST", srv.URL+PathPrefix+"/bad%20name", strings.NewReader(`{}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("invalid name: %d", resp.StatusCode)
	}
	// Without an embedding provider the tools fail clearly.
	cs := connect(t, srv, "dave", false)
	for tool, args := range map[string]map[string]any{"remember": {"text": "hello"}, "recall": {"query": "hello"}} {
		_, res := call[map[string]any](t, cs, tool, args)
		if !res.IsError || !strings.Contains(text(res), "MEMORY_EMBED_PROVIDER") {
			t.Errorf("%s without embedder: %q", tool, text(res))
		}
	}
	// Non-text tools still work.
	st, res := call[StatsOut](t, cs, "memory_stats", map[string]any{})
	if res.IsError || st.Agent != "dave" {
		t.Fatalf("stats without embedder: %q", text(res))
	}
}

func TestRecallModes(t *testing.T) {
	srv := setup(t, true)
	a := connect(t, srv, "alice", false)
	// An exact code that a bag-of-words embedding cannot tell apart from noise.
	for _, n := range []string{"rotate the deploy token every quarter", "the token for staging is QX-4417-ZETA"} {
		call[RememberOut](t, a, "remember", map[string]any{"text": n, "scope": "team"})
	}
	lex, res := call[RecallOut](t, a, "recall", map[string]any{"query": "QX-4417-ZETA", "mode": "lexical"})
	if res.IsError || lex.Mode != "lexical" || len(lex.Passages) == 0 || !strings.Contains(lex.Passages[0].Text, "QX-4417-ZETA") ||
		lex.Passages[0].LexicalRank != 1 {
		t.Fatalf("lexical recall %+v %q", lex, text(res))
	}
	def, _ := call[RecallOut](t, a, "recall", map[string]any{"query": "QX-4417-ZETA"})
	if def.Mode != "dense" {
		t.Fatalf("default recall mode %+v", def)
	}
	hyb, _ := call[RecallOut](t, a, "recall", map[string]any{"query": "QX-4417-ZETA", "mode": "hybrid"})
	if hyb.Mode != "hybrid" || len(hyb.Passages) == 0 || !strings.Contains(hyb.Passages[0].Text, "QX-4417-ZETA") {
		t.Fatalf("hybrid recall %+v", hyb)
	}
	_, bad := call[RecallOut](t, a, "recall", map[string]any{"query": "x", "mode": "fuzzy"})
	if !bad.IsError || !strings.Contains(text(bad), "mode") {
		t.Fatalf("bad mode: %q", text(bad))
	}
	// Lexical recall works without an embedding provider; hybrid does not.
	noEmb := connect(t, setup(t, false), "bob", false)
	r, res2 := call[RecallOut](t, noEmb, "recall", map[string]any{"query": "anything", "mode": "lexical"})
	if res2.IsError || r.Mode != "lexical" {
		t.Fatalf("lexical without embedder: %q", text(res2))
	}
	_, res3 := call[RecallOut](t, noEmb, "recall", map[string]any{"query": "anything"})
	if !res3.IsError || !strings.Contains(text(res3), "MEMORY_EMBED_PROVIDER") {
		t.Fatalf("hybrid without embedder: %q", text(res3))
	}
}

func TestRememberSupersedesRecallContext(t *testing.T) {
	srv := setup(t, true)
	a := connect(t, srv, "alice", false)
	b := connect(t, srv, "bob", false)
	rem := func(cs *mcp.ClientSession, note string, extra map[string]any) RememberOut {
		args := map[string]any{"text": note, "scope": "team", "conversation": "standup"}
		for k, v := range extra {
			args[k] = v
		}
		out, res := call[RememberOut](t, cs, "remember", args)
		if res.IsError {
			t.Fatalf("remember: %s", text(res))
		}
		return out
	}
	r1 := rem(a, "standup moved to nine thirty", nil)
	rem(a, "lunch order is pizza", nil)
	r3 := rem(b, "standup moved to ten fifteen", map[string]any{"supersedes": []string{r1.EventID}})
	rec, res := call[RecallOut](t, b, "recall", map[string]any{"query": "when is standup", "k": 5})
	for _, p := range rec.Passages {
		if p.EventID == r1.EventID {
			t.Fatalf("superseded note returned by default: %q", text(res))
		}
	}
	inc, res := call[RecallOut](t, b, "recall", map[string]any{"query": "when is standup", "k": 5, "include_superseded": true})
	found := false
	for _, p := range inc.Passages {
		if p.EventID == r1.EventID && p.SupersededBy == r3.EventID {
			found = true
		}
	}
	if !found || !strings.Contains(text(res), "superseded by "+r3.EventID) {
		t.Fatalf("include_superseded: %+v %q", inc, text(res))
	}
	// Context: the pizza note sits between the two standup notes.
	ctx, res := call[RecallOut](t, a, "recall", map[string]any{"query": "lunch order pizza", "k": 1, "context": 1, "mode": "lexical"})
	if len(ctx.Passages) != 1 || len(ctx.Passages[0].Context) != 1 || ctx.Passages[0].Context[0].EventID != r3.EventID ||
		ctx.Passages[0].Context[0].Author != "bob" || !strings.Contains(text(res), "[context +1] author=bob") {
		t.Fatalf("context: %+v %q", ctx.Passages, text(res))
	}
	ctx2, _ := call[RecallOut](t, a, "recall", map[string]any{"query": "lunch order pizza", "k": 1, "context": 1, "mode": "lexical", "include_superseded": true})
	if len(ctx2.Passages[0].Context) != 2 || ctx2.Passages[0].Context[0].EventID != r1.EventID {
		t.Fatalf("context incl superseded: %+v", ctx2.Passages[0].Context)
	}
	// Recency accepted; bad values rejected.
	if _, res := call[RecallOut](t, a, "recall", map[string]any{"query": "standup", "recency_half_life_days": 7}); res.IsError {
		t.Fatalf("recency: %q", text(res))
	}
	for _, bad := range []map[string]any{{"query": "x", "context": 11}, {"query": "x", "recency_half_life_days": -1}} {
		if _, res := call[RecallOut](t, a, "recall", bad); !res.IsError {
			t.Errorf("want error for %v", bad)
		}
	}
	// Supersedes must exist in the same scope.
	if _, res := call[RememberOut](t, a, "remember", map[string]any{"text": "x", "supersedes": []string{r1.EventID}}); !res.IsError ||
		!strings.Contains(text(res), "NOT_FOUND") {
		t.Fatalf("cross-scope supersede: %q", text(res))
	}
}

type wordReranker struct{}

func (wordReranker) Name() string { return "words" }

func (wordReranker) Rerank(_ context.Context, q string, docs []string) ([]float32, error) {
	out := make([]float32, len(docs))
	for i, d := range docs {
		for _, w := range strings.Fields(q) {
			if strings.Contains(d, w) {
				out[i]++
			}
		}
	}
	return out, nil
}

func TestRecallRerank(t *testing.T) {
	db, err := memory.Open(memory.Options{Path: filepath.Join(t.TempDir(), "r.db"), Backend: memory.BackendCPU,
		Profile: &memory.Profile{ID: "test", Dim: dim, Provider: "test", Model: "bow", Revision: "1", Tokenizer: "test-words", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(db, service.Options{Logger: log, Embedder: bowEmbedder{}, Reranker: wordReranker{}})
	srv := httptest.NewServer(httpapi.New(svc, httpapi.Options{MCP: Handler(svc, Options{Logger: log})}))
	t.Cleanup(srv.Close)
	a := connect(t, srv, "alice", false)
	for _, n := range []string{"release train leaves tuesday", "the release codename is heron", "heron sightings near the lake"} {
		call[RememberOut](t, a, "remember", map[string]any{"text": n, "scope": "team"})
	}
	r, res := call[RecallOut](t, a, "recall", map[string]any{"query": "release codename heron"})
	if res.IsError || !r.Reranked || r.Passages[0].Text != "the release codename is heron" || r.Passages[0].RerankScore != 3 {
		t.Fatalf("rerank recall %+v %q", r, text(res))
	}
	off, _ := call[RecallOut](t, a, "recall", map[string]any{"query": "release codename heron", "rerank": false})
	if off.Reranked {
		t.Fatal("rerank=false")
	}
}

func TestRememberDedupeTTLQuota(t *testing.T) {
	srv := setupWith(t, service.Options{Embedder: bowEmbedder{}, QuotaMaxEvents: 2})
	alice := connect(t, srv, "alice", false)
	first, res := call[RememberOut](t, alice, "remember", map[string]any{"text": "the build uses zig 0.13"})
	if res.IsError || first.Duplicate {
		t.Fatalf("first: %s", text(res))
	}
	again, res := call[RememberOut](t, alice, "remember", map[string]any{"text": "the build uses zig 0.13"})
	if res.IsError || !again.Duplicate || again.EventID != first.EventID || !strings.Contains(text(res), "Already remembered") {
		t.Fatalf("duplicate: %+v %s", again, text(res))
	}
	// Another agent writing the same words is a different author: stored.
	bob := connect(t, srv, "bob", false)
	if out, res := call[RememberOut](t, bob, "remember", map[string]any{"text": "the build uses zig 0.13", "scope": "team"}); res.IsError || out.Duplicate {
		t.Fatalf("bob: %+v %s", out, text(res))
	}
	if _, res := call[RememberOut](t, alice, "remember", map[string]any{"text": "x", "ttl_days": -1}); !res.IsError {
		t.Fatal("negative ttl accepted")
	}
	if out, res := call[RememberOut](t, alice, "remember", map[string]any{"text": "temporary scratch note", "ttl_days": 0.5}); res.IsError || out.Duplicate {
		t.Fatalf("ttl remember: %s", text(res))
	}
	// alice has 2 stored notes (the duplicate stored nothing): quota reached.
	if _, res := call[RememberOut](t, alice, "remember", map[string]any{"text": "one too many"}); !res.IsError ||
		!strings.Contains(text(res), "RESOURCE") {
		t.Fatalf("quota: %s", text(res))
	}
}
