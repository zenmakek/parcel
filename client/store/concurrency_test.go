package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/chunk"
)

// storeFile splits data into 10-byte chunks and stores its manifest.
func storeFile(t *testing.T, s *Store, data []byte, name string) *chunk.Manifest {
	t.Helper()
	m, err := chunk.Split(bytes.NewReader(data), 10, s.WriteChunk)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	m.Filename = name
	if err := s.WriteManifest(m); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}
	return m
}

func TestCorruptChunkIsDeleted(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	c := makeChunk(t, []byte("good data"), 0)
	if err := s.WriteChunk(c); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.chunkPath(c.Hash), []byte("good"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ReadChunk(c.Hash, 0); err == nil {
		t.Fatal("expected an error for a corrupt chunk")
	}
	if s.HasChunk(c.Hash) {
		t.Fatal("corrupt chunk should count as missing")
	}
	if err := s.WriteChunk(c); err != nil {
		t.Fatalf("rewrite failed: %v", err)
	}
	if _, err := s.ReadChunk(c.Hash, 0); err != nil {
		t.Errorf("read after rewrite failed: %v", err)
	}
}

func TestBadHashesNeverTouchDisk(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	bad := "../../escaped"

	if err := s.WriteChunk(&chunk.Chunk{Hash: bad, Data: []byte("x")}); err == nil {
		t.Error("WriteChunk accepted a path as a hash")
	}
	if _, err := s.ReadChunk(bad, 0); err == nil {
		t.Error("ReadChunk accepted a path as a hash")
	}
	if err := s.WriteManifest(&chunk.Manifest{FileHash: bad}); err == nil {
		t.Error("WriteManifest accepted an invalid manifest")
	}
}

func TestMarkComplete(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	m := storeFile(t, s, []byte("a file with several chunks"), "a.txt")

	if len(s.ListComplete()) != 0 || len(s.ListIncomplete()) != 1 {
		t.Fatal("a new manifest should be incomplete")
	}
	if err := s.MarkComplete(m.FileHash); err != nil {
		t.Fatalf("MarkComplete failed: %v", err)
	}
	if err := s.WriteManifest(m); err != nil {
		t.Fatal(err)
	}
	if len(s.ListComplete()) != 1 {
		t.Error("re-adding a manifest reset its complete flag")
	}

	os.Remove(s.chunkPath(m.ChunkHashes[0]))
	if err := s.MarkComplete(m.FileHash); err == nil {
		t.Error("expected an error with a chunk missing")
	}
}

func TestStaleTempsAreRemoved(t *testing.T) {
	dir := t.TempDir()
	s, err := NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	stale, fresh := filepath.Join(s.root, "1.tmp"), filepath.Join(s.root, "2.tmp")
	os.WriteFile(stale, []byte("x"), 0644)
	os.WriteFile(fresh, []byte("x"), 0644)
	old := time.Now().Add(-2 * staleTempAge)
	os.Chtimes(stale, old, old)

	if _, err := NewAt(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale temp file was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("fresh temp file was removed")
	}
}

func TestConcurrentUse(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()
	shared := makeChunk(t, bytes.Repeat([]byte("s"), 100000), 0)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.WriteChunk(shared); err != nil {
				t.Errorf("WriteChunk failed: %v", err)
			}
			if _, err := s.ReadChunk(shared.Hash, 0); err != nil {
				t.Errorf("ReadChunk failed: %v", err)
			}

			data := []byte(fmt.Sprintf("file number %d with its own data", i))
			m, err := chunk.Split(bytes.NewReader(data), 10, s.WriteChunk)
			if err != nil {
				t.Errorf("Split failed: %v", err)
				return
			}
			if err := s.WriteManifest(m); err != nil {
				t.Errorf("WriteManifest failed: %v", err)
			}
			if err := s.MarkComplete(m.FileHash); err != nil {
				t.Errorf("MarkComplete failed: %v", err)
			}
			s.ListComplete()
			s.GetManifest(m.FileHash)
		}()
	}
	wg.Wait()

	if n := len(s.ListComplete()); n != 16 {
		t.Errorf("expected 16 complete files, got %d", n)
	}
}
