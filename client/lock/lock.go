// Package lock lets only one Parcel run per home folder, since two would
// overwrite each other's index of files.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked means another process holds the lock.
var ErrLocked = errors.New("Parcel is already running with this home folder")

// Lock is held until Release, or until the process exits.
type Lock struct {
	f *os.File
}

// Acquire takes the lock at path, creating the file if needed.
func Acquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("failed to create lock folder: %w", err)
	}
	f, err := lockFile(path)
	if err != nil {
		if errors.Is(err, ErrLocked) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("failed to take lock: %w", err)
	}
	return &Lock{f: f}, nil
}

// Release frees the lock. The file stays, so a waiting process never
// opens one that is being deleted.
func (l *Lock) Release() error {
	return l.f.Close()
}
