package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitWritesOnlyWhileOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")

	Printf("before init")

	closer, err := Init(dir)
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	Printf("[test] value %d", 42)
	if err := closer.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	Printf("after close")

	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatalf("failed to read log: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "[test] value 42\n") {
		t.Errorf("log is missing the message: %q", got)
	}
	if strings.Contains(got, "before init") || strings.Contains(got, "after close") {
		t.Errorf("log has messages from while it was closed: %q", got)
	}
}

func TestInitAppends(t *testing.T) {
	dir := t.TempDir()

	for _, msg := range []string{"first", "second"} {
		closer, err := Init(dir)
		if err != nil {
			t.Fatalf("Init failed: %v", err)
		}
		Printf("%s", msg)
		closer.Close()
	}

	data, _ := os.ReadFile(filepath.Join(dir, fileName))
	if !strings.Contains(string(data), "first") || !strings.Contains(string(data), "second") {
		t.Errorf("expected both messages, got %q", data)
	}
}

func TestInitRotatesOversizedLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	if err := os.WriteFile(path, make([]byte, maxLogSize+1), 0600); err != nil {
		t.Fatalf("failed to write log: %v", err)
	}

	closer, err := Init(dir)
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer closer.Close()

	old, err := os.Stat(path + ".old")
	if err != nil {
		t.Fatalf("expected rotated log: %v", err)
	}
	if old.Size() != maxLogSize+1 {
		t.Errorf("rotated log has size %d", old.Size())
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Errorf("expected an empty new log, got %v, %v", info, err)
	}
}
