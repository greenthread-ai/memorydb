package auth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	alice, _ := NewToken()
	bob, _ := NewToken()
	if !strings.HasPrefix(alice, "mdb_") || len(alice) != 68 || alice == bob {
		t.Fatalf("token format %q", alice)
	}
	f := &File{Tokens: []Entry{
		{TokenSHA256: Hash(alice), Agent: "alice", Team: "core", Projects: []string{"apollo"}},
		{TokenSHA256: Hash(bob), Agent: "bob", Team: "core", ReadOnly: true},
	}}
	if err := WriteFile(path, f); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v", st.Mode())
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), alice) {
		t.Fatal("token stored in plain text")
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(alice)
	if err != nil || id.Agent != "alice" || id.Team != "core" || !id.HasProject("apollo") || id.ReadOnly {
		t.Fatalf("alice %+v %v", id, err)
	}
	for ns, ok := range map[string]bool{"agent/alice": true, "team/core": true, "project/apollo": true,
		"agent/bob": false, "team/other": false, "project/zeus": false, "team": false, "default": false} {
		if id.CanAccess(ns) != ok {
			t.Errorf("alice CanAccess(%s) = %v", ns, !ok)
		}
	}
	if got := id.Namespaces(); len(got) != 3 || got[0] != "agent/alice" {
		t.Fatalf("namespaces %v", got)
	}
	if b, err := s.Authenticate(bob); err != nil || !b.ReadOnly {
		t.Fatalf("bob %+v %v", b, err)
	}
	for _, bad := range []string{"", "mdb_nope", alice + "x", strings.ToUpper(alice)} {
		if _, err := s.Authenticate(bad); err != ErrInvalidToken {
			t.Errorf("%q accepted", bad)
		}
	}
	// Revocation is picked up without a restart (mtime/size change).
	f.Tokens = f.Tokens[1:]
	time.Sleep(10 * time.Millisecond)
	if err := WriteFile(path, f); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(alice); err != ErrInvalidToken {
		t.Fatal("revoked token still accepted")
	}
	// A broken file keeps the last good entries.
	os.WriteFile(path, []byte("{broken"), 0o600)
	if _, err := s.Authenticate(bob); err != nil {
		t.Fatalf("last good entries lost: %v", err)
	}
	// Validation.
	for _, bad := range []File{
		{Tokens: []Entry{{TokenSHA256: "abc", Agent: "a"}}},
		{Tokens: []Entry{{TokenSHA256: Hash("x"), Agent: "bad name"}}},
		{Tokens: []Entry{{TokenSHA256: Hash("x"), Agent: "a"}, {TokenSHA256: Hash("x"), Agent: "b"}}},
		{Tokens: []Entry{{TokenSHA256: Hash("x"), Agent: "a", Projects: []string{"a/b"}}}},
		{Tokens: []Entry{{TokenSHA256: Hash("x"), Agent: "a", MaxEvents: -1}}},
	} {
		if bad.Validate() == nil {
			t.Errorf("invalid file accepted: %+v", bad)
		}
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing file accepted")
	}
	if BearerToken("Bearer abc ") != "abc" || BearerToken("bearer x") != "x" || BearerToken("Basic x") != "" {
		t.Fatal("BearerToken")
	}
	ctx := WithIdentity(context.Background(), id)
	if FromContext(ctx) != id || FromContext(context.Background()) != nil {
		t.Fatal("context")
	}
}
