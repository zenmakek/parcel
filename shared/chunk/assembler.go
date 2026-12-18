package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/zenmakek/parcel/shared/hash"
)

// ErrWrongFile means every chunk matched the manifest but the whole file
// did not match its hash, so the manifest itself was false.
var ErrWrongFile = errors.New("assembled file does not match its hash")

// readAhead is how many chunks AssembleFile loads at once. Reading several
// files in parallel hides slow first reads, such as virus scans.
const readAhead = 8

// AssembleFile writes a file to destPath, loading chunks through read, which
// must be safe for concurrent use. Data goes to a hidden temp file beside
// destPath and is renamed only once the whole file matches the manifest.
// The rename replaces destPath, so callers claim a free name first.
func AssembleFile(m *Manifest, destPath string, read func(index int) (*Chunk, error)) (err error) {
	out, err := os.CreateTemp(filepath.Dir(destPath), ".parcel-*.part")
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	defer func() {
		if err != nil {
			out.Close() // harmless if already closed
			os.Remove(out.Name())
		}
	}()

	chunks, stop := loadInOrder(m.ChunkCount, read)
	defer stop()

	fileHash := sha256.New()
	for i := 0; i < m.ChunkCount; i++ {
		l := <-<-chunks
		c, err := l.chunk, l.err
		if err != nil {
			return fmt.Errorf("failed to load chunk %d: %w", i, err)
		}
		if err := m.VerifyChunk(i, c.Data); err != nil {
			return fmt.Errorf("chunk verification failed: %w", err)
		}
		if _, err := out.Write(c.Data); err != nil {
			return fmt.Errorf("failed to write chunk %d: %w", i, err)
		}
		fileHash.Write(c.Data)
	}

	if hex.EncodeToString(fileHash.Sum(nil)) != m.FileHash {
		return fmt.Errorf("%w, expected %s", ErrWrongFile, hash.Short(m.FileHash))
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("failed to finish output file: %w", err)
	}
	if err := os.Rename(out.Name(), destPath); err != nil {
		return fmt.Errorf("failed to move finished file into place: %w", err)
	}
	return nil
}

type loaded struct {
	chunk *Chunk
	err   error
}

// loadInOrder starts loading chunks 0 to n-1, readAhead at a time, and
// hands back one channel per chunk in order. stop ends it early and waits
// for reads already started, so none outlive the caller.
func loadInOrder(n int, read func(int) (*Chunk, error)) (<-chan chan loaded, func()) {
	queue := make(chan chan loaded, readAhead)
	done := make(chan struct{})
	var reads sync.WaitGroup
	reads.Add(1)
	go func() {
		defer reads.Done()
		defer close(queue)
		for i := 0; i < n; i++ {
			result := make(chan loaded, 1)
			select {
			case queue <- result:
			case <-done:
				return
			}
			reads.Add(1)
			go func() {
				defer reads.Done()
				c, err := read(i)
				result <- loaded{c, err}
			}()
		}
	}()
	return queue, func() {
		close(done)
		reads.Wait()
	}
}

// Assembler collects chunks in memory and writes the file when complete.
type Assembler struct {
	manifest *Manifest
	chunks   map[int]*Chunk
}

// NewAssembler creates an Assembler for a given manifest.
func NewAssembler(m *Manifest) *Assembler {
	return &Assembler{
		manifest: m,
		chunks:   make(map[int]*Chunk),
	}
}

// AddChunk adds a verified chunk to the assembler.
// Returns an error if the chunk hash doesn't match the manifest.
func (a *Assembler) AddChunk(c *Chunk) error {
	if err := a.manifest.VerifyChunk(c.Index, c.Data); err != nil {
		return fmt.Errorf("chunk verification failed: %w", err)
	}
	a.chunks[c.Index] = c
	return nil
}

// IsComplete returns true when all chunks have been received and verified.
func (a *Assembler) IsComplete() bool {
	return len(a.chunks) == a.manifest.ChunkCount
}

// Progress returns how many chunks have been received out of total.
func (a *Assembler) Progress() (int, int) {
	return len(a.chunks), a.manifest.ChunkCount
}

// Assemble writes all chunks to destPath in order.
// Returns an error if any chunk is missing or the final file hash doesn't match.
func (a *Assembler) Assemble(destPath string) error {
	if !a.IsComplete() {
		have, total := a.Progress()
		return fmt.Errorf("cannot assemble: have %d of %d chunks", have, total)
	}
	return AssembleFile(a.manifest, destPath, func(i int) (*Chunk, error) {
		return a.chunks[i], nil
	})
}

// HaveChunks returns a map of which chunk indices have been received.
// Used by MissingChunks to compute what still needs fetching.
func (a *Assembler) HaveChunks() map[int]bool {
	have := make(map[int]bool)
	for i := range a.chunks {
		have[i] = true
	}
	return have
}
