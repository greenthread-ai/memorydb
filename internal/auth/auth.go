// Package auth implements optional per-agent bearer tokens for memoryd.
//
// The token file (MEMORY_AUTH_FILE, JSON) stores only SHA-256 hashes of the
// tokens, never the tokens. Each entry binds a token to an agent identity:
// its private namespace agent/<agent>, its team namespace team/<team>, the
// project namespaces project/<p> it may use, and whether it is read-only or
// an admin (backups). memoryctl token add|list|revoke manages the file.
// The file is re-read when its modification time changes, so revocation
// takes effect without a restart.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Entry is one token in the file.
type Entry struct {
	TokenSHA256 string   `json:"token_sha256"`
	Agent       string   `json:"agent"`
	Team        string   `json:"team,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	ReadOnly    bool     `json:"read_only,omitempty"`
	Admin       bool     `json:"admin,omitempty"`
	Created     string   `json:"created,omitempty"`
	// Quotas (Phase 6); zero means the server default.
	MaxBytesPerDay int64 `json:"max_bytes_per_day,omitempty"`
	MaxEvents      int64 `json:"max_events,omitempty"`
}

// File is the on-disk format.
type File struct {
	Tokens []Entry `json:"tokens"`
}

// Identity is an authenticated agent.
type Identity struct {
	Agent    string
	Team     string
	Projects []string
	ReadOnly bool
	Admin    bool
	Entry    Entry
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidName reports whether s is a valid agent, team or project name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// PrivateNS, TeamNS and ProjectNS are the namespaces an identity may use.
func PrivateNS(agent string) string { return "agent/" + agent }
func TeamNS(team string) string     { return "team/" + team }
func ProjectNS(p string) string     { return "project/" + p }

// HasProject reports whether the identity may use project p.
func (id *Identity) HasProject(p string) bool {
	for _, q := range id.Projects {
		if q == p {
			return true
		}
	}
	return false
}

// CanAccess reports whether the identity may read namespace ns.
func (id *Identity) CanAccess(ns string) bool {
	switch {
	case ns == PrivateNS(id.Agent):
		return true
	case id.Team != "" && ns == TeamNS(id.Team):
		return true
	case strings.HasPrefix(ns, "project/"):
		return id.HasProject(strings.TrimPrefix(ns, "project/"))
	}
	return false
}

// Namespaces lists every namespace the identity may read, private first.
func (id *Identity) Namespaces() []string {
	out := []string{PrivateNS(id.Agent)}
	if id.Team != "" {
		out = append(out, TeamNS(id.Team))
	}
	for _, p := range id.Projects {
		out = append(out, ProjectNS(p))
	}
	return out
}

// Hash returns the hex SHA-256 of a token.
func Hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// NewToken returns a random token ("mdb_" + 64 hex characters).
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "mdb_" + hex.EncodeToString(b[:]), nil
}

// Validate checks a token file.
func (f *File) Validate() error {
	seen := map[string]bool{}
	for i, e := range f.Tokens {
		if len(e.TokenSHA256) != 64 {
			return fmt.Errorf("entry %d: token_sha256 must be 64 hex characters", i)
		}
		if _, err := hex.DecodeString(e.TokenSHA256); err != nil {
			return fmt.Errorf("entry %d: token_sha256 is not hex", i)
		}
		if seen[e.TokenSHA256] {
			return fmt.Errorf("entry %d: duplicate token", i)
		}
		seen[e.TokenSHA256] = true
		if !ValidName(e.Agent) {
			return fmt.Errorf("entry %d: invalid agent name %q", i, e.Agent)
		}
		if e.Team != "" && !ValidName(e.Team) {
			return fmt.Errorf("entry %d: invalid team name %q", i, e.Team)
		}
		for _, p := range e.Projects {
			if !ValidName(p) {
				return fmt.Errorf("entry %d: invalid project name %q", i, p)
			}
		}
		if e.MaxBytesPerDay < 0 || e.MaxEvents < 0 {
			return fmt.Errorf("entry %d: quotas must be >= 0", i)
		}
	}
	return nil
}

// ReadFile loads and validates a token file.
func ReadFile(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// WriteFile atomically writes a token file with mode 0600.
func WriteFile(path string, f *File) error {
	if err := f.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Store authenticates tokens against a file, reloading it when it changes.
type Store struct {
	path    string
	mu      sync.Mutex
	entries []Entry
	hashes  [][32]byte
	mtime   time.Time
	size    int64
}

// Open loads the token file.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.reload(true); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) reload(force bool) error {
	st, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	if !force && st.ModTime().Equal(s.mtime) && st.Size() == s.size {
		return nil
	}
	f, err := ReadFile(s.path)
	if err != nil {
		return err
	}
	hashes := make([][32]byte, len(f.Tokens))
	for i, e := range f.Tokens {
		b, _ := hex.DecodeString(e.TokenSHA256)
		copy(hashes[i][:], b)
	}
	s.entries, s.hashes, s.mtime, s.size = f.Tokens, hashes, st.ModTime(), st.Size()
	return nil
}

// ErrInvalidToken is returned for a missing or unknown token.
var ErrInvalidToken = errors.New("invalid or missing bearer token")

// Authenticate returns the identity for a bearer token. The comparison is
// constant time over every entry. If the file was modified it is re-read
// first; a broken file keeps the last good entries (and fails closed only
// if there were none).
func (s *Store) Authenticate(token string) (*Identity, error) {
	if token == "" {
		return nil, ErrInvalidToken
	}
	s.mu.Lock()
	_ = s.reload(false)
	entries, hashes := s.entries, s.hashes
	s.mu.Unlock()
	h := sha256.Sum256([]byte(token))
	match := -1
	for i := range hashes {
		if subtle.ConstantTimeCompare(h[:], hashes[i][:]) == 1 {
			match = i
		}
	}
	if match < 0 {
		return nil, ErrInvalidToken
	}
	e := entries[match]
	return &Identity{Agent: e.Agent, Team: e.Team, Projects: append([]string(nil), e.Projects...),
		ReadOnly: e.ReadOnly, Admin: e.Admin, Entry: e}, nil
}

// BearerToken extracts the token from an Authorization header value.
func BearerToken(h string) string {
	const p = "bearer "
	if len(h) > len(p) && strings.EqualFold(h[:len(p)], p) {
		return strings.TrimSpace(h[len(p):])
	}
	return ""
}

type ctxKey struct{}

// WithIdentity returns a context carrying id.
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext returns the identity, or nil when auth is off.
func FromContext(ctx context.Context) *Identity {
	id, _ := ctx.Value(ctxKey{}).(*Identity)
	return id
}
