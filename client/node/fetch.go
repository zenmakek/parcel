package node

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/archive"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/p2p"
	"github.com/zenmakek/parcel/client/tracker"
	"github.com/zenmakek/parcel/client/transfer"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	maxPeers  = 8 // peers connected to at once
	maxStalls = 3 // attempts in a row that get nothing before giving up
)

// Tests shorten these.
var (
	directTimeout = 3 * time.Second // before trying the relay
	retryDelay    = 2 * time.Second // between attempts
)

// Fetch downloads the file a code names, saves it in the downloads folder
// and starts sharing it. It returns the path of the saved file, or of the
// folder a shared folder was unpacked into. Downloaded chunks are kept if
// it fails or ctx is cancelled, so calling it again resumes. report, if
// not nil, is called from one goroutine at a time.
func (n *Node) Fetch(ctx context.Context, code string, report func(Progress)) (string, error) {
	fileHash, err := ParseCode(code)
	if err != nil {
		return "", err
	}
	ctx, cancel := n.bind(ctx)
	defer cancel()

	f := &fetch{
		n:        n,
		fileHash: fileHash,
		lookupID: protocol.LookupID(fileHash),
		report:   report,
		skip:     map[string]bool{n.id.PeerID: true},
	}
	f.manifest, _ = n.store.GetManifest(fileHash)
	return f.run(ctx)
}

// fetch is one call to Fetch.
type fetch struct {
	n        *Node
	fileHash string
	lookupID string
	report   func(Progress)
	manifest *chunk.Manifest // nil until known
	source   string          // the peer that sent manifest, if this call fetched it
	skip     map[string]bool // peers not to use: this client, and any that lied
}

// run downloads until the store has every chunk, then saves the file. It
// gives up after maxStalls attempts in a row that get nothing new.
func (f *fetch) run(ctx context.Context) (string, error) {
	var lastErr error
	for attempt, stalls := 0, 0; ; attempt++ {
		if f.manifest != nil && f.n.store.IsComplete(f.manifest) {
			path, err := f.save()
			switch {
			case err == nil:
				return path, nil
			case errors.Is(err, chunk.ErrWrongFile):
				f.discard()
			case f.n.store.IsComplete(f.manifest):
				return "", err
			} // otherwise a damaged chunk was deleted: download it again
			continue
		}
		if stalls == maxStalls {
			return "", lastErr
		}
		if attempt > 0 {
			if err := sleep(ctx, retryDelay); err != nil {
				return "", err
			}
		}

		got, err := f.attempt(ctx)
		switch {
		case err == nil:
			continue
		case ctx.Err() != nil:
			return "", ctx.Err()
		case errors.Is(err, ErrPeersFailed):
		case attempt > 0 && (errors.Is(err, ErrNoSources) || errors.Is(err, ErrServerUnreachable)):
		default:
			return "", err
		}
		lastErr = err
		if got {
			stalls = 0
		} else {
			stalls++
			f.manifest = nil // fetch it again, in case the saved one is false
		}
	}
}

// attempt looks up peers and downloads from them until the store has
// every chunk or every peer is lost. got says whether it got anything new:
// the manifest or a chunk.
func (f *fetch) attempt(ctx context.Context) (got bool, err error) {
	f.emit(Progress{Stage: Finding})
	peers, err := f.lookup(ctx)
	if err != nil {
		return false, err
	}
	if len(peers) == 0 {
		return false, ErrNoSources
	}

	f.emit(Progress{Stage: Connecting})
	ctx, cancel := context.WithCancel(ctx)
	conns := make(chan *p2p.PeerConn, len(peers)) // room for one from each peer
	dialed := f.connectAll(ctx, peers, conns)
	defer func() {
		cancel()
		<-dialed
		closeLeft(conns)
	}()

	if f.manifest == nil {
		pc, err := f.fetchManifest(ctx, conns, dialed)
		if err != nil {
			return false, err
		}
		got = true
		conns <- pc // there is room, since it came out of conns
	}
	go func() {
		<-dialed
		close(conns) // so the swarm knows no more peers are coming
	}()

	first, last := -1, 0
	err = p2p.NewSwarm(f.manifest, f.n.store).Download(ctx, conns, func(p p2p.Progress) {
		if first < 0 {
			first = p.Chunks
		}
		last = p.Chunks
		f.emit(Progress{Stage: Downloading, Bytes: p.Bytes, TotalBytes: p.TotalBytes, Peers: p.Peers, Relayed: p.Relayed})
	})
	if errors.Is(err, p2p.ErrNoPeers) {
		err = fmt.Errorf("%w: %v", ErrPeersFailed, err)
	}
	return got || last > first, err
}

// lookup asks the server who shares the file. It leaves out peers to
// skip, and returns at most maxPeers in random order to spread the load.
func (f *fetch) lookup(ctx context.Context) ([]tracker.Peer, error) {
	found, err := tracker.Lookup(ctx, f.n.cfg.TrackerAddr, f.lookupID)
	if err != nil {
		return nil, err
	}
	var peers []tracker.Peer
	for _, p := range found {
		if !f.skip[p.PeerID] {
			peers = append(peers, p)
		}
	}
	rand.Shuffle(len(peers), func(i, j int) { peers[i], peers[j] = peers[j], peers[i] })
	return peers[:min(len(peers), maxPeers)], nil
}

// connectAll connects to every peer at once, sending each connection to
// conns, which must have room for them all. The returned channel is
// closed once every attempt has ended.
func (f *fetch) connectAll(ctx context.Context, peers []tracker.Peer, conns chan<- *p2p.PeerConn) <-chan struct{} {
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if pc := f.connect(ctx, p); pc != nil {
				conns <- pc
			}
		}()
	}
	dialed := make(chan struct{})
	go func() {
		wg.Wait()
		close(dialed)
	}()
	return dialed
}

// connect opens an encrypted connection to p: directly if one of its
// addresses answers within directTimeout, and through the relay if not.
// It returns nil if neither works.
func (f *fetch) connect(ctx context.Context, p tracker.Peer) *p2p.PeerConn {
	if !f.n.cfg.ForceRelay {
		if pc := f.direct(ctx, p); pc != nil {
			return pc
		}
	}
	conn, err := p2p.DialRelay(ctx, f.n.cfg.RelayAddr, p.PeerID, f.lookupID)
	if err == nil {
		var pc *p2p.PeerConn
		if pc, err = f.open(ctx, conn, p.PeerID); err == nil {
			pc.Relayed = true
			return pc
		}
	}
	if ctx.Err() == nil {
		logx.Printf("[node] can't reach peer %s: %v", hash.Short(p.PeerID), err)
	}
	return nil
}

// direct tries every address of p at once, and keeps the first connection
// that works.
func (f *fetch) direct(ctx context.Context, p tracker.Peer) *p2p.PeerConn {
	ctx, cancel := context.WithTimeout(ctx, directTimeout)
	defer cancel()

	opened := make(chan *p2p.PeerConn, len(p.Addrs))
	for _, addr := range p.Addrs {
		go func() {
			var d net.Dialer
			conn, err := d.DialContext(ctx, "tcp", addr)
			if err != nil {
				opened <- nil
				return
			}
			pc, _ := f.open(ctx, conn, p.PeerID)
			opened <- pc
		}()
	}

	var first *p2p.PeerConn
	for range p.Addrs {
		pc := <-opened
		switch {
		case pc == nil:
		case first == nil:
			first = pc
			cancel() // stop the other attempts
		default:
			pc.Close()
		}
	}
	return first
}

// open runs the handshake on conn, which is closed if ctx ends first.
func (f *fetch) open(ctx context.Context, conn net.Conn, peerID string) (*p2p.PeerConn, error) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	pc, err := p2p.Open(conn, f.n.id, f.fileHash, peerID)
	if !stop() {
		if err == nil {
			pc.Close()
		}
		return nil, ctx.Err()
	}
	return pc, err
}

// fetchManifest asks each new connection for the manifest until one sends
// a valid one. It saves the manifest and returns that connection.
func (f *fetch) fetchManifest(ctx context.Context, conns <-chan *p2p.PeerConn, dialed <-chan struct{}) (*p2p.PeerConn, error) {
	var lastErr error
	for {
		var pc *p2p.PeerConn
		select {
		case pc = <-conns:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-dialed:
			select {
			case pc = <-conns: // it arrived just before
			default:
				if lastErr == nil {
					return nil, ErrPeersFailed
				}
				return nil, fmt.Errorf("%w: %v", ErrPeersFailed, lastErr)
			}
		}

		stop := context.AfterFunc(ctx, pc.Close)
		m, err := p2p.FetchManifest(pc)
		stop()
		if err != nil {
			pc.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("peer %s: %w", hash.Short(pc.RemotePeerID), err)
			logx.Printf("[node] %v", lastErr)
			continue
		}
		if err := f.n.store.WriteManifest(m); err != nil {
			pc.Close()
			return nil, err
		}
		f.manifest, f.source = m, pc.RemotePeerID
		return pc, nil
	}
}

// save writes the file from the store into the downloads folder, under a
// name nothing there has yet. A shared folder is unpacked into a new
// folder.
func (f *fetch) save() (string, error) {
	m := f.manifest
	f.emit(Progress{Stage: Saving, Bytes: m.TotalSize})
	dir := f.n.cfg.Downloads
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", dir, err)
	}

	if !m.IsArchive {
		claim, err := transfer.CreateUnique(dir, m.Filename)
		if err != nil {
			return "", err
		}
		claim.Close()
		if err := f.assemble(claim.Name()); err != nil {
			os.Remove(claim.Name())
			return "", err
		}
		return claim.Name(), nil
	}

	tmp, err := os.CreateTemp(dir, ".parcel-*.tar.gz")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := f.assemble(tmp.Name()); err != nil {
		return "", err
	}
	folder, err := transfer.MkdirUnique(dir, displayName(m))
	if err != nil {
		return "", err
	}
	if _, err := archive.ExtractArchive(tmp.Name(), folder); err != nil {
		os.RemoveAll(folder)
		return "", fmt.Errorf("failed to unpack the folder: %w", err)
	}
	return folder, nil
}

// assemble writes the file to dest, checking it against the file hash.
// Once it matches, the file is marked complete and shared.
func (f *fetch) assemble(dest string) error {
	m := f.manifest
	err := chunk.AssembleFile(m, dest, func(i int) (*chunk.Chunk, error) {
		return f.n.store.ReadChunk(m.ChunkHashes[i], i)
	})
	if err != nil {
		return err
	}
	if err := f.n.store.MarkComplete(m.FileHash); err != nil {
		logx.Printf("[node] can't share %s: %v", hash.Short(m.FileHash), err)
		return nil
	}
	f.n.tracker.Announce(f.lookupID)
	return nil
}

// discard deletes a manifest whose file did not match its hash, with its
// chunks, and stops using the peer that sent it.
func (f *fetch) discard() {
	logx.Printf("[node] %s: the manifest was false, starting again", hash.Short(f.fileHash))
	if err := f.n.store.DeleteChunks(f.manifest); err != nil {
		logx.Printf("[node] %v", err)
	}
	if f.source != "" {
		f.skip[f.source] = true
	}
	f.manifest, f.source = nil, ""
}

// emit reports p, with the file's name and size once they are known.
func (f *fetch) emit(p Progress) {
	if f.report == nil {
		return
	}
	if m := f.manifest; m != nil {
		p.Name, p.Folder, p.TotalBytes = displayName(m), m.IsArchive, m.TotalSize
	}
	f.report(p)
}

// closeLeft closes the connections nobody took from conns.
func closeLeft(conns chan *p2p.PeerConn) {
	for {
		select {
		case pc, ok := <-conns:
			if !ok {
				return
			}
			pc.Close()
		default:
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
