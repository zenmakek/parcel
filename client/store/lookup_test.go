package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/protocol"
)

func TestFindCompleteByLookupID(t *testing.T) {
	dir := t.TempDir()
	s, err := NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := chunk.Split(strings.NewReader("shared file"), 4, s.WriteChunk)
	if err != nil {
		t.Fatal(err)
	}
	id := protocol.LookupID(m.FileHash)

	s.WriteManifest(m)
	if _, ok := s.FindComplete(id); ok {
		t.Error("an incomplete file was found")
	}
	s.MarkComplete(m.FileHash)
	if got, ok := s.FindComplete(id); !ok || got.FileHash != m.FileHash {
		t.Error("complete file not found")
	}

	reopened, err := NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.FindComplete(id); !ok {
		t.Error("lookup IDs were not rebuilt on load")
	}

	reopened.DeleteChunks(m)
	if _, ok := reopened.FindComplete(id); ok {
		t.Error("a removed file was found")
	}
}

func TestDamagedIndexEntriesAreDropped(t *testing.T) {
	dir := t.TempDir()
	index := `{"entries": {
		"bad": {"manifest": {"file_hash": "bad", "chunk_hashes": ["../../x"]}, "complete": true},
		"empty": null
	}}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := NewAt(dir)
	if err != nil {
		t.Fatalf("a damaged entry stopped the store from opening: %v", err)
	}
	if len(s.ListComplete())+len(s.ListIncomplete()) != 0 {
		t.Error("damaged entries were kept")
	}
}
