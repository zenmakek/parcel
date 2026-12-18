package lock

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestOnlyOneHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home", "parcel.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Acquire: expected ErrLocked, got %v", err)
	}

	if err := first.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	again, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire after Release failed: %v", err)
	}
	again.Release()
}

func TestSeparateHomesDoNotConflict(t *testing.T) {
	a, err := Acquire(filepath.Join(t.TempDir(), "parcel.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	b, err := Acquire(filepath.Join(t.TempDir(), "parcel.lock"))
	if err != nil {
		t.Fatalf("a second home folder should have its own lock: %v", err)
	}
	b.Release()
}
