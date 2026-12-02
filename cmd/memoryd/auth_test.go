package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/config"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// selfSigned writes a loopback certificate/key pair and returns their paths
// plus a pool that trusts the certificate.
func selfSigned(t *testing.T, dir string) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "memoryd-test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return certPath, keyPath, pool
}

// TestAuthAndTLS runs memoryd with a token file and TLS and checks the
// per-agent, per-team and per-project boundaries over HTTPS and gRPC.
func TestAuthAndTLS(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, pool := selfSigned(t, dir)
	tokens := map[string]string{}
	var f auth.File
	for _, e := range []auth.Entry{
		{Agent: "alice", Team: "core", Projects: []string{"apollo"}},
		{Agent: "bob", Team: "core", ReadOnly: true},
		{Agent: "carol", Team: "other"},
		{Agent: "root", Admin: true},
	} {
		tok, err := auth.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		e.TokenSHA256 = auth.Hash(tok)
		tokens[e.Agent] = tok
		f.Tokens = append(f.Tokens, e)
	}
	authFile := filepath.Join(dir, "tokens.json")
	if err := auth.WriteFile(authFile, &f); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"MEMORY_DB_PATH": filepath.Join(dir, "d.db"), "MEMORY_HTTP_ADDR": "127.0.0.1:0", "MEMORY_GRPC_ADDR": "127.0.0.1:0",
		"MEMORY_EMBED_DIM": "4", "MEMORY_BACKEND": "cpu", "MEMORY_BACKUP_DIR": filepath.Join(dir, "bk"),
		"MEMORY_AUTH_FILE": authFile, "MEMORY_TLS_CERT": certPath, "MEMORY_TLS_KEY": keyPath,
	}
	if err := os.Mkdir(env["MEMORY_BACKUP_DIR"], 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan Listening, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)), ready) }()
	var l Listening
	select {
	case l = <-ready:
	case err := <-done:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for listeners")
	}
	defer func() {
		cancel()
		<-done
	}()

	tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}, Timeout: 10 * time.Second}
	base := "https://" + l.HTTP
	do := func(method, path, agent, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if agent != "" {
			req.Header.Set("Authorization", "Bearer "+tokens[agent])
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	appendBody := func(ns, id string) string {
		return `{"namespace":"` + ns + `","events":[{"event_id":"` + id + `","conversation_id":"c","role":"user","text":"hello","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":5,"token_count":1,"vector":[1,0,0,0]}]}]}`
	}
	searchBody := func(ns string) string {
		return `{"namespace":"` + ns + `","top_k":1,"vector":{"values":[1,0,0,0]}}`
	}

	// Plain HTTP to the TLS port fails; health stays open without a token.
	if resp, err := http.Get("http://" + l.HTTP + "/healthz"); err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("plaintext HTTP served on TLS listener")
		}
	}
	if c := do("GET", "/healthz", "", ""); c != 200 {
		t.Fatalf("healthz %d", c)
	}

	cases := []struct {
		name, method, path, agent, body string
		want                            int
	}{
		{"no token", "POST", "/v1/search", "", searchBody("agent/alice"), 401},
		{"own private write", "POST", "/v1/events", "alice", appendBody("agent/alice", "a1"), 200},
		{"team write", "POST", "/v1/events", "alice", appendBody("team/core", "t1"), 200},
		{"project write", "POST", "/v1/events", "alice", appendBody("project/apollo", "p1"), 200},
		{"own private read", "POST", "/v1/search", "alice", searchBody("agent/alice"), 200},
		{"other agent private read", "POST", "/v1/search", "bob", searchBody("agent/alice"), 403},
		{"other agent private write", "POST", "/v1/events", "carol", appendBody("agent/alice", "x"), 403},
		{"teammate reads team", "POST", "/v1/search", "bob", searchBody("team/core"), 200},
		{"other team read", "POST", "/v1/search", "carol", searchBody("team/core"), 403},
		{"unlisted project", "POST", "/v1/search", "bob", searchBody("project/apollo"), 403},
		{"read-only write", "POST", "/v1/events", "bob", appendBody("agent/bob", "b1"), 403},
		{"read-only delete", "DELETE", "/v1/events/t1?namespace=team/core", "bob", "", 403},
		{"stats needs token", "GET", "/v1/stats", "", "", 401},
	}
	for _, c := range cases {
		if got := do(c.method, c.path, c.agent, c.body); got != c.want {
			t.Errorf("%s: %s %s as %q = %d, want %d", c.name, c.method, c.path, c.agent, got, c.want)
		}
	}

	conn, err := grpc.NewClient(l.GRPC, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cl := pb.NewMemoryServiceClient(conn)
	as := func(agent string) context.Context {
		return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tokens[agent])
	}
	vec := &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}
	sr, err := cl.Search(as("alice"), &pb.SearchRequest{Namespace: "project/apollo", TopK: 1, Query: vec})
	if err != nil || len(sr.Hits) != 1 {
		t.Fatalf("grpc own project search: %v %v", sr, err)
	}
	codeOf := func(err error) codes.Code { return status.Code(err) }
	if _, err := cl.Search(context.Background(), &pb.SearchRequest{Namespace: "agent/alice", TopK: 1, Query: vec}); codeOf(err) != codes.Unauthenticated {
		t.Errorf("grpc no token: %v", err)
	}
	bad := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer mdb_bogus")
	if _, err := cl.Search(bad, &pb.SearchRequest{Namespace: "agent/alice", TopK: 1, Query: vec}); codeOf(err) != codes.Unauthenticated {
		t.Errorf("grpc bad token: %v", err)
	}
	if _, err := cl.Search(as("carol"), &pb.SearchRequest{Namespace: "agent/alice", TopK: 1, Query: vec}); codeOf(err) != codes.PermissionDenied {
		t.Errorf("grpc cross-agent: %v", err)
	}
	if _, err := cl.DeleteEvent(as("bob"), &pb.DeleteEventRequest{Namespace: "team/core", EventId: "t1"}); codeOf(err) != codes.PermissionDenied {
		t.Errorf("grpc read-only delete: %v", err)
	}
	if _, err := cl.Backup(as("alice"), &pb.BackupRequest{}); codeOf(err) != codes.PermissionDenied {
		t.Errorf("grpc non-admin backup: %v", err)
	}
	if br, err := cl.Backup(as("root"), &pb.BackupRequest{}); err != nil || br.FileName == "" {
		t.Errorf("grpc admin backup: %v %v", br, err)
	}
	// Database-wide stats: redacted for non-admins, full for admins.
	if st, err := cl.Stats(as("alice"), &pb.StatsRequest{}); err != nil || !st.Redacted || st.Events != 0 ||
		st.DbBytes != 0 || st.Backend == "" || st.ProfileId == "" {
		t.Errorf("non-admin stats: %v %v", st, err)
	}
	if st, err := cl.Stats(as("root"), &pb.StatsRequest{}); err != nil || st.Redacted || st.Events != 3 {
		t.Errorf("admin stats: %v %v", st, err)
	}
	// Health stays reachable without a token.
	if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Errorf("grpc health: %v", err)
	}
}
