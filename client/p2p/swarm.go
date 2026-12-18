package p2p

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
)

// pipelineDepth is how many chunk requests each peer has in flight, so a
// distant peer is not idle while a request crosses the network.
const pipelineDepth = 8

var (
	// ErrNoPeers means every peer failed and no more are coming.
	ErrNoPeers = errors.New("no peers left to download from")
	// errStore means a chunk could not be saved, which no peer can fix.
	errStore = errors.New("failed to save chunk")
)

// Progress describes a download.
type Progress struct {
	Chunks, TotalChunks int
	Bytes, TotalBytes   int64
	Peers, Relayed      int
}

// Swarm downloads the chunks of one file from any number of peers.
type Swarm struct {
	manifest *chunk.Manifest
	store    *store.Store

	// set up by each Download
	work     chan int         // chunks nobody is fetching
	finished chan struct{}    // closed once every chunk is stored
	same     map[string][]int // chunk hash → every index with that content
	report   func(Progress)

	mu       sync.Mutex
	progress Progress
	left     int // distinct chunks not yet stored
	reportMu sync.Mutex
}

// NewSwarm prepares a download of m into s.
func NewSwarm(m *chunk.Manifest, s *store.Store) *Swarm {
	return &Swarm{manifest: m, store: s}
}

// Download fetches every missing chunk from the peers that arrive on
// peers, which may come and go while it runs. Each peer keeps several
// requests in flight and takes new chunks from a shared queue, so fast
// peers do more; a failed peer's chunks go back in the queue. report, if
// not nil, is called after every chunk and change of peers.
//
// Download closes every peer it receives. It returns nil once all chunks
// are stored, ErrNoPeers when peers is closed and every peer has failed,
// or ctx's error when cancelled. Stored chunks stay in the store, so a
// later call resumes. After it returns it reads no more from peers, so
// the sender must stop, for example on a context the caller cancels.
func (sw *Swarm) Download(ctx context.Context, peers <-chan *PeerConn, report func(Progress)) error {
	if err := sw.manifest.Validate(); err != nil {
		return err
	}
	sw.prepare(report)
	sw.emit()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	exits := make(chan error)
	active := 0
	finished, done := sw.finished, ctx.Done()
	var lastErr error

	for {
		if active == 0 {
			switch {
			case sw.isFinished():
				logx.Printf("[swarm] all %d chunks of %s stored", sw.manifest.ChunkCount, hash.Short(sw.manifest.FileHash))
				return nil
			case ctx.Err() != nil:
				return ctx.Err()
			case peers == nil:
				if lastErr == nil {
					return ErrNoPeers
				}
				return fmt.Errorf("%w (last error: %v)", ErrNoPeers, lastErr)
			}
		}

		select {
		case pc, ok := <-peers:
			if !ok {
				peers = nil
				continue
			}
			if sw.isFinished() || ctx.Err() != nil {
				pc.Close()
				continue
			}
			active++
			sw.peerJoined(pc)
			go func() { exits <- sw.runPeer(ctx, pc) }()

		case err := <-exits:
			active--
			if errors.Is(err, errStore) {
				cancel() // every other peer stops too
				for ; active > 0; active-- {
					<-exits
				}
				return err
			}
			if err != nil {
				logx.Printf("[swarm] %v", err)
				lastErr = err
			}

		case <-finished:
			finished = nil // workers stop by themselves; wait for them

		case <-done:
			done = nil // closing the connections stops the workers
		}
	}
}

// prepare queues one index for each distinct chunk not yet in the store.
func (sw *Swarm) prepare(report func(Progress)) {
	m := sw.manifest
	have := sw.store.HaveChunks(m)

	sw.same = make(map[string][]int)
	for i, h := range m.ChunkHashes {
		sw.same[h] = append(sw.same[h], i)
	}

	var queue []int
	p := Progress{TotalChunks: m.ChunkCount, TotalBytes: m.TotalSize}
	for i, h := range m.ChunkHashes {
		if have[i] {
			p.Chunks++
			p.Bytes += int64(m.ChunkLen(i))
		} else if sw.same[h][0] == i {
			queue = append(queue, i)
		}
	}

	sw.work = make(chan int, len(queue))
	for _, i := range queue {
		sw.work <- i
	}
	sw.finished = make(chan struct{})
	if len(queue) == 0 {
		close(sw.finished)
	}

	sw.mu.Lock()
	sw.progress = p
	sw.left = len(queue)
	sw.report = report
	sw.mu.Unlock()
	logx.Printf("[swarm] %s: %d of %d chunks to fetch", hash.Short(m.FileHash), len(queue), m.ChunkCount)
}

// runPeer fetches chunks from one peer until there are none left or the
// peer fails. Requests go out ahead of the replies, which arrive in order,
// and a chunk frees its request slot before it is saved, so the peer can
// read the next chunk from its disk meanwhile.
func (sw *Swarm) runPeer(ctx context.Context, pc *PeerConn) error {
	defer sw.peerLeft(pc)
	defer pc.Close()
	stopClosing := context.AfterFunc(ctx, pc.Close)
	defer stopClosing()

	slots := make(chan struct{}, pipelineDepth)
	inflight := make(chan int, pipelineDepth)
	stop := make(chan struct{})
	go sw.sendRequests(ctx, pc, slots, inflight, stop)

	for index := range inflight {
		data, err := sw.fetch(pc, index)
		if err == nil {
			<-slots
			err = sw.save(index, data)
		}
		if err != nil {
			// hand back this chunk and every request still outstanding
			sw.giveBack(index)
			close(stop)
			pc.Close()
			for index := range inflight {
				sw.giveBack(index)
			}
			if errors.Is(err, errStore) {
				return err
			}
			return fmt.Errorf("peer %s: %w", hash.Short(pc.RemotePeerID), err)
		}
	}
	return nil
}

// sendRequests keeps up to pipelineDepth requests outstanding. Closing
// inflight tells runPeer no more replies are coming.
func (sw *Swarm) sendRequests(ctx context.Context, pc *PeerConn, slots chan struct{}, inflight chan<- int, stop <-chan struct{}) {
	defer close(inflight)
	for {
		select {
		case slots <- struct{}{}:
		case <-stop:
			return
		case <-sw.finished:
			return
		case <-ctx.Done():
			return
		}

		var index int
		select {
		case index = <-sw.work:
		case <-stop:
			return
		case <-sw.finished:
			return
		case <-ctx.Done():
			return
		}

		inflight <- index // never blocks: slots allow at most pipelineDepth
		if err := pc.RequestChunk(index); err != nil {
			pc.Close() // runPeer then fails and hands the chunks back
			return
		}
	}
}

// fetch reads the reply for one chunk and checks it against the manifest.
func (sw *Swarm) fetch(pc *PeerConn, index int) ([]byte, error) {
	data, err := pc.ReadChunk(index, sw.manifest.ChunkLen(index))
	if err != nil {
		return nil, err
	}
	if err := sw.manifest.VerifyChunk(index, data); err != nil {
		return nil, err
	}
	return data, nil
}

// save stores a checked chunk and counts it.
func (sw *Swarm) save(index int, data []byte) error {
	chunkHash := sw.manifest.ChunkHashes[index]
	err := sw.store.WriteChunk(&chunk.Chunk{Index: index, Hash: chunkHash, Data: data, Size: len(data)})
	if err != nil {
		return fmt.Errorf("%w: %v", errStore, err)
	}

	sw.mu.Lock()
	n := len(sw.same[chunkHash])
	sw.progress.Chunks += n
	sw.progress.Bytes += int64(n) * int64(len(data))
	sw.left--
	if sw.left == 0 {
		close(sw.finished)
	}
	sw.mu.Unlock()
	sw.emit()
	return nil
}

func (sw *Swarm) giveBack(index int) {
	sw.work <- index // has room: each chunk is in the queue or with one peer
}

func (sw *Swarm) isFinished() bool {
	select {
	case <-sw.finished:
		return true
	default:
		return false
	}
}

func (sw *Swarm) peerJoined(pc *PeerConn) {
	sw.mu.Lock()
	sw.progress.Peers++
	if pc.Relayed {
		sw.progress.Relayed++
	}
	sw.mu.Unlock()
	logx.Printf("[swarm] downloading from %s (relayed: %v)", hash.Short(pc.RemotePeerID), pc.Relayed)
	sw.emit()
}

func (sw *Swarm) peerLeft(pc *PeerConn) {
	sw.mu.Lock()
	sw.progress.Peers--
	if pc.Relayed {
		sw.progress.Relayed--
	}
	sw.mu.Unlock()
	sw.emit()
}

// emit reports the current progress, one call at a time.
func (sw *Swarm) emit() {
	sw.reportMu.Lock()
	defer sw.reportMu.Unlock()
	sw.mu.Lock()
	p, report := sw.progress, sw.report
	sw.mu.Unlock()
	if report != nil {
		report(p)
	}
}
