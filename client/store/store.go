package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
)

const (
	chunkExt     = ".chunk"
	tempExt      = ".tmp"
	staleTempAge = time.Hour
)

// Store manages chunks on disk under ~/.parcel/store/
// Chunks are stored by their own hash — two files sharing
// a chunk store it exactly once (content-addressed deduplication).
// It is safe for concurrent use. Treat returned manifests as read-only.
type Store struct {
	root      string // ~/.parcel/store/chunks/
	indexPath string // ~/.parcel/store/index.json
	mu        sync.RWMutex
	index     *Index       // guarded by mu
	diskMu    sync.RWMutex // Windows cannot open a chunk while it is being renamed
}

// New creates or opens a Store at the default location.
func New() (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}
	return NewAt(filepath.Join(home, ".parcel", "store"))
}

// NewAt creates or opens a Store at a specific path.
// Used in tests to avoid polluting the real store.
func NewAt(root string) (*Store, error) {
	chunksDir := filepath.Join(root, "chunks")
	if err := os.MkdirAll(chunksDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create chunk store directory: %w", err)
	}

	indexPath := filepath.Join(root, "index.json")
	index, err := loadOrCreateIndex(indexPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load index: %w", err)
	}

	removeStaleTemps(chunksDir)

	return &Store{
		root:      chunksDir,
		indexPath: indexPath,
		index:     index,
	}, nil
}

// WriteChunk saves a chunk to disk by its hash.
// If the chunk already exists (same hash), it is not rewritten.
// The data goes to a temp file first, so an interrupted write
// never leaves a partial chunk behind.
func (s *Store) WriteChunk(c *chunk.Chunk) error {
	if err := hash.Validate(c.Hash); err != nil {
		return fmt.Errorf("refusing to write chunk: %w", err)
	}
	if s.HasChunk(c.Hash) {
		return nil // already exists
	}

	tmp, err := os.CreateTemp(s.root, "*"+tempExt)
	if err != nil {
		return fmt.Errorf("failed to create temp chunk: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op once renamed

	_, err = tmp.Write(c.Data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("failed to write chunk %s: %w", hash.Short(c.Hash), err)
	}

	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if s.HasChunk(c.Hash) {
		return nil // another writer stored the same chunk first
	}
	if err := os.Rename(tmp.Name(), s.chunkPath(c.Hash)); err != nil {
		if s.HasChunk(c.Hash) {
			return nil // another client stored it in the meantime
		}
		return fmt.Errorf("failed to store chunk %s: %w", hash.Short(c.Hash), err)
	}
	return nil
}

// ReadChunk loads a chunk from disk by its hash and index.
// Verifies the data matches the hash before returning.
// A corrupt chunk is deleted so that it can be downloaded again.
func (s *Store) ReadChunk(chunkHash string, index int) (*chunk.Chunk, error) {
	if err := hash.Validate(chunkHash); err != nil {
		return nil, fmt.Errorf("refusing to read chunk: %w", err)
	}
	path := s.chunkPath(chunkHash)

	s.diskMu.RLock()
	data, err := os.ReadFile(path)
	s.diskMu.RUnlock()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("chunk %s not found in store", hash.Short(chunkHash))
		}
		return nil, fmt.Errorf("failed to read chunk %s: %w", hash.Short(chunkHash), err)
	}

	if hash.HashBytes(data) != chunkHash {
		s.diskMu.Lock()
		err := os.Remove(path)
		s.diskMu.Unlock()
		if err != nil {
			logx.Printf("[store] failed to delete corrupt chunk %s: %v", hash.Short(chunkHash), err)
		}
		return nil, fmt.Errorf("chunk %s is corrupt: hash mismatch", hash.Short(chunkHash))
	}

	return &chunk.Chunk{
		Index: index,
		Hash:  chunkHash,
		Data:  data,
		Size:  len(data),
	}, nil
}

// HasChunk returns true if a chunk with the given hash exists on disk.
func (s *Store) HasChunk(chunkHash string) bool {
	if hash.Validate(chunkHash) != nil {
		return false
	}
	_, err := os.Stat(s.chunkPath(chunkHash))
	return err == nil
}

// WriteManifest validates a manifest, adds it to the index and persists it.
func (s *Store) WriteManifest(m *chunk.Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.index.AddManifest(m)
	return s.index.Save(s.indexPath)
}

// GetManifest retrieves a manifest by file hash.
func (s *Store) GetManifest(fileHash string) (*chunk.Manifest, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index.GetManifest(fileHash)
}

// FindComplete returns the manifest of a complete file by its lookup ID.
func (s *Store) FindComplete(lookupID string) (*chunk.Manifest, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index.FindComplete(lookupID)
}

// MarkComplete records that every chunk of a file is on disk.
func (s *Store) MarkComplete(fileHash string) error {
	m, ok := s.GetManifest(fileHash)
	if !ok {
		return fmt.Errorf("no manifest for file %s", hash.Short(fileHash))
	}
	if !s.IsComplete(m) {
		return fmt.Errorf("file %s still has missing chunks", hash.Short(fileHash))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.index.MarkComplete(fileHash)
	return s.index.Save(s.indexPath)
}

// ListComplete returns the manifests of all complete files.
func (s *Store) ListComplete() []*chunk.Manifest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index.ListComplete()
}

// ListIncomplete returns the manifests of all partial downloads.
func (s *Store) ListIncomplete() []*chunk.Manifest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.index.ListIncomplete()
}

// HaveChunks returns a map of which chunk indices are present
// on disk for a given manifest.
// Used to compute missing chunks for resume.
func (s *Store) HaveChunks(m *chunk.Manifest) map[int]bool {
	have := make(map[int]bool)
	for i, h := range m.ChunkHashes {
		if s.HasChunk(h) {
			have[i] = true
		}
	}
	return have
}

// IsComplete returns true if all chunks for a manifest are on disk.
func (s *Store) IsComplete(m *chunk.Manifest) bool {
	have := s.HaveChunks(m)
	return len(have) == m.ChunkCount
}

// DeleteChunks removes all chunks for a manifest from disk.
// Only deletes chunks not referenced by any other manifest.
func (s *Store) DeleteChunks(m *chunk.Manifest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	referencedByOthers := s.index.ChunksReferencedByOthers(m.FileHash)

	for _, chunkHash := range m.ChunkHashes {
		if referencedByOthers[chunkHash] || hash.Validate(chunkHash) != nil {
			continue // shared or invalid — don't delete
		}
		path := s.chunkPath(chunkHash)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to delete chunk %s: %w", hash.Short(chunkHash), err)
		}
	}

	s.index.RemoveManifest(m.FileHash)
	return s.index.Save(s.indexPath)
}

// RemoveOrphans deletes chunks that no file in the index uses, such as
// those of a share that was cancelled. A share adds its file to the index
// only at the end, so call this before any share starts. It returns how
// many chunks it removed.
func (s *Store) RemoveOrphans() (int, error) {
	s.mu.RLock()
	used := s.index.ChunksReferencedByOthers("")
	s.mu.RUnlock()

	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0, fmt.Errorf("failed to read store directory: %w", err)
	}
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	removed := 0
	for _, e := range entries {
		chunkHash, ok := strings.CutSuffix(e.Name(), chunkExt)
		if !ok || e.IsDir() || used[chunkHash] {
			continue
		}
		if err := os.Remove(filepath.Join(s.root, e.Name())); err == nil {
			removed++
		}
	}
	return removed, nil
}

// StoreSize returns the total bytes used by all chunks on disk.
func (s *Store) StoreSize() (int64, error) {
	var total int64
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0, fmt.Errorf("failed to read store directory: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), chunkExt) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		total += info.Size()
	}
	return total, nil
}

func (s *Store) chunkPath(chunkHash string) string {
	return filepath.Join(s.root, chunkHash+chunkExt)
}

// removeStaleTemps clears temp files left by a crash. Recent ones are
// kept because another running client may still be writing them.
func removeStaleTemps(dir string) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*"+tempExt))
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > staleTempAge {
			os.Remove(path)
		}
	}
}
