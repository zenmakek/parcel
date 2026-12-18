package p2p

import (
	"errors"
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
	seederSendTimeout = 2 * time.Minute // a 4 MB chunk on a slow link
	acceptRetryDelay  = 500 * time.Millisecond
)

// Seeder serves complete files from the local store to peers that know
// their hash. Connections arrive on its listener or, through the relay,
// by Serve.
type Seeder struct {
	listener net.Listener
	store    *store.Store
	id       *identity.Identity
	mu       sync.Mutex
	conns    map[net.Conn]bool // true once the handshake is done
	stopped  bool
	done     chan struct{}
}

// NewSeeder creates a Seeder that accepts peers on ln.
func NewSeeder(ln net.Listener, s *store.Store, id *identity.Identity) *Seeder {
	return &Seeder{
		listener: ln,
		store:    s,
		id:       id,
		conns:    make(map[net.Conn]bool),
		done:     make(chan struct{}),
	}
}

// Start begins accepting peer connections. Runs until Stop is called.
func (sd *Seeder) Start() {
	logx.Printf("[seeder] serving on port %d", sd.Port())
	go sd.acceptLoop()
}

// Port returns the port peers connect to.
func (sd *Seeder) Port() int {
	return portOf(sd.listener)
}

func (sd *Seeder) acceptLoop() {
	for {
		conn, err := sd.listener.Accept()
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
		sd.Serve(conn)
	}
}

// Serve handles one incoming connection, direct or relayed, and closes it
// when done. Connections beyond the limit are closed at once.
func (sd *Seeder) Serve(conn net.Conn) {
	if !sd.track(conn) {
		conn.Close()
		return
	}
	go sd.serveConn(conn)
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

// find returns the hash of a complete file by its lookup ID.
func (sd *Seeder) find(lookupID string) (string, bool) {
	m, ok := sd.store.FindComplete(lookupID)
	if !ok {
		return "", false
	}
	return m.FileHash, true
}

// serveConn runs the handshake off the accept loop, so a silent client
// cannot block other peers.
func (sd *Seeder) serveConn(conn net.Conn) {
	defer sd.untrack(conn)

	pc, err := accept(conn, sd.id, sd.find)
	if err != nil {
		logx.Printf("[seeder] rejected %s: %v", conn.RemoteAddr(), err)
		return
	}

	sd.mu.Lock()
	if !sd.stopped {
		sd.conns[conn] = true
	}
	sd.mu.Unlock()

	logx.Printf("[seeder] peer %s connected for %s", hash.Short(pc.RemotePeerID), hash.Short(pc.FileHash))
	err = sd.servePeer(pc)
	logx.Printf("[seeder] peer %s disconnected: %v", hash.Short(pc.RemotePeerID), err)
}

// servePeer answers requests in the order they arrive, until the peer
// goes quiet, leaves or breaks the protocol.
func (sd *Seeder) servePeer(pc *PeerConn) error {
	for {
		pc.SetDeadline(time.Now().Add(seederIdleTimeout))
		packet, err := pc.Receive(protocol.MaxRequestLine)
		if err != nil {
			return err
		}

		pc.SetDeadline(time.Now().Add(seederSendTimeout))
		switch packet.Type {
		case protocol.PacketChunkRequest:
			err = sd.sendChunk(pc, packet)
		case protocol.PacketManifestRequest:
			err = sd.sendManifest(pc)
		default:
			return errors.New("unknown request " + packet.Type)
		}
		if err != nil {
			return err
		}
	}
}

func (sd *Seeder) sendChunk(pc *PeerConn, packet *protocol.Packet) error {
	var req protocol.ChunkRequestPayload
	if err := protocol.DecodePayload(packet.Payload, &req); err != nil {
		return refuseChunk(pc, -1, "bad request")
	}

	m, ok := sd.store.GetManifest(pc.FileHash)
	if !ok {
		return refuseChunk(pc, req.ChunkIndex, "file no longer shared")
	}
	if req.ChunkIndex < 0 || req.ChunkIndex >= m.ChunkCount {
		return refuseChunk(pc, req.ChunkIndex, "chunk index out of range")
	}

	c, err := sd.store.ReadChunk(m.ChunkHashes[req.ChunkIndex], req.ChunkIndex)
	if err != nil {
		logx.Printf("[seeder] failed to read chunk %d: %v", req.ChunkIndex, err)
		return refuseChunk(pc, req.ChunkIndex, "chunk not available")
	}

	err = pc.Send(protocol.PacketChunkResponse, protocol.ChunkResponsePayload{
		ChunkIndex: req.ChunkIndex,
		Size:       len(c.Data),
	})
	if err != nil {
		return err
	}
	_, err = pc.session.Write(c.Data)
	return err
}

func refuseChunk(pc *PeerConn, index int, message string) error {
	return pc.Send(protocol.PacketChunkResponse, protocol.ChunkResponsePayload{
		ChunkIndex: index,
		Error:      message,
	})
}

func (sd *Seeder) sendManifest(pc *PeerConn) error {
	m, ok := sd.store.GetManifest(pc.FileHash)
	if !ok {
		return pc.Send(protocol.PacketManifestResponse, protocol.ManifestResponsePayload{
			Error: "file no longer shared",
		})
	}
	return pc.Send(protocol.PacketManifestResponse, protocol.ManifestResponsePayload{
		FileHash:    m.FileHash,
		Filename:    m.Filename,
		TotalSize:   m.TotalSize,
		ChunkSize:   m.ChunkSize,
		ChunkCount:  m.ChunkCount,
		ChunkHashes: m.ChunkHashes,
		IsArchive:   m.IsArchive,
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

// ActivePeers returns the number of peers connected after a handshake.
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
