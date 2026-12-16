//go:build darwin || linux

package platform

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// FileLock wraps an advisory flock file descriptor for daemon single-instance and fallback locks.
type FileLock struct {
	file *os.File
}

// OpenFileLock opens or creates the lock file at path (mode 0600).
func OpenFileLock(path string) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return &FileLock{file: f}, nil
}

// TryLock attempts a non-blocking exclusive lock; returns (false, nil) if already held.
func (l *FileLock) TryLock() (bool, error) {
	err := unix.Flock(int(l.file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return false, err
}

// Lock acquires an exclusive lock, blocking until available.
func (l *FileLock) Lock() error {
	for {
		err := unix.Flock(int(l.file.Fd()), unix.LOCK_EX)
		if err == nil {
			return nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

// Unlock releases the lock.
func (l *FileLock) Unlock() error {
	if l.file == nil {
		return nil
	}
	return unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
}

// Close unlocks and closes the underlying file descriptor.
func (l *FileLock) Close() error {
	if l.file == nil {
		return nil
	}
	_ = unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}

// ReadProgress reads the 8-byte monotonic progress token from offset 0.
func (l *FileLock) ReadProgress() uint64 {
	if l == nil || l.file == nil {
		return 0
	}
	var buf [8]byte
	if _, err := l.file.ReadAt(buf[:], 0); err != nil {
		return 0
	}
	return binary.LittleEndian.Uint64(buf[:])
}

// TouchProgress advances the 8-byte monotonic progress token while holding LOCK_EX.
func (l *FileLock) TouchProgress() {
	if l == nil || l.file == nil {
		return
	}
	next := l.ReadProgress() + 1
	if now := uint64(time.Now().UnixNano()); now > next {
		next = now
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], next)
	_, _ = l.file.WriteAt(buf[:], 0)
}
