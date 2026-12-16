package datadir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked reports that another process holds the data directory lock.
var ErrLocked = errors.New("datadir: data directory is locked by another process")

// Lock is an acquired data directory lock. Release it with Close.
type Lock struct {
	f *os.File
}

// AcquireLock takes the data directory lock without blocking. It returns
// ErrLocked when another process holds it. The lock is an flock on LockFile, so
// the kernel releases it when the holder exits, even after a crash.
func AcquireLock(dir string) (*Lock, error) {
	// #nosec G304 -- the lock file name is a fixed constant inside the data directory.
	f, err := os.OpenFile(filepath.Join(dir, LockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("datadir: open lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("datadir: lock: %w", err)
	}
	return &Lock{f: f}, nil
}

// Close releases the lock.
func (l *Lock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
