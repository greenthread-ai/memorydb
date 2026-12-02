package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/config"
)

const tokenUsage = `usage: memoryctl token <add|list|revoke> [-file PATH] [flags]
  add    -agent A [-team T] [-projects p1,p2] [-read-only] [-admin]   prints the new token once
  list                                                                 entries (hash prefix as id, never tokens)
  revoke (-id HASH_PREFIX | -agent A)`

// tokenCmd manages the auth token file. It does not open the database, so it
// works while memoryd is running (memoryd reloads the file on change).
func tokenCmd(args []string, stdout, stderr io.Writer, getenv config.Getenv) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, tokenUsage)
		return 2
	}
	sub, rest := args[0], args[1:]
	fset := flag.NewFlagSet("token "+sub, flag.ContinueOnError)
	fset.SetOutput(stderr)
	file := fset.String("file", getenv("MEMORY_AUTH_FILE"), "token file (default $MEMORY_AUTH_FILE)")
	agent := fset.String("agent", "", "agent name")
	team := fset.String("team", "", "team name (add)")
	projects := fset.String("projects", "", "comma-separated project names (add)")
	readOnly := fset.Bool("read-only", false, "agent may only read (add)")
	admin := fset.Bool("admin", false, "agent may run backups (add)")
	id := fset.String("id", "", "token hash prefix, at least 8 hex characters (revoke)")
	if err := fset.Parse(rest); err != nil {
		return 2
	}
	if *file == "" {
		fmt.Fprintln(stderr, "token file required: set -file or MEMORY_AUTH_FILE")
		return 2
	}
	f, err := auth.ReadFile(*file)
	if errors.Is(err, fs.ErrNotExist) && sub == "add" {
		f, err = &auth.File{}, nil
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	out := func(v any) int {
		b, _ := json.Marshal(v)
		fmt.Fprintf(stdout, "%s\n", b)
		return 0
	}
	switch sub {
	case "add":
		e := auth.Entry{Agent: *agent, Team: *team, ReadOnly: *readOnly, Admin: *admin,
			Created: time.Now().UTC().Format(time.RFC3339)}
		if *projects != "" {
			for _, p := range strings.Split(*projects, ",") {
				e.Projects = append(e.Projects, strings.TrimSpace(p))
			}
		}
		tok, err := auth.NewToken()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		e.TokenSHA256 = auth.Hash(tok)
		f.Tokens = append(f.Tokens, e)
		if err := auth.WriteFile(*file, f); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return out(map[string]any{"token": tok, "id": e.TokenSHA256[:12], "agent": e.Agent,
			"note": "store this token now; it is not shown again"})
	case "list":
		type row struct {
			ID       string   `json:"id"`
			Agent    string   `json:"agent"`
			Team     string   `json:"team,omitempty"`
			Projects []string `json:"projects,omitempty"`
			ReadOnly bool     `json:"read_only,omitempty"`
			Admin    bool     `json:"admin,omitempty"`
			Created  string   `json:"created,omitempty"`
		}
		rows := []row{}
		for _, e := range f.Tokens {
			rows = append(rows, row{e.TokenSHA256[:12], e.Agent, e.Team, e.Projects, e.ReadOnly, e.Admin, e.Created})
		}
		return out(map[string]any{"tokens": rows})
	case "revoke":
		if (*id == "") == (*agent == "") {
			fmt.Fprintln(stderr, "revoke: set exactly one of -id or -agent")
			return 2
		}
		if *id != "" && len(*id) < 8 {
			fmt.Fprintln(stderr, "revoke: -id needs at least 8 hex characters")
			return 2
		}
		kept := f.Tokens[:0:0]
		n := 0
		for _, e := range f.Tokens {
			if (*id != "" && strings.HasPrefix(e.TokenSHA256, strings.ToLower(*id))) || (*agent != "" && e.Agent == *agent) {
				n++
				continue
			}
			kept = append(kept, e)
		}
		if n == 0 {
			fmt.Fprintln(stderr, "revoke: no matching token")
			return 1
		}
		if *id != "" && n > 1 {
			fmt.Fprintln(stderr, "revoke: -id prefix is ambiguous; give more characters")
			return 1
		}
		f.Tokens = kept
		if err := auth.WriteFile(*file, f); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return out(map[string]int{"revoked": n})
	}
	fmt.Fprintln(stderr, tokenUsage)
	return 2
}
