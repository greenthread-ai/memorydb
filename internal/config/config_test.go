package config

import (
	"strings"
	"testing"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
)

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := LoadFrom(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.DBPath != DefaultDBPath || c.Backend != memory.BackendAuto || c.HTTPAddr != DefaultHTTPAddr ||
		c.GRPCAddr != DefaultGRPCAddr || c.MaxNativeBytes != DefaultMaxNativeBytes || c.Embed.Provider != "none" {
		t.Fatalf("bad defaults %+v", c)
	}
	if c.Profile() != nil {
		t.Fatal("no profile expected without MEMORY_EMBED_DIM")
	}
}

func TestLoopbackOnly(t *testing.T) {
	for _, a := range []string{"127.0.0.1:1", "[::1]:80", "localhost:9090", "127.0.0.1:0"} {
		if err := CheckLoopback(a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"0.0.0.0:8080", ":8080", "10.0.0.1:80", "[::]:80", "example.com:80", "127.0.0.1"} {
		if err := CheckLoopback(a); err == nil {
			t.Errorf("%s: expected rejection", a)
		}
	}
	if _, err := LoadFrom(env(map[string]string{"MEMORY_HTTP_ADDR": "0.0.0.0:8080", "MEMORY_REQUIRE_SECURE": "1"})); err == nil ||
		!strings.Contains(err.Error(), "non-loopback") {
		t.Fatalf("want non-loopback rejection under MEMORY_REQUIRE_SECURE, got %v", err)
	}
}

// Insecure is the default: non-loopback listeners start without auth or TLS
// and the startup notice says so.
func TestInsecureByDefault(t *testing.T) {
	c, err := LoadFrom(env(map[string]string{"MEMORY_HTTP_ADDR": "0.0.0.0:8080"}))
	if err != nil {
		t.Fatalf("non-loopback should be allowed by default: %v", err)
	}
	n := strings.Join(c.SecurityNotice(), "\n")
	for _, want := range []string{"INSECURE", "authentication", "TLS", "beyond loopback on 0.0.0.0:8080",
		"read and write every memory", "unencrypted", "production"} {
		if !strings.Contains(n, want) {
			t.Errorf("notice lacks %q:\n%s", want, n)
		}
	}
	c, _ = LoadFrom(env(nil))
	n = strings.Join(c.SecurityNotice(), "\n")
	if !strings.Contains(n, "INSECURE") || !strings.Contains(n, "loopback only") || strings.Contains(n, "WARNING") {
		t.Errorf("loopback notice:\n%s", n)
	}
	c, _ = LoadFrom(env(map[string]string{"MEMORY_HTTP_ADDR": "0.0.0.0:8080", "MEMORY_AUTH_FILE": "/x/t.json"}))
	n = strings.Join(c.SecurityNotice(), "\n")
	if strings.Contains(n, "authentication") || strings.Contains(n, "every memory") || !strings.Contains(n, "unencrypted") {
		t.Errorf("auth without TLS notice:\n%s", n)
	}
	c, _ = LoadFrom(env(map[string]string{"MEMORY_AUTH_FILE": "/x/t.json", "MEMORY_TLS_CERT": "/c", "MEMORY_TLS_KEY": "/k"}))
	if c.SecurityNotice() != nil {
		t.Errorf("secure config should print no notice: %v", c.SecurityNotice())
	}
	if _, err := LoadFrom(env(map[string]string{"MEMORY_REQUIRE_SECURE": "maybe"})); err == nil {
		t.Error("bad MEMORY_REQUIRE_SECURE accepted")
	}
}

func TestRequireSecureNeedsAuthAndTLS(t *testing.T) {
	full := map[string]string{"MEMORY_HTTP_ADDR": "0.0.0.0:8443", "MEMORY_GRPC_ADDR": "[::]:8444", "MEMORY_REQUIRE_SECURE": "true",
		"MEMORY_AUTH_FILE": "/x/tokens.json", "MEMORY_TLS_CERT": "/x/c.pem", "MEMORY_TLS_KEY": "/x/k.pem"}
	c, err := LoadFrom(env(full))
	if err != nil {
		t.Fatalf("auth+TLS should allow non-loopback: %v", err)
	}
	if !c.TLS() || c.AuthFile != "/x/tokens.json" {
		t.Fatalf("cfg %+v", c)
	}
	for _, drop := range []string{"MEMORY_AUTH_FILE", "MEMORY_TLS_CERT", "MEMORY_TLS_KEY"} {
		m := map[string]string{}
		for k, v := range full {
			if k != drop {
				m[k] = v
			}
		}
		if _, err := LoadFrom(env(m)); err == nil {
			t.Errorf("without %s: expected rejection", drop)
		}
	}
	// Loopback with only one half of the TLS pair is invalid.
	if _, err := LoadFrom(env(map[string]string{"MEMORY_TLS_CERT": "/x/c.pem"})); err == nil {
		t.Error("cert without key accepted")
	}
	// Malformed addresses stay rejected even when secure.
	bad := map[string]string{}
	for k, v := range full {
		bad[k] = v
	}
	bad["MEMORY_HTTP_ADDR"] = "0.0.0.0"
	if _, err := LoadFrom(env(bad)); err == nil {
		t.Error("malformed address accepted")
	}
}

func TestInvalid(t *testing.T) {
	bad := []map[string]string{
		{"MEMORY_BACKEND": "cuda"},
		{"MEMORY_MAX_NATIVE_BYTES": "lots"},
		{"MEMORY_LOG_LEVEL": "loud"},
		{"MEMORY_EMBED_PROVIDER": "llamacpp"},
		{"MEMORY_EMBED_PROVIDER": "openai"},
		{"MEMORY_EMBED_PROVIDER": "ollama"},
		{"MEMORY_MAX_INFLIGHT": "0"},
		{"MEMORY_REQUEST_TIMEOUT": "-1s"},
		{"MEMORY_EMBED_DIM": "5000"},
	}
	for _, m := range bad {
		if _, err := LoadFrom(env(m)); err == nil {
			t.Errorf("%v: expected error", m)
		}
	}
}

func TestProfile(t *testing.T) {
	c, err := LoadFrom(env(map[string]string{"MEMORY_EMBED_DIM": "384"}))
	if err != nil {
		t.Fatal(err)
	}
	p := c.Profile()
	if p == nil || p.Dim != 384 || p.Provider != "precomputed" || p.ID != "precomputed/external@unspecified/d384" {
		t.Fatalf("bad profile %+v", p)
	}
	c, err = LoadFrom(env(map[string]string{"MEMORY_EMBED_PROVIDER": "llamacpp", "MEMORY_EMBED_URL": "http://127.0.0.1:8092",
		"MEMORY_EMBED_MODEL": "nomic", "MEMORY_EMBED_DIM": "768", "MEMORY_EMBED_REVISION": "sha256:ab", "MEMORY_PROFILE_ID": "nomic-v1.5"}))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Profile(); p.ID != "nomic-v1.5" || p.Model != "nomic" || p.Revision != "sha256:ab" {
		t.Fatalf("bad profile %+v", p)
	}
}

func TestOllamaProfileTokenizer(t *testing.T) {
	c, err := LoadFrom(env(map[string]string{"MEMORY_EMBED_PROVIDER": "ollama", "MEMORY_EMBED_URL": "http://127.0.0.1:11434",
		"MEMORY_EMBED_MODEL": "nomic-embed-text", "MEMORY_EMBED_DIM": "768", "MEMORY_EMBED_REVISION": "sha256:ab"}))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Profile(); p.Provider != "ollama" || !strings.HasPrefix(p.Tokenizer, "wordpiece-go:nomic-bert@sha256:") {
		t.Fatalf("profile %+v", p)
	}
}

func TestRerankConfig(t *testing.T) {
	c, err := LoadFrom(env(nil))
	if err != nil || c.Rerank.Provider != "none" || c.RerankCandidates != 30 {
		t.Fatalf("defaults: %+v %v", c.Rerank, err)
	}
	c, err = LoadFrom(env(map[string]string{"MEMORY_RERANK_PROVIDER": "llamacpp", "MEMORY_RERANK_URL": "http://127.0.0.1:8095",
		"MEMORY_RERANK_MODEL": "bge-reranker-v2-m3", "MEMORY_RERANK_REVISION": "sha256:ab", "MEMORY_RERANK_CANDIDATES": "50"}))
	if err != nil || c.Rerank.URL != "http://127.0.0.1:8095" || c.RerankCandidates != 50 {
		t.Fatalf("llamacpp: %+v %v", c.Rerank, err)
	}
	for _, bad := range []map[string]string{
		{"MEMORY_RERANK_PROVIDER": "llamacpp"},
		{"MEMORY_RERANK_PROVIDER": "cohere"},
		{"MEMORY_RERANK_CANDIDATES": "0"},
		{"MEMORY_RERANK_CANDIDATES": "101"},
	} {
		if _, err := LoadFrom(env(bad)); err == nil {
			t.Errorf("%v: expected error", bad)
		}
	}
}
