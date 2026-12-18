package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/zenmakek/parcel/shared/hash"
)

const DefaultChunkSize = 256 * 1024 // 256KB

// preferredMaxChunks is how many chunks SizeFor aims to stay under, so a
// manifest stays a few megabytes.
const preferredMaxChunks = 65536

// SizeFor picks a chunk size for a file of total bytes: the default,
// doubled while the file would need more than 65,536 chunks, up to
// MaxChunkSize. Files over 256 GB therefore have more chunks.
func SizeFor(total int64) int {
	size := DefaultChunkSize
	for size < MaxChunkSize && total > int64(size)*preferredMaxChunks {
		size *= 2
	}
	return size
}

type Chunk struct {
	Index int
	Hash  string
	Data  []byte
	Size  int
}

// Split reads r once, passing each chunk to fn as it is read, so large
// files never sit in memory. The last chunk may be smaller than chunkSize.
// The returned manifest has every field set except Filename and IsArchive.
func Split(r io.Reader, chunkSize int, fn func(*Chunk) error) (*Manifest, error) {
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}

	m := &Manifest{ChunkSize: chunkSize, ChunkHashes: []string{}}
	fileHash := sha256.New()

	for {
		data := make([]byte, chunkSize)
		n, err := io.ReadFull(r, data)
		if n > 0 {
			data = data[:n]
			fileHash.Write(data)

			c := &Chunk{Index: m.ChunkCount, Hash: hash.HashBytes(data), Data: data, Size: n}
			if err := fn(c); err != nil {
				return nil, fmt.Errorf("failed to process chunk %d: %w", c.Index, err)
			}

			m.ChunkHashes = append(m.ChunkHashes, c.Hash)
			m.ChunkCount++
			m.TotalSize += int64(n)
		}

		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read chunk %d: %w", m.ChunkCount, err)
		}
	}

	m.FileHash = hex.EncodeToString(fileHash.Sum(nil))
	return m, nil
}

// ChunkFile splits a file into chunks held in memory.
// Use Split for files of unknown size.
func ChunkFile(path string, chunkSize int) ([]*Chunk, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open file for chunking: %w", err)
	}
	defer f.Close()

	return ChunkReader(f, chunkSize)
}

// ChunkReader splits an io.Reader into chunks held in memory.
func ChunkReader(r io.Reader, chunkSize int) ([]*Chunk, error) {
	var chunks []*Chunk
	_, err := Split(r, chunkSize, func(c *Chunk) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return chunks, nil
}
