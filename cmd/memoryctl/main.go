// Command memoryctl is the local admin CLI. It opens the database directly
// (exclusive: it refuses to run while memoryd holds the database) and uses
// the same service layer as the daemon. Input is JSONL, output is JSON.
//
//	memoryctl ingest [-file F] [-batch N]     # JSONL memory.v1.EventRecord lines
//	memoryctl search -namespace NS (-vector JSON | -text T) [-conversation C] [-top-k K]
//	memoryctl delete -namespace NS -event-id ID
//	memoryctl stats
//	memoryctl backup -out PATH
//	memoryctl token add|list|revoke [-file F] ...   # manage MEMORY_AUTH_FILE (no DB access)
//
// Global: -db PATH overrides MEMORY_DB_PATH; other settings use MEMORY_* env.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/config"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/lockfile"
	"github.com/greenthread-ai/memorydb/internal/rerank"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

const usage = `usage: memoryctl [-db PATH] <ingest|search|delete|stats|backup|token> [flags]`

var marshal = protojson.MarshalOptions{UseProtoNames: true}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv config.Getenv) int {
	global := flag.NewFlagSet("memoryctl", flag.ContinueOnError)
	global.SetOutput(stderr)
	dbPath := global.String("db", "", "database path (default $MEMORY_DB_PATH or memory.db)")
	if err := global.Parse(args); err != nil {
		return 2
	}
	rest := global.Args()
	if len(rest) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if rest[0] == "token" {
		return tokenCmd(rest[1:], stdout, stderr, getenv)
	}
	cfg, err := config.LoadFrom(getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *dbPath != "" {
		cfg.DBPath = *dbPath
	}
	cmd, cargs := rest[0], rest[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var exec func(*service.Service) error
	switch cmd {
	case "ingest":
		file := fs.String("file", "-", "JSONL input file ('-' = stdin)")
		batch := fs.Int("batch", 1000, "events per atomic append batch")
		exec = func(s *service.Service) error { return ingest(ctx, s, *file, *batch, stdin, stdout) }
	case "search":
		ns := fs.String("namespace", "", "namespace (required)")
		conv := fs.String("conversation", "", "optional conversation filter")
		vec := fs.String("vector", "", "query vector as JSON array")
		text := fs.String("text", "", "query text (requires an embedding provider)")
		topK := fs.Uint("top-k", 10, "results (1..100)")
		exec = func(s *service.Service) error {
			req := &pb.SearchRequest{Namespace: *ns, TopK: uint32(*topK)}
			if *conv != "" {
				req.ConversationId = conv
			}
			switch {
			case *vec != "" && *text != "":
				return errors.New("set only one of -vector or -text")
			case *vec != "":
				var v []float32
				if err := json.Unmarshal([]byte(*vec), &v); err != nil {
					return fmt.Errorf("-vector: %w", err)
				}
				req.Query = &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: v}}
			case *text != "":
				req.Query = &pb.SearchRequest_Text{Text: *text}
			}
			resp, err := s.Search(ctx, req)
			if err != nil {
				return err
			}
			return emit(stdout, resp)
		}
	case "delete":
		ns := fs.String("namespace", "", "namespace (required)")
		id := fs.String("event-id", "", "event ID (required)")
		exec = func(s *service.Service) error {
			if _, err := s.DeleteEvent(ctx, &pb.DeleteEventRequest{Namespace: *ns, EventId: *id}); err != nil {
				return err
			}
			_, err := fmt.Fprintf(stdout, "{\"deleted\":true}\n")
			return err
		}
	case "stats":
		exec = func(s *service.Service) error {
			resp, err := s.Stats(ctx, &pb.StatsRequest{})
			if err != nil {
				return err
			}
			return emit(stdout, resp)
		}
	case "backup":
		out := fs.String("out", "", "destination file (must not exist)")
		exec = func(s *service.Service) error {
			if *out == "" {
				return errors.New("-out is required")
			}
			if err := s.BackupTo(*out); err != nil {
				return err
			}
			b, _ := json.Marshal(map[string]string{"backup": *out})
			_, err := fmt.Fprintf(stdout, "%s\n", b)
			return err
		}
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err := fs.Parse(cargs); err != nil {
		return 2
	}

	lock, err := lockfile.Acquire(cfg.DBPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer lock.Release()
	db, err := memory.Open(memory.Options{Path: cfg.DBPath, Backend: cfg.Backend,
		MaxNativeBytes: cfg.MaxNativeBytes, Profile: cfg.Profile(), AutoGPUMinRows: cfg.AutoGPUMinRows, BatchMax: cfg.BatchMax})
	if err != nil {
		fmt.Fprintln(stderr, "open database:", err)
		return 1
	}
	defer db.Close()
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	emb, err := embed.New(cfg.Embed)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	rr, err := rerank.New(cfg.Rerank)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	svc := service.New(db, service.Options{Embedder: emb, Reranker: rr, RerankCandidates: cfg.RerankCandidates, Logger: log, MaxInFlight: 1, MaxQueue: 0})
	if err := exec(svc); err != nil {
		writeErr(stderr, err)
		return 1
	}
	return 0
}

func emit(w io.Writer, m proto.Message) error {
	b, err := marshal.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

func writeErr(w io.Writer, err error) {
	err = service.Classify(err)
	var se *service.Error
	msg := err.Error()
	code := service.KindOf(err).String()
	if errors.As(err, &se) {
		msg = se.Msg
	}
	b, _ := json.Marshal(map[string]map[string]string{"error": {"code": code, "message": msg}})
	fmt.Fprintf(w, "%s\n", b)
}

// ingest reads EventRecord JSONL and appends consecutive records with the
// same namespace/profile in atomic batches.
func ingest(ctx context.Context, s *service.Service, file string, batch int, stdin io.Reader, stdout io.Writer) error {
	if batch < 1 || batch > service.MaxEventsPerAppend {
		return fmt.Errorf("-batch must be in 1..%d", service.MaxEventsPerAppend)
	}
	var r io.Reader = stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var (
		cur                  *pb.AppendRequest
		events, replayed, nb int
	)
	flush := func() error {
		if cur == nil || len(cur.Events) == 0 {
			return nil
		}
		resp, err := s.Append(ctx, cur)
		if err != nil {
			return fmt.Errorf("batch %d (%d events, first event_id %q): %w", nb+1, len(cur.Events), cur.Events[0].GetEventId(), err)
		}
		nb++
		events += len(resp.Results)
		for _, r := range resp.Results {
			if r.Replayed {
				replayed++
			}
		}
		cur = nil
		return nil
	}
	line := 0
	for sc.Scan() {
		line++
		txt := strings.TrimSpace(sc.Text())
		if txt == "" {
			continue
		}
		rec := &pb.EventRecord{}
		if err := protojson.Unmarshal([]byte(txt), rec); err != nil {
			return &service.Error{Kind: service.KindInvalid, Msg: fmt.Sprintf("line %d: invalid EventRecord JSON", line)}
		}
		if rec.Event == nil {
			return &service.Error{Kind: service.KindInvalid, Msg: fmt.Sprintf("line %d: event is required", line)}
		}
		if cur != nil && (cur.Namespace != rec.Namespace || cur.ProfileId != rec.ProfileId || len(cur.Events) >= batch) {
			if err := flush(); err != nil {
				return err
			}
		}
		if cur == nil {
			cur = &pb.AppendRequest{Namespace: rec.Namespace, ProfileId: rec.ProfileId}
		}
		cur.Events = append(cur.Events, rec.Event)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	b, _ := json.Marshal(map[string]int{"events": events, "replayed": replayed, "batches": nb})
	_, err := fmt.Fprintf(stdout, "%s\n", b)
	return err
}
