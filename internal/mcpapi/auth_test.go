package mcpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/httpapi"
	"github.com/greenthread-ai/memorydb/internal/service"
)

type tokenRT struct {
	token, agent string
}

func (t tokenRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if t.token != "" {
		r.Header.Set("Authorization", "Bearer "+t.token)
	}
	if t.agent != "" {
		r.Header.Set(AgentHeader, t.agent)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// setupAuth starts the real HTTP front end with a token file. The MCP team
// option is deliberately different from every token's team: with auth on
// the team must come from the token.
func setupAuth(t *testing.T) (*httptest.Server, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	tokens := map[string]string{}
	var f auth.File
	for _, e := range []auth.Entry{
		{Agent: "alice", Team: "core", Projects: []string{"apollo"}},
		{Agent: "bob", Team: "core", ReadOnly: true},
		{Agent: "carol", Team: "other"},
		{Agent: "dave", Projects: []string{"apollo"}},
	} {
		tok, err := auth.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		e.TokenSHA256 = auth.Hash(tok)
		tokens[e.Agent] = tok
		f.Tokens = append(f.Tokens, e)
	}
	file := filepath.Join(dir, "tokens.json")
	if err := auth.WriteFile(file, &f); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	db, err := memory.Open(memory.Options{Path: filepath.Join(dir, "m.db"), Backend: memory.BackendCPU,
		Profile: &memory.Profile{ID: "test", Dim: dim, Provider: "test", Model: "bow", Revision: "1",
			Tokenizer: "test-words", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(db, service.Options{Logger: log, Embedder: bowEmbedder{}, AuthRequired: true})
	h := httpapi.New(svc, httpapi.Options{Auth: store, MCP: Handler(svc, Options{Team: "configured", Logger: log})})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, tokens
}

func connectAuth(t *testing.T, srv *httptest.Server, token, agent string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL + PathPrefix,
		HTTPClient: &http.Client{Transport: tokenRT{token, agent}}}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// rawMCP posts an initialize request and returns the HTTP status.
func rawMCP(t *testing.T, url, token, agent string) int {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if agent != "" {
		req.Header.Set(AgentHeader, agent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestAuthIdentityAndSpoofing(t *testing.T) {
	srv, tok := setupAuth(t)
	mcpURL := srv.URL + PathPrefix
	cases := []struct {
		name, url, token, agent string
		want                    int
	}{
		{"no token", mcpURL, "", "", 401},
		{"no token, header claim", mcpURL, "", "alice", 401},
		{"unknown token", mcpURL, "mdb_" + strings.Repeat("0", 64), "", 401},
		{"token only", mcpURL, tok["alice"], "", 200},
		{"matching header", mcpURL, tok["alice"], "alice", 200},
		{"spoofed header", mcpURL, tok["alice"], "bob", 403},
		{"matching path", mcpURL + "/alice", tok["alice"], "", 200},
		{"spoofed path", mcpURL + "/bob", tok["alice"], "", 403},
	}
	for _, c := range cases {
		if got := rawMCP(t, c.url, c.token, c.agent); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	// The identity reported to the agent is the token's, with the token's team.
	st, res := call[StatsOut](t, connectAuth(t, srv, tok["alice"], ""), "memory_stats", map[string]any{})
	if res.IsError || st.Agent != "alice" || st.Private == nil || st.Private.Namespace != "agent/alice" ||
		st.Team == nil || st.Team.Namespace != "team/core" {
		t.Fatalf("stats as alice: %+v %s", st, text(res))
	}
}

func TestAuthScopeIsolation(t *testing.T) {
	srv, tok := setupAuth(t)
	alice := connectAuth(t, srv, tok["alice"], "")
	remember := func(cs *mcp.ClientSession, args map[string]any) (RememberOut, *mcp.CallToolResult) {
		return call[RememberOut](t, cs, "remember", args)
	}
	ids := map[string]string{}
	for _, c := range []struct {
		key  string
		args map[string]any
	}{
		{"private", map[string]any{"text": "alice private kiwi secret"}},
		{"team", map[string]any{"text": "core team kiwi plan", "scope": "team"}},
		{"project", map[string]any{"text": "apollo project kiwi launch", "scope": "project", "project": "apollo"}},
	} {
		out, res := remember(alice, c.args)
		if res.IsError {
			t.Fatalf("alice remember %s: %s", c.key, text(res))
		}
		ids[c.key] = out.EventID
	}
	if _, res := remember(alice, map[string]any{"text": "x", "scope": "project", "project": "zeus"}); !res.IsError ||
		!strings.Contains(text(res), "PERMISSION_DENIED") {
		t.Fatalf("unlisted project write: %s", text(res))
	}

	seen := func(cs *mcp.ClientSession, args map[string]any) (map[string]string, *mcp.CallToolResult) {
		t.Helper()
		args["query"] = "kiwi"
		args["k"] = 10
		out, res := call[RecallOut](t, cs, "recall", args)
		got := map[string]string{}
		for _, p := range out.Passages {
			got[p.EventID] = p.Scope
		}
		return got, res
	}
	expect := func(who string, got map[string]string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s sees %v, want %v", who, got, want)
			return
		}
		for _, k := range want {
			if _, ok := got[ids[k]]; !ok {
				t.Errorf("%s does not see %s note (got %v)", who, k, got)
			}
		}
	}

	got, _ := seen(alice, map[string]any{})
	expect("alice/all", got, "private", "team", "project")
	if got[ids["project"]] != "project/apollo" || got[ids["team"]] != "team" || got[ids["private"]] != "private" {
		t.Errorf("scope labels %v", got)
	}

	bob := connectAuth(t, srv, tok["bob"], "")
	got, _ = seen(bob, map[string]any{})
	expect("bob/all (teammate, no projects)", got, "team")
	if _, res := seen(bob, map[string]any{"scope": "project", "project": "apollo"}); !res.IsError {
		t.Error("bob read an unlisted project")
	}

	carol := connectAuth(t, srv, tok["carol"], "")
	got, _ = seen(carol, map[string]any{})
	expect("carol/all (other team)", got)
	got, _ = seen(carol, map[string]any{"scope": "team"})
	expect("carol/team", got)

	dave := connectAuth(t, srv, tok["dave"], "")
	got, _ = seen(dave, map[string]any{})
	expect("dave/all (project member, no team)", got, "project")
	if _, res := seen(dave, map[string]any{"scope": "team"}); !res.IsError {
		t.Error("dave has no team but team scope succeeded")
	}

	// Read-only: bob can recall but cannot remember or forget, even in his team.
	if _, res := remember(bob, map[string]any{"text": "bob note"}); !res.IsError || !strings.Contains(text(res), "read-only") {
		t.Errorf("read-only remember: %s", text(res))
	}
	if _, res := call[ForgetOut](t, bob, "forget", map[string]any{"event_id": ids["team"], "scope": "team"}); !res.IsError ||
		!strings.Contains(text(res), "read-only") {
		t.Errorf("read-only forget: %s", text(res))
	}
	// A different team cannot forget core's note: its team scope is its own.
	if out, res := call[ForgetOut](t, carol, "forget", map[string]any{"event_id": ids["team"], "scope": "team"}); out.Deleted || (res.IsError && !strings.Contains(text(res), "NOT_FOUND")) {
		t.Errorf("carol forget in own team scope: %+v %s", out, text(res))
	}
	got, _ = seen(alice, map[string]any{"scope": "team"})
	expect("alice/team after carol's forget", got, "team")

	// The raw HTTP API enforces the same rule on the namespaces MCP writes.
	req, _ := http.NewRequest("POST", srv.URL+"/v1/search", strings.NewReader(`{"namespace":"agent/alice","top_k":1,"query_text":"kiwi","mode":"lexical"}`))
	req.Header.Set("Authorization", "Bearer "+tok["carol"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("raw cross-agent search: %d", resp.StatusCode)
	}
}

// TestAuthOffIgnoresTokens: without a token file, behaviour is unchanged —
// the header names the agent and an Authorization header is not required.
func TestAuthOffUnchanged(t *testing.T) {
	srv := setup(t, true)
	if got := rawMCP(t, srv.URL+PathPrefix, "", "alice"); got != 200 {
		t.Fatalf("auth off, header identity: %d", got)
	}
	if got := rawMCP(t, srv.URL+PathPrefix, "", ""); got != 400 {
		t.Fatalf("auth off, no agent: %d", got)
	}
	cs := connect(t, srv, "alice", false)
	st, res := call[StatsOut](t, cs, "memory_stats", map[string]any{})
	if res.IsError || st.Agent != "alice" || st.Team == nil || st.Team.Namespace != "team/team" {
		t.Fatalf("auth-off stats: %+v %s", st, text(res))
	}
	if _, res := call[RememberOut](t, cs, "remember", map[string]any{"text": "free project", "scope": "project", "project": "any"}); res.IsError {
		t.Fatalf("auth off: any project allowed: %s", text(res))
	}
}
