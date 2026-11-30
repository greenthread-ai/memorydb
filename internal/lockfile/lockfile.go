// Package lockfile enforces a single process per database (V0 has one
// persistence owner and no multi-process writers).
package lockfile

import (
	"fmt"
	"os"
	"syscall"
)

// Lock is an exclusive advisory lock on "<db>.lock".
type Lock struct{ f *os.File }

// Acquire takes the lock without blocking.
func Acquire(dbPath string) (*Lock, error) {
	f, err := os.OpenFile(dbPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("database %s is in use by another process (memoryd?); stop it or use the HTTP/gRPC API", dbPath)
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() {
	if l != nil && l.f != nil {
		_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		l.f.Close()
		l.f = nil
	}
}
