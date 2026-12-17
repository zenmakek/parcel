package utils

import "io"

// ProgressReader reports how much has been read through it.
type ProgressReader struct {
	reader     io.Reader
	total      int64
	read       int64
	onProgress func(read, total int64)
}

// NewProgressReader wraps r. onProgress runs after every read and may be nil.
func NewProgressReader(r io.Reader, total int64, onProgress func(read, total int64)) *ProgressReader {
	return &ProgressReader{reader: r, total: total, onProgress: onProgress}
}

func (p *ProgressReader) Read(buf []byte) (int, error) {
	n, err := p.reader.Read(buf)
	p.read += int64(n)
	if p.onProgress != nil {
		p.onProgress(p.read, p.total)
	}
	return n, err
}
