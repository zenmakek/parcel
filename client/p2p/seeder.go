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

// reply is one answer to a request. Replies are written in request order,
// each once it is ready.
type reply struct {
	ready  chan struct{}
	packet string
	header any
	data   []byte // raw chunk bytes that follow the header
}

// readAheadBytes is roughly how much chunk data each peer may have loaded
// but not yet sent.
const readAheadBytes = 2 * 1024 * 1024

// servePeer answers requests until the peer goes quiet, leaves or breaks
// the protocol. Chunks for requests already waiting are read from disk at
// the same time, which hides slow first reads such as virus scans of new
// files, while replies still go out in request order.
func (sd *Seeder) servePeer(pc *PeerConn) error {
	depth := pipelineDepth
	if m, ok := sd.store.GetManifest(pc.FileHash); ok {
		depth = max(2, min(pipelineDepth, readAheadBytes/m.ChunkSize))
	}
	replies := make(chan *reply, depth)
	written := make(chan error, 1)
	go func() { written <- writeReplies(pc, replies) }()

	err := sd.readRequests(pc, replies)
	close(replies)
	pc.Close()
	if werr := <-written; werr != nil && err == nil {
		err = werr
	}
	return err
}

func (sd *Seeder) readRequests(pc *PeerConn, replies chan<- *reply) error {
	for {
		pc.session.SetReadDeadline(time.Now().Add(seederIdleTimeout))
		packet, err := pc.Receive(protocol.MaxRequestLine)
		if err != nil {
			return err
		}

		switch packet.Type {
		case protocol.PacketChunkRequest:
			// queue first, so at most depth+1 chunks are held in memory
			r := &reply{ready: make(chan struct{}), packet: protocol.PacketChunkResponse}
			replies <- r
			go func() {
				sd.loadChunk(pc.FileHash, packet, r)
				close(r.ready)
			}()
		case protocol.PacketManifestRequest:
			replies <- sd.manifestReply(pc.FileHash)
		default:
			return errors.New("unknown request " + packet.Type)
		}
	}
}

// writeReplies sends replies in order. After a failed write it closes the
// connection, which stops the request reader, and drains the rest.
func writeReplies(pc *PeerConn, replies <-chan *reply) error {
	var err error
	for r := range replies {
		<-r.ready
		if err != nil {
			continue
		}
		pc.session.SetWriteDeadline(time.Now().Add(seederSendTimeout))
		err = pc.Send(r.packet, r.header)
		if err == nil && r.data != nil {
			_, err = pc.session.Write(r.data)
		}
		if err != nil {
			pc.Close()
		}
	}
	return err
}

// loadChunk fills r with the requested chunk, or with a refusal.
func (sd *Seeder) loadChunk(fileHash string, packet *protocol.Packet, r *reply) {
	var req protocol.ChunkRequestPayload
	if err := protocol.DecodePayload(packet.Payload, &req); err != nil {
		r.header = protocol.ChunkResponsePayload{ChunkIndex: -1, Error: "bad request"}
		return
	}
	refuse := func(message string) {
		r.header = protocol.ChunkResponsePayload{ChunkIndex: req.ChunkIndex, Error: message}
	}

	m, ok := sd.store.GetManifest(fileHash)
	if !ok {
		refuse("file no longer shared")
		return
	}
	if req.ChunkIndex < 0 || req.ChunkIndex >= m.ChunkCount {
		refuse("chunk index out of range")
		return
	}
	c, err := sd.store.ReadChunk(m.ChunkHashes[req.ChunkIndex], req.ChunkIndex)
	if err != nil {
		logx.Printf("[seeder] failed to read chunk %d: %v", req.ChunkIndex, err)
		refuse("chunk not available")
		return
	}
	r.header = protocol.ChunkResponsePayload{ChunkIndex: req.ChunkIndex, Size: len(c.Data)}
	r.data = c.Data
}

func (sd *Seeder) manifestReply(fileHash string) *reply {
	r := &reply{ready: make(chan struct{}), packet: protocol.PacketManifestResponse}
	close(r.ready)
	m, ok := sd.store.GetManifest(fileHash)
	if !ok {
		r.header = protocol.ManifestResponsePayload{Error: "file no longer shared"}
		return r
	}
	r.header = protocol.ManifestResponsePayload{
		FileHash:    m.FileHash,
		Filename:    m.Filename,
		TotalSize:   m.TotalSize,
		ChunkSize:   m.ChunkSize,
		ChunkCount:  m.ChunkCount,
		ChunkHashes: m.ChunkHashes,
		IsArchive:   m.IsArchive,
	}
	return r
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
