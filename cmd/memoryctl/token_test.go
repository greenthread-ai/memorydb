package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/greenthread-ai/memorydb/internal/auth"
)

func TestTokenAddListRevoke(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tokens.json")
	env := map[string]string{"MEMORY_AUTH_FILE": file}

	if code, _, _ := ctl(t, env, "", "token", "add", "-agent", "bad name"); code == 0 {
		t.Fatal("invalid agent name accepted")
	}
	code, out, errs := ctl(t, env, "", "token", "add", "-agent", "alice", "-team", "core", "-projects", "apollo, zeus", "-read-only")
	if code != 0 {
		t.Fatalf("add: %d %s", code, errs)
	}
	var added struct{ Token, ID, Agent string }
	if err := json.Unmarshal([]byte(out), &added); err != nil || !strings.HasPrefix(added.Token, "mdb_") || added.Agent != "alice" {
		t.Fatalf("add output %q", out)
	}
	if code, _, errs := ctl(t, map[string]string{}, "", "token", "add", "-file", file, "-agent", "bob", "-admin"); code != 0 {
		t.Fatalf("add bob: %s", errs)
	}

	raw, _ := os.ReadFile(file)
	if strings.Contains(string(raw), added.Token) || !strings.Contains(string(raw), auth.Hash(added.Token)) {
		t.Fatal("token file must hold the hash, never the token")
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	store, err := auth.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Authenticate(added.Token)
	if err != nil || id.Agent != "alice" || id.Team != "core" || !id.ReadOnly || !id.HasProject("zeus") || id.Admin {
		t.Fatalf("identity %+v %v", id, err)
	}

	code, out, _ = ctl(t, env, "", "token", "list")
	if code != 0 || strings.Contains(out, added.Token) || strings.Contains(out, auth.Hash(added.Token)) ||
		!strings.Contains(out, `"id":"`+added.ID+`"`) || !strings.Contains(out, `"agent":"bob"`) {
		t.Fatalf("list: %s", out)
	}

	if code, _, _ := ctl(t, env, "", "token", "revoke", "-id", "abc"); code != 2 {
		t.Fatal("short id prefix accepted")
	}
	if code, out, errs := ctl(t, env, "", "token", "revoke", "-id", added.ID); code != 0 || !strings.Contains(out, `"revoked":1`) {
		t.Fatalf("revoke: %d %s %s", code, out, errs)
	}
	if _, err := store.Authenticate(added.Token); err == nil {
		t.Fatal("revoked token still authenticates")
	}
	if code, _, _ := ctl(t, env, "", "token", "revoke", "-agent", "alice"); code != 1 {
		t.Fatal("revoking a missing agent should fail")
	}
	if code, out, _ := ctl(t, env, "", "token", "revoke", "-agent", "bob"); code != 0 || !strings.Contains(out, `"revoked":1`) {
		t.Fatalf("revoke bob: %s", out)
	}
	if code, _, _ := ctl(t, map[string]string{}, "", "token", "list"); code != 2 {
		t.Fatal("missing file path should be a usage error")
	}
}
