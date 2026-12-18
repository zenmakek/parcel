package p2p

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
)

func assemble(t *testing.T, s *store.Store, m *chunk.Manifest) []byte {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "out.bin")
	err := chunk.AssembleFile(m, dest, func(i int) (*chunk.Chunk, error) {
		return s.ReadChunk(m.ChunkHashes[i], i)
	})
	if err != nil {
		t.Fatalf("AssembleFile failed: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSwarmDownload(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abc"), 20)
	_, _, m, addr := startSeeder(t, data)

	s := newStore(t)
	sw := NewSwarm(m, s)
	defer sw.Close()
	sw.AddPeer(dial(t, addr, m.FileHash))
	if err := sw.Download(); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if got := assemble(t, s, m); !bytes.Equal(got, data) {
		t.Error("downloaded file differs")
	}
}

func TestSwarmSkipsPeerWithMissingChunks(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abc"), 20)
	_, _, m, fullAddr := startSeeder(t, data)

	// the second peer still lists the file but its chunks were deleted
	dir := t.TempDir()
	partial, err := store.NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	share(t, partial, data, 10)
	for _, h := range m.ChunkHashes {
		os.Remove(filepath.Join(dir, "chunks", h+".chunk"))
	}
	_, partialAddr := seederFor(t, partial)

	s := newStore(t)
	sw := NewSwarm(m, s)
	defer sw.Close()
	sw.AddPeer(dial(t, partialAddr, m.FileHash))
	sw.AddPeer(dial(t, fullAddr, m.FileHash))

	start := time.Now()
	if err := sw.Download(); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("download waited for a timeout: %s", took)
	}
	assemble(t, s, m)
}

func TestSwarmRejectsBadData(t *testing.T) {
	data := []byte("the real contents of this file")
	_, _, m, goodAddr := startSeeder(t, data)

	// a seeder whose manifest for the same file points at other bytes
	liar := newStore(t)
	fake := share(t, liar, bytes.Repeat([]byte("x"), len(data)), 10)
	lie := *m
	lie.ChunkHashes = fake.ChunkHashes
	liar.WriteManifest(&lie)
	liar.MarkComplete(lie.FileHash)
	_, liarAddr := seederFor(t, liar)

	s := newStore(t)
	sw := NewSwarm(m, s)
	defer sw.Close()
	sw.AddPeer(dial(t, liarAddr, m.FileHash))
	if err := sw.Download(); err == nil {
		t.Fatal("expected failure with only a lying peer")
	}
	if len(s.HaveChunks(m)) != 0 {
		t.Error("bad chunks were stored")
	}

	sw.AddPeer(dial(t, goodAddr, m.FileHash))
	if err := sw.Download(); err != nil {
		t.Fatalf("Download failed despite a good peer: %v", err)
	}
	if got := assemble(t, s, m); !bytes.Equal(got, data) {
		t.Error("downloaded file differs")
	}
}

func TestSwarmRejectsInvalidManifest(t *testing.T) {
	m := &chunk.Manifest{
		FileHash:    hash.HashBytes([]byte("x")),
		TotalSize:   10,
		ChunkSize:   10,
		ChunkCount:  1,
		ChunkHashes: []string{"../../evil"},
	}
	if err := NewSwarm(m, newStore(t)).Download(); err == nil {
		t.Fatal("expected an error")
	}
}
