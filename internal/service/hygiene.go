package service

import (
	"context"
	"math"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/auth"
)

// MaxTTLSeconds bounds ttl_seconds (100 years).
const MaxTTLSeconds = 100 * 365 * 24 * 3600

type writerKey struct{}

// WithWriter names the agent writing on behalf of an unauthenticated caller
// (MCP with auth off) so per-agent quotas apply. With auth on the token's
// agent is the writer and this value is ignored.
func WithWriter(ctx context.Context, agent string) context.Context {
	return context.WithValue(ctx, writerKey{}, agent)
}

// appendOptions resolves the writer and its quotas: the token's agent with
// the token entry's non-zero limits, else the service defaults. Without a
// known writer (raw API with auth off) no quota applies.
func (s *Service) appendOptions(ctx context.Context, nowMs int64, dedupe bool) memory.AppendOptions {
	o := memory.AppendOptions{NowMs: nowMs, Dedupe: dedupe}
	var entry auth.Entry
	if id := auth.FromContext(ctx); s.authReq && id != nil {
		o.Writer, entry = id.Agent, id.Entry
	} else if w, _ := ctx.Value(writerKey{}).(string); w != "" {
		o.Writer = w
	}
	if o.Writer == "" {
		return o
	}
	o.MaxEvents, o.MaxBytesPerDay = s.quotaEvents, s.quotaBytes
	if entry.MaxEvents > 0 {
		o.MaxEvents = uint64(entry.MaxEvents)
	}
	if entry.MaxBytesPerDay > 0 {
		o.MaxBytesPerDay = uint64(entry.MaxBytesPerDay)
	}
	return o
}

// expiryUnknown forces a sweep before the next search (startup state).
const expiryUnknown = math.MinInt64

// noteExpiry records a newly committed expiry so searches sweep in time.
func (s *Service) noteExpiry(expiresMs int64) {
	s.expMu.Lock()
	defer s.expMu.Unlock()
	cur := s.nextExp.Load()
	if cur == 0 || (cur != expiryUnknown && expiresMs < cur) {
		s.nextExp.Store(expiresMs)
	}
}

// sweep deletes every expired event through the normal delete path and
// records the earliest remaining expiry. Holding expMu across the read of the
// next expiry and its store means a concurrent append's noteExpiry cannot be
// lost.
func (s *Service) sweep() (uint64, error) {
	s.expMu.Lock()
	defer s.expMu.Unlock()
	n, next, err := s.db.DeleteExpired(s.now().UnixMilli(), 0)
	if err != nil {
		return n, Classify(err)
	}
	s.nextExp.Store(next)
	if n > 0 {
		s.log.Info("expired events deleted", "count", n)
	}
	return n, nil
}

// sweepIfDue runs a sweep when an expiry has passed, so search never returns
// an expired event. Callers hold an admission slot.
func (s *Service) sweepIfDue() error {
	next := s.nextExp.Load()
	if next == 0 || (next != expiryUnknown && s.now().UnixMilli() < next) {
		return nil
	}
	_, err := s.sweep()
	return err
}

// RunSweeper deletes expired events every interval until ctx ends. Searches
// also sweep on demand; this keeps storage from holding expired data.
func (s *Service) RunSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			release, err := s.admit(ctx)
			if err != nil {
				continue // busy or draining: try next tick
			}
			if _, err := s.sweep(); err != nil {
				s.log.Warn("expiry sweep failed", "err", err.Error())
			}
			release()
		}
	}
}

// Sweep runs one expiry sweep now (tests and admin tooling).
func (s *Service) Sweep(ctx context.Context) (uint64, error) {
	release, err := s.admit(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	return s.sweep()
}
