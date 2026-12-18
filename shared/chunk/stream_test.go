package chunk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/hash"
)

func TestSplitAndAssembleFile(t *testing.T) {
	for _, size := range []int{0, 1, 10, 20, 25} {
		data := bytes.Repeat([]byte{7}, size)
		var chunks []*Chunk
		m, err := Split(bytes.NewReader(data), 10, func(c *Chunk) error {
			chunks = append(chunks, c)
			return nil
		})
		if err != nil {
			t.Fatalf("size %d: Split failed: %v", size, err)
		}
		if m.FileHash != hash.HashBytes(data) || m.TotalSize != int64(size) {
			t.Errorf("size %d: wrong manifest: %+v", size, m)
		}
		if err := m.Validate(); err != nil {
			t.Errorf("size %d: manifest should be valid: %v", size, err)
		}

		dest := filepath.Join(t.TempDir(), "out")
		if err := AssembleFile(m, dest, func(i int) (*Chunk, error) { return chunks[i], nil }); err != nil {
			t.Fatalf("size %d: AssembleFile failed: %v", size, err)
		}
		got, _ := os.ReadFile(dest)
		if !bytes.Equal(got, data) {
			t.Errorf("size %d: contents differ", size)
		}
	}
}

func TestAssembleFileLeavesNothingOnFailure(t *testing.T) {
	good := []byte("hello")
	m, _ := Split(bytes.NewReader(good), 10, func(*Chunk) error { return nil })
	wrongHash := *m
	wrongHash.FileHash = hash.HashBytes([]byte("other"))

	tests := []struct {
		name string
		m    *Manifest
		read func(int) (*Chunk, error)
	}{
		{"read error", m, func(int) (*Chunk, error) { return nil, errors.New("missing") }},
		{"bad chunk", m, func(int) (*Chunk, error) { return &Chunk{Data: []byte("evil!")}, nil }},
		{"bad file hash", &wrongHash, func(int) (*Chunk, error) { return &Chunk{Data: good}, nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := AssembleFile(tt.m, filepath.Join(dir, "out"), tt.read); err == nil {
				t.Fatal("expected an error")
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("left %d files behind", len(left))
			}
		})
	}
}

func TestAssembleFileReadsAheadAndStopsOnFailure(t *testing.T) {
	data := bytes.Repeat([]byte("parcel"), 100)
	var chunks []*Chunk
	m, _ := Split(bytes.NewReader(data), 10, func(c *Chunk) error {
		chunks = append(chunks, c)
		return nil
	})

	var running, most, started atomic.Int32
	reader := func(fail int) func(int) (*Chunk, error) {
		return func(i int) (*Chunk, error) {
			started.Add(1)
			n := running.Add(1)
			for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
			}
			time.Sleep(5 * time.Millisecond)
			running.Add(-1)
			if i == fail {
				return nil, errors.New("missing")
			}
			return chunks[i], nil
		}
	}

	if err := AssembleFile(m, filepath.Join(t.TempDir(), "out"), reader(-1)); err != nil {
		t.Fatalf("AssembleFile failed: %v", err)
	}
	if n := most.Load(); n < 2 || n > readAhead+1 {
		t.Errorf("%d reads ran at once, want 2 to %d", n, readAhead+1)
	}

	started.Store(0)
	if err := AssembleFile(m, filepath.Join(t.TempDir(), "out"), reader(5)); err == nil {
		t.Fatal("expected an error")
	}
	if n := running.Load(); n != 0 {
		t.Errorf("%d reads still running after AssembleFile returned", n)
	}
	if n := started.Load(); n >= int32(m.ChunkCount) {
		t.Errorf("read all %d chunks after chunk 5 failed", n)
	}
}

func TestManifestValidate(t *testing.T) {
	h := hash.HashBytes([]byte("x"))
	tests := []struct {
		name string
		edit func(*Manifest)
	}{
		{"bad file hash", func(m *Manifest) { m.FileHash = "abc" }},
		{"path as chunk hash", func(m *Manifest) { m.ChunkHashes[0] = "../../evil" }},
		{"count too high", func(m *Manifest) { m.ChunkCount = 3 }},
		{"negative count", func(m *Manifest) { m.ChunkCount = -1 }},
		{"missing hash", func(m *Manifest) { m.ChunkHashes = m.ChunkHashes[:1] }},
		{"zero chunk size", func(m *Manifest) { m.ChunkSize = 0 }},
		{"huge chunk size", func(m *Manifest) { m.ChunkSize = MaxChunkSize + 1 }},
		{"negative size", func(m *Manifest) { m.TotalSize = -1 }},
		{"size does not match", func(m *Manifest) { m.TotalSize = 100 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Manifest{FileHash: h, TotalSize: 15, ChunkSize: 10, ChunkCount: 2, ChunkHashes: []string{h, h}}
			if err := m.Validate(); err != nil {
				t.Fatalf("base manifest should be valid: %v", err)
			}
			tt.edit(m)
			if err := m.Validate(); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestSizeFor(t *testing.T) {
	const gib = int64(1) << 30
	tests := []struct {
		total int64
		want  int
	}{
		{0, DefaultChunkSize},
		{16 * gib, DefaultChunkSize},
		{16*gib + 1, 2 * DefaultChunkSize},
		{100 * gib, 2 * 1024 * 1024},
		{256 * gib, MaxChunkSize},
		{1024 * gib, MaxChunkSize},
	}
	for _, tt := range tests {
		if got := SizeFor(tt.total); got != tt.want {
			t.Errorf("SizeFor(%d) = %d, want %d", tt.total, got, tt.want)
		}
	}
}

func TestAssembleFileReportsWrongFile(t *testing.T) {
	good := []byte("hello")
	m, _ := Split(bytes.NewReader(good), 10, func(*Chunk) error { return nil })
	wrong := *m
	wrong.FileHash = hash.HashBytes([]byte("other"))
	err := AssembleFile(&wrong, filepath.Join(t.TempDir(), "out"), func(int) (*Chunk, error) { return &Chunk{Data: good}, nil })
	if !errors.Is(err, ErrWrongFile) {
		t.Errorf("expected ErrWrongFile, got %v", err)
	}
	err = AssembleFile(m, filepath.Join(t.TempDir(), "out"), func(int) (*Chunk, error) { return nil, errors.New("missing") })
	if err == nil || errors.Is(err, ErrWrongFile) {
		t.Errorf("a missing chunk is not a wrong file: %v", err)
	}
}
