package chunk

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zenmakek/parcel/shared/hash"
)

// FuzzManifestValidate checks that a manifest a peer sends either fails
// Validate or describes the file consistently, with chunk hashes that are
// safe to use as file names.
func FuzzManifestValidate(f *testing.F) {
	h := strings.Repeat("ab", 32)
	f.Add(`{"file_hash":"` + h + `","total_size":1,"chunk_size":262144,"chunk_count":1,"chunk_hashes":["` + h + `"]}`)
	f.Add(`{"file_hash":"` + h + `","total_size":0,"chunk_size":1,"chunk_count":0,"chunk_hashes":[]}`)
	f.Add(`{"file_hash":"` + h + `","total_size":-1,"chunk_size":0,"chunk_count":-1}`)
	f.Add(`{"chunk_hashes":["../../x"]}`)
	f.Fuzz(func(t *testing.T, raw string) {
		var m Manifest
		if json.Unmarshal([]byte(raw), &m) != nil || m.Validate() != nil {
			return
		}
		size := int64(m.ChunkSize)
		if int64(m.ChunkCount)*size < m.TotalSize || (m.ChunkCount > 0 && int64(m.ChunkCount-1)*size >= m.TotalSize) {
			t.Fatalf("valid manifest with %d chunks of %d bytes for %d bytes", m.ChunkCount, m.ChunkSize, m.TotalSize)
		}
		for _, c := range m.ChunkHashes {
			if hash.Validate(c) != nil || strings.ContainsAny(c, `/\.`) {
				t.Fatalf("valid manifest with chunk hash %q", c)
			}
		}
	})
}
