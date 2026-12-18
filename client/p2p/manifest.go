package p2p

import (
	"fmt"
	"strings"
	"time"

	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	manifestTimeout = 2 * time.Minute // a large file's manifest on a slow link
	maxFilenameLen  = 4096
)

// FetchManifest asks a peer for the manifest of the file its connection is
// for. It checks that the manifest is well formed and names that file. The
// chunk hashes can only be trusted once the assembled file matches the
// file hash, so callers must still check that.
func FetchManifest(pc *PeerConn) (*chunk.Manifest, error) {
	pc.SetDeadline(time.Now().Add(manifestTimeout))
	defer pc.SetDeadline(time.Time{})

	if err := pc.Send(protocol.PacketManifestRequest, protocol.ManifestRequestPayload{}); err != nil {
		return nil, err
	}
	packet, err := pc.Receive(protocol.MaxPeerLine)
	if err != nil {
		return nil, fmt.Errorf("failed to read manifest: %w", err)
	}
	if packet.Type != protocol.PacketManifestResponse {
		return nil, fmt.Errorf("expected MANIFEST_RESPONSE got %q", packet.Type)
	}

	var resp protocol.ManifestResponsePayload
	if err := protocol.DecodePayload(packet.Payload, &resp); err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%w: %s", errRefused, resp.Error)
	}
	if !strings.EqualFold(resp.FileHash, pc.FileHash) {
		return nil, fmt.Errorf("peer sent the manifest of another file")
	}
	if len(resp.Filename) > maxFilenameLen {
		return nil, fmt.Errorf("file name is %d bytes long", len(resp.Filename))
	}

	m := &chunk.Manifest{
		FileHash:    strings.ToLower(resp.FileHash),
		Filename:    resp.Filename,
		TotalSize:   resp.TotalSize,
		ChunkSize:   resp.ChunkSize,
		ChunkCount:  resp.ChunkCount,
		ChunkHashes: resp.ChunkHashes,
		IsArchive:   resp.IsArchive,
	}
	for i, h := range m.ChunkHashes {
		m.ChunkHashes[i] = strings.ToLower(h) // HashBytes is lower case
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}
