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
	"github.com/greenthread-ai/memorydb/internal/auth"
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

	// Per-agent quota defaults (0 = unlimited); token entries override.
	QuotaMaxEvents   uint64
	QuotaBytesPerDay uint64
	// TTLSweepInterval is how often expired events are deleted in the
	// background (searches also delete them on demand).
	TTLSweepInterval time.Duration

	// AuthFile enables bearer-token auth (JSON token file, see internal/auth).
	AuthFile string
	// TLSCert/TLSKey enable TLS on both listeners.
	TLSCert string
	TLSKey  string
	// RequireSecure (MEMORY_REQUIRE_SECURE=1) rejects non-loopback listen
	// addresses unless AuthFile and TLS are configured. Off by default:
	// memoryd starts insecure and says so on stdout (SecurityNotice).
	RequireSecure bool
}

// TLS reports whether TLS is configured.
func (c *Config) TLS() bool { return c.TLSCert != "" && c.TLSKey != "" }

// SecurityNotice returns the lines memoryd prints to stdout at startup when
// it runs without authentication or TLS; nil when both are configured.
func (c *Config) SecurityNotice() []string {
	auth, tls := c.AuthFile != "", c.TLS()
	if auth && tls {
		return nil
	}
	var missing []string
	if !auth {
		missing = append(missing, "authentication (MEMORY_AUTH_FILE)")
	}
	if !tls {
		missing = append(missing, "TLS (MEMORY_TLS_CERT/MEMORY_TLS_KEY)")
	}
	lines := []string{"memoryd: INSECURE: running without " + strings.Join(missing, " and ") + "."}
	var exposed []string
	for _, a := range []string{c.HTTPAddr, c.GRPCAddr} {
		if CheckLoopback(a) != nil {
			exposed = append(exposed, a)
		}
	}
	if len(exposed) > 0 {
		var risks []string
		if !auth {
			risks = append(risks, "anyone who can reach it can read and write every memory")
		}
		if !tls {
			risks = append(risks, "traffic (including any tokens) is unencrypted")
		}
		lines = append(lines, "memoryd: WARNING: listening beyond loopback on "+strings.Join(exposed, ", ")+
			": "+strings.Join(risks, "; ")+".")
	} else {
		lines = append(lines, "memoryd: listening on loopback only; fine for local use.")
	}
	lines = append(lines, "memoryd: auth and TLS are essential for distributed or production deployments; see README \"Securing MemoryDB\".")
	return lines
}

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
	switch v := str("MEMORY_REQUIRE_SECURE", ""); v {
	case "", "0", "false":
	case "1", "true":
		c.RequireSecure = true
	default:
		errs = append(errs, "MEMORY_REQUIRE_SECURE: want 1|true|0|false, got "+strconv.Quote(v))
	}
	secure := c.AuthFile != "" && c.TLS()
	for _, kv := range [][2]string{{"MEMORY_HTTP_ADDR", c.HTTPAddr}, {"MEMORY_GRPC_ADDR", c.GRPCAddr}} {
		if !isAddrSyntaxOK(kv[1]) {
			errs = append(errs, kv[0]+": invalid listen address "+strconv.Quote(kv[1]))
		} else if err := CheckLoopback(kv[1]); err != nil && c.RequireSecure && !secure {
			errs = append(errs, kv[0]+": "+err.Error()+" (MEMORY_REQUIRE_SECURE: non-loopback requires MEMORY_AUTH_FILE and MEMORY_TLS_CERT/KEY)")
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
	if !auth.ValidName(c.MCPTeam) {
		errs = append(errs, "MEMORY_MCP_TEAM: want 1-64 of A-Z a-z 0-9 . _ - (team namespace is team/<name>)")
	}
	c.MaxBodyBytes = int64(u64("MEMORY_MAX_BODY_BYTES", DefaultMaxBodyBytes))
	c.RequestTimeout = dur("MEMORY_REQUEST_TIMEOUT", DefaultRequestTimeout)
	c.QuotaMaxEvents = u64("MEMORY_QUOTA_MAX_EVENTS", 0)
	c.QuotaBytesPerDay = u64("MEMORY_QUOTA_BYTES_PER_DAY", 0)
	c.TTLSweepInterval = dur("MEMORY_TTL_SWEEP_INTERVAL", time.Minute)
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

// CheckLoopback reports whether addr is a loopback listen address. LoadFrom
// enforces it only with MEMORY_REQUIRE_SECURE and without auth+TLS.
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
		return fmt.Errorf("address %q is not loopback (127.0.0.1, ::1 or localhost)", addr)
	}
	return nil
}
