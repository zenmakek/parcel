package chunk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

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
