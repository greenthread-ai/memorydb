// Package config loads memoryd/memoryctl configuration from the environment
// (Twelve-Factor). Every variable has a documented default; see README.
package config

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/embed/wordpiece"
	"github.com/greenthread-ai/memorydb/internal/rerank"
)

// Config is the complete runtime configuration.
type Config struct {
	DBPath         string
	Backend        memory.Backend
	BackendName    string
	HTTPAddr       string
	GRPCAddr       string
	MaxNativeBytes uint64
	AutoGPUMinRows uint64
	BatchMax       uint32
	MCP            bool
	MCPTeam        string
	LogLevel       slog.Level
	BackupDir      string

	MaxBodyBytes   int64
	RequestTimeout time.Duration
	MaxInFlight    int
	MaxQueue       int
	DrainTimeout   time.Duration

	Embed embed.Config

	Rerank           rerank.Config
	RerankCandidates int

	// AuthFile enables bearer-token auth (JSON token file, see internal/auth).
	AuthFile string
	// TLSCert/TLSKey enable TLS on both listeners. Non-loopback listen
	// addresses are accepted only with AuthFile and TLS configured.
	TLSCert string
	TLSKey  string
}

// TLS reports whether TLS is configured.
func (c *Config) TLS() bool { return c.TLSCert != "" && c.TLSKey != "" }

// isAddrSyntaxOK reports whether addr is a well-formed host:port.
func isAddrSyntaxOK(addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err == nil
}

// Defaults (documented in README).
const (
	DefaultDBPath         = "memory.db"
	DefaultBackend        = "auto"
	DefaultHTTPAddr       = "127.0.0.1:7700"
	DefaultGRPCAddr       = "127.0.0.1:7701"
	DefaultMaxNativeBytes = 2 << 30
	DefaultMaxBodyBytes   = 8 << 20
	DefaultRequestTimeout = 30 * time.Second
	DefaultMaxInFlight    = 4
	DefaultMaxQueue       = 64
	DefaultDrainTimeout   = 15 * time.Second
	DefaultEmbedBatch     = 32
	DefaultEmbedTimeout   = 60 * time.Second
)

// Getenv abstracts os.Getenv for tests.
type Getenv func(string) string

// Load reads configuration from the process environment.
func Load() (*Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom reads configuration using get.
func LoadFrom(get Getenv) (*Config, error) {
	c := &Config{}
	var errs []string
	str := func(k, def string) string {
		if v := strings.TrimSpace(get(k)); v != "" {
			return v
		}
		return def
	}
	u64 := func(k string, def uint64) uint64 {
		v := strings.TrimSpace(get(k))
		if v == "" {
			return def
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", k, err))
		}
		return n
	}
	posInt := func(k string, def int) int {
		n := u64(k, uint64(def))
		if n == 0 || n > 1<<20 {
			errs = append(errs, fmt.Sprintf("%s: must be in 1..%d", k, 1<<20))
			return def
		}
		return int(n)
	}
	dur := func(k string, def time.Duration) time.Duration {
		v := strings.TrimSpace(get(k))
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Sprintf("%s: want a positive duration like 30s", k))
			return def
		}
		return d
	}

	c.DBPath = str("MEMORY_DB_PATH", DefaultDBPath)
	c.BackendName = str("MEMORY_BACKEND", DefaultBackend)
	b, err := memory.ParseBackend(c.BackendName)
	if err != nil {
		errs = append(errs, "MEMORY_BACKEND: "+err.Error())
	}
	c.Backend = b
	c.HTTPAddr = str("MEMORY_HTTP_ADDR", DefaultHTTPAddr)
	c.GRPCAddr = str("MEMORY_GRPC_ADDR", DefaultGRPCAddr)
	c.AuthFile = str("MEMORY_AUTH_FILE", "")
	c.TLSCert = str("MEMORY_TLS_CERT", "")
	c.TLSKey = str("MEMORY_TLS_KEY", "")
	if (c.TLSCert == "") != (c.TLSKey == "") {
		errs = append(errs, "MEMORY_TLS_CERT and MEMORY_TLS_KEY must be set together")
	}
	secure := c.AuthFile != "" && c.TLS()
	for _, kv := range [][2]string{{"MEMORY_HTTP_ADDR", c.HTTPAddr}, {"MEMORY_GRPC_ADDR", c.GRPCAddr}} {
		if err := CheckLoopback(kv[1]); err != nil {
			if !secure || !isAddrSyntaxOK(kv[1]) {
				errs = append(errs, kv[0]+": "+err.Error()+" (non-loopback requires MEMORY_AUTH_FILE and MEMORY_TLS_CERT/KEY)")
			}
		}
	}
	c.MaxNativeBytes = u64("MEMORY_MAX_NATIVE_BYTES", DefaultMaxNativeBytes)
	if c.MaxNativeBytes == 0 {
		errs = append(errs, "MEMORY_MAX_NATIVE_BYTES: must be > 0")
	}
	c.AutoGPUMinRows = u64("MEMORY_AUTO_GPU_MIN_ROWS", 0)
	if bm := u64("MEMORY_BATCH_MAX", 0); bm > 16 {
		errs = append(errs, "MEMORY_BATCH_MAX: must be 0 (default 16) .. 16; 1 disables batching")
	} else {
		c.BatchMax = uint32(bm)
	}
	switch lv := strings.ToLower(str("MEMORY_LOG_LEVEL", "info")); lv {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "info":
		c.LogLevel = slog.LevelInfo
	case "warn", "warning":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		errs = append(errs, "MEMORY_LOG_LEVEL: want debug|info|warn|error")
	}
	c.BackupDir = str("MEMORY_BACKUP_DIR", "")
	switch strings.ToLower(str("MEMORY_MCP", "on")) {
	case "on", "true", "1":
		c.MCP = true
	case "off", "false", "0":
		c.MCP = false
	default:
		errs = append(errs, "MEMORY_MCP: want on|off")
	}
	c.MCPTeam = str("MEMORY_MCP_TEAM", "team")
	if len(c.MCPTeam) > memory.MaxIDBytes {
		errs = append(errs, "MEMORY_MCP_TEAM: too long")
	}
	c.MaxBodyBytes = int64(u64("MEMORY_MAX_BODY_BYTES", DefaultMaxBodyBytes))
	c.RequestTimeout = dur("MEMORY_REQUEST_TIMEOUT", DefaultRequestTimeout)
	c.MaxInFlight = posInt("MEMORY_MAX_INFLIGHT", DefaultMaxInFlight)
	c.MaxQueue = posInt("MEMORY_MAX_QUEUE", DefaultMaxQueue)
	c.DrainTimeout = dur("MEMORY_DRAIN_TIMEOUT", DefaultDrainTimeout)

	e := &c.Embed
	e.Provider = strings.ToLower(str("MEMORY_EMBED_PROVIDER", "none"))
	e.URL = str("MEMORY_EMBED_URL", "")
	e.Model = str("MEMORY_EMBED_MODEL", "")
	e.Dim = uint32(u64("MEMORY_EMBED_DIM", 0))
	e.Revision = str("MEMORY_EMBED_REVISION", "")
	e.ProfileID = str("MEMORY_PROFILE_ID", "")
	e.BatchSize = posInt("MEMORY_EMBED_BATCH", DefaultEmbedBatch)
	e.Timeout = dur("MEMORY_EMBED_TIMEOUT", DefaultEmbedTimeout)
	rr := &c.Rerank
	rr.Provider = strings.ToLower(str("MEMORY_RERANK_PROVIDER", "none"))
	rr.URL = str("MEMORY_RERANK_URL", "")
	rr.Model = str("MEMORY_RERANK_MODEL", "")
	rr.Revision = str("MEMORY_RERANK_REVISION", "")
	rr.Timeout = e.Timeout
	switch rr.Provider {
	case "none":
	case "llamacpp":
		if rr.URL == "" || rr.Model == "" || rr.Revision == "" {
			errs = append(errs, "MEMORY_RERANK_PROVIDER=llamacpp requires MEMORY_RERANK_URL, MEMORY_RERANK_MODEL and MEMORY_RERANK_REVISION")
		}
	default:
		errs = append(errs, "MEMORY_RERANK_PROVIDER: want none|llamacpp")
	}
	if rc := u64("MEMORY_RERANK_CANDIDATES", 30); rc < 1 || rc > 100 {
		errs = append(errs, "MEMORY_RERANK_CANDIDATES: must be in 1..100")
	} else {
		c.RerankCandidates = int(rc)
	}
	switch e.Provider {
	case "none":
	case "llamacpp", "ollama":
		if e.URL == "" || e.Model == "" || e.Dim == 0 || e.Revision == "" {
			errs = append(errs, "MEMORY_EMBED_PROVIDER="+e.Provider+
				" requires MEMORY_EMBED_URL, MEMORY_EMBED_MODEL, MEMORY_EMBED_DIM and MEMORY_EMBED_REVISION")
		}
	default:
		errs = append(errs, "MEMORY_EMBED_PROVIDER: want none|llamacpp|ollama")
	}
	if e.Dim > uint32(memory.MaxDim) {
		errs = append(errs, fmt.Sprintf("MEMORY_EMBED_DIM: must be <= %d", memory.MaxDim))
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration:\n  %s", strings.Join(errs, "\n  "))
	}
	return c, nil
}

// Profile returns the embedding profile implied by the configuration, or
// nil when MEMORY_EMBED_DIM is unset (use the profile stored in the DB).
// With provider "none" the profile describes precomputed vectors.
func (c *Config) Profile() *memory.Profile {
	e := c.Embed
	if e.Dim == 0 {
		return nil
	}
	provider, model, rev := e.Provider, e.Model, e.Revision
	if provider == "none" {
		provider = "precomputed"
		if model == "" {
			model = "external"
		}
		if rev == "" {
			rev = "unspecified"
		}
	}
	id := e.ProfileID
	if id == "" {
		id = fmt.Sprintf("%s/%s@%s/d%d", provider, model, rev, e.Dim)
	}
	return &memory.Profile{
		ID: id, Dim: e.Dim, Provider: provider, Model: model, Revision: rev,
		Tokenizer: tokenizerName(e), Normalization: "l2-fp32",
	}
}

func tokenizerName(e embed.Config) string {
	if e.Provider == "none" {
		return "external"
	}
	if e.Provider == "ollama" {
		// Must equal embed.Ollama.Tokenizer(): the pinned Go tokenizer and its vocabulary.
		return "wordpiece-go:nomic-bert@sha256:" + wordpiece.NomicBERT().VocabSHA256()
	}
	return e.Provider + "-tokenize:" + e.Model + "@" + e.Revision
}

// CheckLoopback rejects listen addresses that are not loopback. LoadFrom
// waives it only when auth and TLS are both configured.
func CheckLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %v", addr, err)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("invalid port in %q", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("non-loopback address %q rejected in V0 (bind 127.0.0.1 or ::1)", addr)
	}
	return nil
}
