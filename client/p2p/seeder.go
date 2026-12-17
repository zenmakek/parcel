package p2p

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	maxSeederConns    = 64
	seederIdleTimeout = 5 * time.Minute
	seederSendTimeout = 30 * time.Second
	acceptRetryDelay  = 500 * time.Millisecond
	maxRequestLine    = 1024 * 1024 // bitfields are the largest request
)

// Seeder listens for incoming peer connections and serves
// chunks from the local store on request.
type Seeder struct {
	listener *Listener
	store    *store.Store
	id       *identity.Identity
	mu       sync.Mutex
	conns    map[net.Conn]bool // true once the handshake is done
	stopped  bool
	done     chan struct{}
}

// NewSeeder creates a Seeder on the given port.
func NewSeeder(port string, s *store.Store, id *identity.Identity) (*Seeder, error) {
	ln, err := NewListener(port, id)
	if err != nil {
		return nil, fmt.Errorf("failed to create listener: %w", err)
	}

	return &Seeder{
		listener: ln,
		store:    s,
		id:       id,
		conns:    make(map[net.Conn]bool),
		done:     make(chan struct{}),
	}, nil
}

// Start begins accepting peer connections and serving chunks.
// Runs until Stop is called.
func (sd *Seeder) Start() {
	logx.Printf("[seeder] serving on :%s", sd.listener.Port)
	go sd.acceptLoop()
}

func (sd *Seeder) acceptLoop() {
	for {
		conn, err := sd.listener.acceptConn()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			logx.Printf("[seeder] accept error: %v", err)
			// wait, so a lasting error does not spin or fill the log
			select {
			case <-sd.done:
				return
			case <-time.After(acceptRetryDelay):
			}
			continue
		}

		if !sd.track(conn) {
			conn.Close()
			continue
		}
		go sd.serveConn(conn)
	}
}

// track registers a connection, or returns false if the seeder is full or stopped.
func (sd *Seeder) track(conn net.Conn) bool {
	sd.mu.Lock()
	defer sd.mu.Unlock()
	if sd.stopped || len(sd.conns) >= maxSeederConns {
		return false
	}
	sd.conns[conn] = false
	return true
}

func (sd *Seeder) untrack(conn net.Conn) {
	sd.mu.Lock()
	delete(sd.conns, conn)
	sd.mu.Unlock()
	conn.Close()
}

// serveConn runs the handshake off the accept loop, so a silent
// client cannot block other peers.
func (sd *Seeder) serveConn(conn net.Conn) {
	defer sd.untrack(conn)

	pc, err := sd.listener.authenticate(conn)
	if err != nil {
		logx.Printf("[seeder] rejected %s: %v", conn.RemoteAddr(), err)
		return
	}
	pc.maxLine = maxRequestLine

	sd.mu.Lock()
	if !sd.stopped {
		sd.conns[conn] = true
	}
	sd.mu.Unlock()

	logx.Printf("[seeder] peer connected: %s", hash.Short(pc.RemotePeerID))
	sd.servePeer(pc)
	logx.Printf("[seeder] peer disconnected: %s", hash.Short(pc.RemotePeerID))
}

func (sd *Seeder) servePeer(pc *PeerConn) {
	for {
		pc.conn.SetDeadline(time.Now().Add(seederIdleTimeout))
		packet, err := pc.Receive()
		if err != nil {
			return
		}

		pc.conn.SetDeadline(time.Now().Add(seederSendTimeout))
		switch packet.Type {
		case protocol.PacketChunkRequest:
			sd.handleChunkRequest(pc, packet)
		case protocol.PacketManifestRequest:
			sd.handleManifestRequest(pc, packet)
		case protocol.PacketBitfield:
			sd.handleBitfield(pc, packet)
		default:
			logx.Printf("[seeder] unknown packet from %s: %q", hash.Short(pc.RemotePeerID), packet.Type)
		}
	}
}

// refuse tells the peer a request failed, so it does not wait for a timeout.
func (sd *Seeder) refuse(pc *PeerConn, message string) {
	err := pc.Send(protocol.PacketTransferError, protocol.TransferErrorPayload{Message: message})
	if err != nil {
		logx.Printf("[seeder] failed to send error: %v", err)
	}
}

func (sd *Seeder) handleChunkRequest(pc *PeerConn, packet *protocol.Packet) {
	var req protocol.ChunkRequestPayload
	if err := protocol.DecodePayload(packet.Payload, &req); err != nil {
		logx.Printf("[seeder] bad chunk request: %v", err)
		sd.refuse(pc, "bad request")
		return
	}

	manifest, ok := sd.store.GetManifest(req.FileHash)
	if !ok {
		logx.Printf("[seeder] manifest not found for hash %s", hash.Short(req.FileHash))
		sd.refuse(pc, "file not found")
		return
	}

	if req.ChunkIndex < 0 || req.ChunkIndex >= len(manifest.ChunkHashes) {
		logx.Printf("[seeder] chunk index %d out of range", req.ChunkIndex)
		sd.refuse(pc, "chunk index out of range")
		return
	}

	chunkHash := manifest.ChunkHashes[req.ChunkIndex]
	c, err := sd.store.ReadChunk(chunkHash, req.ChunkIndex)
	if err != nil {
		logx.Printf("[seeder] failed to read chunk %d: %v", req.ChunkIndex, err)
		sd.refuse(pc, "chunk not available")
		return
	}

	err = pc.Send(protocol.PacketChunkResponse, protocol.ChunkResponsePayload{
		FileHash:   req.FileHash,
		ChunkIndex: req.ChunkIndex,
		Hash:       c.Hash,
		Data:       c.Data,
	})
	if err != nil {
		logx.Printf("[seeder] failed to send chunk %d: %v", req.ChunkIndex, err)
		return
	}

	logx.Printf("[seeder] served chunk %d to %s", req.ChunkIndex, hash.Short(pc.RemotePeerID))
}

func (sd *Seeder) handleManifestRequest(pc *PeerConn, packet *protocol.Packet) {
	var req protocol.ManifestRequestPayload
	if err := protocol.DecodePayload(packet.Payload, &req); err != nil {
		logx.Printf("[seeder] bad manifest request: %v", err)
		sd.refuse(pc, "bad request")
		return
	}

	manifest, ok := sd.store.GetManifest(req.FileHash)
	if !ok {
		logx.Printf("[seeder] manifest not found: %s", hash.Short(req.FileHash))
		sd.refuse(pc, "file not found")
		return
	}

	err := pc.Send(protocol.PacketManifestResponse, protocol.ManifestResponsePayload{
		FileHash:    manifest.FileHash,
		Filename:    manifest.Filename,
		TotalSize:   manifest.TotalSize,
		ChunkSize:   manifest.ChunkSize,
		ChunkCount:  manifest.ChunkCount,
		ChunkHashes: manifest.ChunkHashes,
		IsArchive:   manifest.IsArchive,
	})
	if err != nil {
		logx.Printf("[seeder] failed to send manifest: %v", err)
		return
	}

	logx.Printf("[seeder] served manifest %s to %s", hash.Short(req.FileHash), hash.Short(pc.RemotePeerID))
}

func (sd *Seeder) handleBitfield(pc *PeerConn, packet *protocol.Packet) {
	var bf protocol.BitfieldPayload
	if err := protocol.DecodePayload(packet.Payload, &bf); err != nil {
		logx.Printf("[seeder] bad bitfield: %v", err)
		sd.refuse(pc, "bad request")
		return
	}

	manifest, ok := sd.store.GetManifest(bf.FileHash)
	if !ok {
		sd.refuse(pc, "file not found")
		return
	}

	// send our bitfield back
	have := sd.store.HaveChunks(manifest)
	bitfield := make([]bool, manifest.ChunkCount)
	for i := range bitfield {
		bitfield[i] = have[i]
	}

	pc.Send(protocol.PacketBitfield, protocol.BitfieldPayload{
		FileHash: bf.FileHash,
		Bitfield: bitfield,
	})
}

// Stop shuts down the seeder and closes all connections.
// Calling it again does nothing.
func (sd *Seeder) Stop() {
	sd.mu.Lock()
	defer sd.mu.Unlock()
	if sd.stopped {
		return
	}
	sd.stopped = true

	close(sd.done)
	sd.listener.Close()
	for conn := range sd.conns {
		conn.Close()
	}
	sd.conns = make(map[net.Conn]bool)
	logx.Printf("[seeder] stopped")
}

// ActivePeers returns the number of authenticated connections.
func (sd *Seeder) ActivePeers() int {
	sd.mu.Lock()
	defer sd.mu.Unlock()
	n := 0
	for _, ready := range sd.conns {
		if ready {
			n++
		}
	}
	return n
}
