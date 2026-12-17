package p2p

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	maxConcurrentChunks = 4
	chunkRequestTimeout = 30 * time.Second
)

// errRefused means the peer answered but could not serve the request.
var errRefused = errors.New("peer refused request")

// Swarm manages connections to multiple peers and
// downloads chunks from them in parallel.
type Swarm struct {
	manifest *chunk.Manifest
	store    *store.Store
	id       *identity.Identity
	peers    []*PeerConn
	mu       sync.Mutex
}

// NewSwarm creates a Swarm for downloading a file.
func NewSwarm(m *chunk.Manifest, s *store.Store, id *identity.Identity) *Swarm {
	return &Swarm{
		manifest: m,
		store:    s,
		id:       id,
	}
}

// AddPeer adds an authenticated peer connection to the swarm.
func (sw *Swarm) AddPeer(pc *PeerConn) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.peers = append(sw.peers, pc)
	logx.Printf("[swarm] added peer %s (%d total)", hash.Short(pc.RemotePeerID), len(sw.peers))
}

// Download fetches all missing chunks from available peers in parallel.
// Returns when all chunks are downloaded and verified.
func (sw *Swarm) Download() error {
	if err := sw.manifest.Validate(); err != nil {
		return err
	}

	have := sw.store.HaveChunks(sw.manifest)
	missing := sw.manifest.MissingChunks(have)

	if len(missing) == 0 {
		logx.Printf("[swarm] all chunks already present")
		return nil
	}

	logx.Printf("[swarm] downloading %d chunks", len(missing))

	// semaphore limits concurrent chunk requests
	sem := make(chan struct{}, maxConcurrentChunks)
	errCh := make(chan error, len(missing))
	var wg sync.WaitGroup

	for _, idx := range missing {
		wg.Add(1)
		go func(chunkIndex int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if err := sw.fetchChunkWithRetry(chunkIndex); err != nil {
				errCh <- fmt.Errorf("chunk %d failed: %w", chunkIndex, err)
			}
		}(idx)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			return err
		}
	}

	logx.Printf("[swarm] all %d chunks downloaded", len(missing))
	return nil
}

// fetchChunkWithRetry tries peers until one delivers the chunk.
// Every failure rules out a peer, so the loop always ends.
func (sw *Swarm) fetchChunkWithRetry(chunkIndex int) error {
	refused := make(map[*PeerConn]bool)
	lastErr := errors.New("no peers connected")

	for {
		peer := sw.selectPeer(chunkIndex, refused)
		if peer == nil {
			return fmt.Errorf("no peers left to try: %w", lastErr)
		}

		c, err := sw.fetchChunk(peer, chunkIndex)
		if err != nil {
			logx.Printf("[swarm] chunk %d failed from peer %s: %v",
				chunkIndex, hash.Short(peer.RemotePeerID), err)
			lastErr = err
			if errors.Is(err, errRefused) {
				refused[peer] = true // still usable for other chunks
			} else {
				sw.dropPeer(peer)
			}
			continue
		}

		if err := sw.store.WriteChunk(c); err != nil {
			return fmt.Errorf("failed to store chunk: %w", err)
		}
		return nil
	}
}

// fetchChunk requests and verifies a single chunk from a peer.
func (sw *Swarm) fetchChunk(peer *PeerConn, chunkIndex int) (*chunk.Chunk, error) {
	peer.mu.Lock()
	defer peer.mu.Unlock()

	err := peer.conn.SetDeadline(time.Now().Add(chunkRequestTimeout))
	if err != nil {
		return nil, fmt.Errorf("failed to set request deadline: %w", err)
	}

	err = peer.Send(protocol.PacketChunkRequest, protocol.ChunkRequestPayload{
		FileHash:   sw.manifest.FileHash,
		ChunkIndex: chunkIndex,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to send chunk request: %w", err)
	}

	packet, err := peer.Receive()
	if err != nil {
		return nil, fmt.Errorf("failed to receive chunk response: %w", err)
	}

	if packet.Type == protocol.PacketTransferError {
		var refusal protocol.TransferErrorPayload
		if err := protocol.DecodePayload(packet.Payload, &refusal); err != nil {
			return nil, fmt.Errorf("failed to decode refusal: %w", err)
		}
		return nil, fmt.Errorf("%w: %q", errRefused, refusal.Message)
	}

	if packet.Type != protocol.PacketChunkResponse {
		return nil, fmt.Errorf("expected CHUNK_RESPONSE got %s", packet.Type)
	}

	var resp protocol.ChunkResponsePayload
	if err := protocol.DecodePayload(packet.Payload, &resp); err != nil {
		return nil, fmt.Errorf("failed to decode chunk response: %w", err)
	}

	if resp.FileHash != sw.manifest.FileHash || resp.ChunkIndex != chunkIndex {
		return nil, fmt.Errorf("wrong chunk: expected %d got %d of file %q",
			chunkIndex, resp.ChunkIndex, hash.Short(resp.FileHash))
	}

	actual := hash.HashBytes(resp.Data)
	expected := sw.manifest.ChunkHashes[chunkIndex]
	if actual != expected {
		peer.Send(protocol.PacketChunkVerifyFail, protocol.ChunkVerifyFailPayload{
			FileHash:   sw.manifest.FileHash,
			ChunkIndex: chunkIndex,
			Expected:   expected,
			Got:        actual,
		})
		return nil, fmt.Errorf("chunk %d hash mismatch", chunkIndex)
	}

	return &chunk.Chunk{
		Index: chunkIndex,
		Hash:  actual,
		Data:  resp.Data,
		Size:  len(resp.Data),
	}, nil
}

// selectPeer spreads chunks across the peers that have not refused this one.
func (sw *Swarm) selectPeer(chunkIndex int, refused map[*PeerConn]bool) *PeerConn {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	var usable []*PeerConn
	for _, pc := range sw.peers {
		if !refused[pc] {
			usable = append(usable, pc)
		}
	}
	if len(usable) == 0 {
		return nil
	}
	return usable[chunkIndex%len(usable)]
}

// dropPeer closes a peer after a timeout or bad reply. Later replies on
// that connection may belong to older requests, so it cannot be reused.
func (sw *Swarm) dropPeer(peer *PeerConn) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	for i, pc := range sw.peers {
		if pc == peer {
			sw.peers = append(sw.peers[:i], sw.peers[i+1:]...)
			break
		}
	}
	peer.Close()
}

// ConnectToPeers dials all peers from a peer list and adds
// successful connections to the swarm.
func (sw *Swarm) ConnectToPeers(peers []protocol.PeerInfo) {
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Add(1)
		go func(info protocol.PeerInfo) {
			defer wg.Done()
			pc, err := Connect(info.Address, sw.id)
			if err != nil {
				logx.Printf("[swarm] failed to connect to peer %s: %v", hash.Short(info.PeerID), err)
				return
			}
			sw.AddPeer(pc)
		}(p)
	}
	wg.Wait()
}

// Close closes all peer connections in the swarm.
func (sw *Swarm) Close() {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	for _, pc := range sw.peers {
		pc.Close()
	}
	sw.peers = nil
}

// Progress returns downloaded vs total chunk counts.
func (sw *Swarm) Progress() (int, int) {
	have := sw.store.HaveChunks(sw.manifest)
	return len(have), sw.manifest.ChunkCount
}
