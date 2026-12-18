package store

import (
	"bytes"
	"os"
	"testing"

	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
)

func TestRemoveOrphans(t *testing.T) {
	s, err := NewAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := chunk.Split(bytes.NewReader([]byte("kept because a file uses it")), 8, s.WriteChunk)
	if err != nil {
		t.Fatal(err)
	}
	m.Filename = "kept.txt"
	if err := s.WriteManifest(m); err != nil {
		t.Fatal(err)
	}

	orphan := []byte("left by a cancelled share")
	if err := s.WriteChunk(&chunk.Chunk{Hash: hash.HashBytes(orphan), Data: orphan, Size: len(orphan)}); err != nil {
		t.Fatal(err)
	}
	other := s.root + "/notes.txt"
	os.WriteFile(other, []byte("not a chunk"), 0o600)

	removed, err := s.RemoveOrphans()
	if err != nil || removed != 1 {
		t.Fatalf("RemoveOrphans = %d, %v; want 1", removed, err)
	}
	if s.HasChunk(hash.HashBytes(orphan)) {
		t.Error("orphan chunk is still there")
	}
	if !s.IsComplete(m) {
		t.Error("a chunk in use was removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("a file that is not a chunk was removed")
	}
}
