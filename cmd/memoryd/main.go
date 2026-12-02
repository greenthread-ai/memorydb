// Command memoryd serves the memory engine over HTTP (gorilla/mux) and gRPC
// on loopback. Configuration comes from MEMORY_* environment variables; logs
// are structured events on stderr. SIGINT/SIGTERM stop admission, drain
// in-flight work and close the database.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/config"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/httpapi"
	"github.com/greenthread-ai/memorydb/internal/lockfile"
	"github.com/greenthread-ai/memorydb/internal/mcpapi"
	"github.com/greenthread-ai/memorydb/internal/rerank"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	for _, line := range cfg.SecurityNotice() {
		fmt.Fprintln(os.Stdout, line)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log, nil); err != nil {
		log.Error("memoryd exited", "err", err.Error())
		os.Exit(1)
	}
}

// Listening reports the bound addresses (used by tests with port 0).
type Listening struct{ HTTP, GRPC string }

func run(ctx context.Context, cfg *config.Config, log *slog.Logger, ready chan<- Listening) error {
	lock, err := lockfile.Acquire(cfg.DBPath)
	if err != nil {
		return err
	}
	defer lock.Release()

	emb, err := embed.New(cfg.Embed)
	if err != nil {
		return err
	}
	rr, err := rerank.New(cfg.Rerank)
	if err != nil {
		return err
	}
	if rr != nil {
		log.Info("reranker ready", "provider", rr.Name())
	}
	db, err := memory.Open(memory.Options{Path: cfg.DBPath, Backend: cfg.Backend,
		MaxNativeBytes: cfg.MaxNativeBytes, Profile: cfg.Profile(), AutoGPUMinRows: cfg.AutoGPUMinRows, BatchMax: cfg.BatchMax})
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	st, err := db.Stats()
	if err != nil {
		return err
	}
	log.Info("database open", "backend", st.Backend, "backend_reason", st.BackendReason,
		"device", st.BackendDevice, "profile", st.ProfileID, "events", st.Events, "vectors", st.Vectors,
		"native_budget", st.NativeBudget)

	var store *auth.Store
	if cfg.AuthFile != "" {
		if store, err = auth.Open(cfg.AuthFile); err != nil {
			return fmt.Errorf("auth file: %w", err)
		}
		log.Info("auth enabled", "file", cfg.AuthFile)
	}
	var tlsCfg *tls.Config
	if cfg.TLS() {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("tls: %w", err)
		}
		tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	svc := service.New(db, service.Options{Embedder: emb, Reranker: rr, RerankCandidates: cfg.RerankCandidates, Logger: log, MaxInFlight: cfg.MaxInFlight,
		MaxQueue: cfg.MaxQueue, BackupDir: cfg.BackupDir, AuthRequired: store != nil,
		QuotaMaxEvents: cfg.QuotaMaxEvents, QuotaBytesPerDay: cfg.QuotaBytesPerDay})

	httpOpts := httpapi.Options{MaxBodyBytes: cfg.MaxBodyBytes, RequestTimeout: cfg.RequestTimeout, Auth: store}
	if cfg.MCP {
		httpOpts.MCP = mcpapi.Handler(svc, mcpapi.Options{Team: cfg.MCPTeam, MaxBodyBytes: cfg.MaxBodyBytes, Logger: log})
		if emb == nil {
			log.Warn("MCP endpoint enabled without an embedding provider; remember/recall will fail until MEMORY_EMBED_PROVIDER is set")
		}
	}
	hl, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("http listen: %w", err)
	}
	gl, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		hl.Close()
		return fmt.Errorf("grpc listen: %w", err)
	}
	httpSrv := &http.Server{
		Handler:           httpapi.New(svc, httpOpts),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       cfg.RequestTimeout,
		WriteTimeout:      cfg.RequestTimeout + 5*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	interceptors := []grpc.UnaryServerInterceptor{
		func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			ctx, cancel := context.WithTimeout(ctx, cfg.RequestTimeout)
			defer cancel()
			return h(ctx, req)
		},
	}
	if store != nil {
		interceptors = append(interceptors, service.AuthInterceptor(store))
	}
	grpcOpts := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(int(cfg.MaxBodyBytes)),
		grpc.ConnectionTimeout(5 * time.Second),
		grpc.ChainUnaryInterceptor(interceptors...),
	}
	if tlsCfg != nil {
		grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(tlsCfg)))
		hl = tls.NewListener(hl, tlsCfg)
	}
	grpcSrv := grpc.NewServer(grpcOpts...)
	pb.RegisterMemoryServiceServer(grpcSrv, &service.GRPC{S: svc})
	hs := health.NewServer()
	healthpb.RegisterHealthServer(grpcSrv, hs)
	hs.SetServingStatus(pb.MemoryService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)

	go svc.RunSweeper(ctx, cfg.TTLSweepInterval)

	errc := make(chan error, 2)
	go func() {
		if err := httpSrv.Serve(hl); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("http: %w", err)
		}
	}()
	go func() {
		if err := grpcSrv.Serve(gl); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			errc <- fmt.Errorf("grpc: %w", err)
		}
	}()
	log.Info("listening", "http", hl.Addr().String(), "grpc", gl.Addr().String(), "mcp", cfg.MCP, "tls", tlsCfg != nil, "auth", store != nil)
	if ready != nil {
		ready <- Listening{HTTP: hl.Addr().String(), GRPC: gl.Addr().String()}
	}

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutdown requested; draining")
	case runErr = <-errc:
		log.Error("listener failed; shutting down", "err", runErr.Error())
	}

	// Stop admission first, then stop transports gracefully, then wait for
	// in-flight native calls before closing the database.
	hs.Shutdown()
	dctx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- svc.Drain(dctx) }()
	_ = httpSrv.Shutdown(dctx)
	gdone := make(chan struct{})
	go func() { grpcSrv.GracefulStop(); close(gdone) }()
	select {
	case <-gdone:
	case <-dctx.Done():
		grpcSrv.Stop()
	}
	if err := <-drained; err != nil {
		log.Warn("drain timed out; in-flight native calls finish before close", "err", err.Error())
	}
	log.Info("stopped")
	return runErr
}
