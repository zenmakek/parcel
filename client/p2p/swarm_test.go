package p2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
)

func assemble(t *testing.T, s *store.Store, m *chunk.Manifest) []byte {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "out.bin")
	err := chunk.AssembleFile(m, dest, func(i int) (*chunk.Chunk, error) {
		return s.ReadChunk(m.ChunkHashes[i], i)
	})
	if err != nil {
		t.Fatalf("AssembleFile failed: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// peersOf returns a closed channel holding pcs.
func peersOf(pcs ...*PeerConn) <-chan *PeerConn {
	ch := make(chan *PeerConn, len(pcs))
	for _, pc := range pcs {
		ch <- pc
	}
	close(ch)
	return ch
}

func randomData(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// shareSized starts a seeder for data in chunks of chunkSize.
func shareSized(t *testing.T, data []byte, chunkSize int) (*Seeder, *chunk.Manifest, string) {
	t.Helper()
	s := newStore(t)
	m := share(t, s, data, chunkSize)
	sd, addr := seederFor(t, s)
	return sd, m, addr
}

// proxy forwards connections to target, delaying every byte by delay in
// each direction without limiting bandwidth, and counts the bytes target sends.
func proxy(t *testing.T, target string, delay time.Duration) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	sent := &atomic.Int64{}

	type packet struct {
		at   time.Time
		data []byte
	}
	pipe := func(dst, src net.Conn, count *atomic.Int64) {
		queue := make(chan packet, 4096)
		go func() {
			defer dst.Close()
			for p := range queue {
				time.Sleep(time.Until(p.at))
				if _, err := dst.Write(p.data); err != nil {
					return
				}
			}
		}()
		defer close(queue)
		for {
			b := make([]byte, 32*1024)
			n, err := src.Read(b)
			if n > 0 {
				if count != nil {
					count.Add(int64(n))
				}
				queue <- packet{time.Now().Add(delay), b[:n]}
			}
			if err != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			go pipe(s, c, nil)
			go pipe(c, s, sent)
		}
	}()
	return ln.Addr().String(), sent
}

func TestSwarmDownload(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abc"), 20)
	_, _, m, addr := startSeeder(t, data)

	s := newStore(t)
	var last Progress
	err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, addr, m.FileHash)), func(p Progress) { last = p })
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if got := assemble(t, s, m); !bytes.Equal(got, data) {
		t.Error("downloaded file differs")
	}
	if last.Chunks != m.ChunkCount || last.Bytes != m.TotalSize || last.Peers != 0 {
		t.Errorf("final progress %+v", last)
	}
}

func TestSwarmPipelinesRequests(t *testing.T) {
	data := randomData(t, 64*1024)
	_, m, addr := shareSized(t, data, 1024)
	far, _ := proxy(t, addr, 25*time.Millisecond) // 50 ms round trip

	start := time.Now()
	err := NewSwarm(m, newStore(t)).Download(context.Background(), peersOf(dial(t, far, m.FileHash)), nil)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	// one request at a time would need 64 round trips, over 3 seconds
	if took := time.Since(start); took > 1600*time.Millisecond {
		t.Errorf("64 chunks over a 50 ms link took %s", took)
	}
}

func TestSwarmSharesWorkBetweenPeers(t *testing.T) {
	data := randomData(t, 256*1024)
	_, m, addrA := shareSized(t, data, 1024)
	_, _, addrB := shareSized(t, data, 1024)
	near, fromNear := proxy(t, addrA, 0)
	far, fromFar := proxy(t, addrB, 30*time.Millisecond)

	s := newStore(t)
	err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, near, m.FileHash), dial(t, far, m.FileHash)), nil)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if !bytes.Equal(assemble(t, s, m), data) {
		t.Fatal("downloaded file differs")
	}
	if fromFar.Load() == 0 {
		t.Error("the second peer was never used")
	}
	if fromNear.Load() <= fromFar.Load() {
		t.Errorf("the faster peer sent less: %d vs %d bytes", fromNear.Load(), fromFar.Load())
	}
}

func TestSwarmAcceptsPeersThatJoinLater(t *testing.T) {
	data := randomData(t, 5000)
	_, m, addr := shareSized(t, data, 100)
	pc := dial(t, addr, m.FileHash)

	peers := make(chan *PeerConn)
	go func() {
		time.Sleep(100 * time.Millisecond)
		peers <- pc
		close(peers)
	}()
	if err := NewSwarm(m, newStore(t)).Download(context.Background(), peers, nil); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
}

func TestSwarmSurvivesLosingAPeer(t *testing.T) {
	data := randomData(t, 200*1024)
	doomed, m, addrA := shareSized(t, data, 1024)
	_, _, addrB := shareSized(t, data, 1024)
	slowA, _ := proxy(t, addrA, 5*time.Millisecond)
	slowB, _ := proxy(t, addrB, 5*time.Millisecond)

	s := newStore(t)
	var once sync.Once
	report := func(p Progress) {
		if p.Chunks >= 20 {
			once.Do(func() { go doomed.Stop() }) // the seeder quits halfway
		}
	}
	err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, slowA, m.FileHash), dial(t, slowB, m.FileHash)), report)
	if err != nil {
		t.Fatalf("Download failed after losing one of two peers: %v", err)
	}
	if !bytes.Equal(assemble(t, s, m), data) {
		t.Fatal("downloaded file differs")
	}
}

func TestSwarmCancelKeepsChunksAndResumes(t *testing.T) {
	data := randomData(t, 300*1024)
	_, m, addr := shareSized(t, data, 1024)
	slow, _ := proxy(t, addr, 10*time.Millisecond)
	s := newStore(t)

	ctx, cancel := context.WithCancel(context.Background())
	report := func(p Progress) {
		if p.Chunks >= 50 {
			cancel()
		}
	}
	start := time.Now()
	err := NewSwarm(m, s).Download(ctx, peersOf(dial(t, slow, m.FileHash)), report)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("cancelling took %s", took)
	}
	kept := len(s.HaveChunks(m))
	if kept < 50 || kept == m.ChunkCount {
		t.Fatalf("kept %d of %d chunks", kept, m.ChunkCount)
	}

	var first *Progress
	report = func(p Progress) {
		if first == nil {
			first = &p
		}
	}
	if err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, addr, m.FileHash)), report); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if first == nil || first.Chunks != kept {
		t.Errorf("resume started from %+v, expected %d chunks", first, kept)
	}
	if !bytes.Equal(assemble(t, s, m), data) {
		t.Fatal("resumed file differs")
	}
}

func TestSwarmWithoutPeers(t *testing.T) {
	_, m, _ := shareSized(t, []byte("data"), 2)
	err := NewSwarm(m, newStore(t)).Download(context.Background(), peersOf(), nil)
	if !errors.Is(err, ErrNoPeers) {
		t.Fatalf("expected ErrNoPeers, got %v", err)
	}
}

func TestSwarmSkipsPeerWithMissingChunks(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abc"), 20)
	_, _, m, fullAddr := startSeeder(t, data)

	// the second peer still lists the file but its chunks were deleted
	dir := t.TempDir()
	partial, err := store.NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	share(t, partial, data, 10)
	for _, h := range m.ChunkHashes {
		os.Remove(filepath.Join(dir, "chunks", h+".chunk"))
	}
	_, partialAddr := seederFor(t, partial)

	s := newStore(t)
	start := time.Now()
	err = NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, partialAddr, m.FileHash), dial(t, fullAddr, m.FileHash)), nil)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("download waited for a timeout: %s", took)
	}
	if !bytes.Equal(assemble(t, s, m), data) {
		t.Fatal("downloaded file differs")
	}
}

func TestSwarmStopsWhenChunksCannotBeSaved(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 30)
	_, _, m, addr1 := startSeeder(t, data)
	_, _, _, addr2 := startSeeder(t, data)

	// a file where the chunk folder should be makes every save fail
	dir := t.TempDir()
	s, err := store.NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	chunks := filepath.Join(dir, "chunks")
	if err := os.RemoveAll(chunks); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chunks, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	err = NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, addr1, m.FileHash), dial(t, addr2, m.FileHash)), nil)
	if !errors.Is(err, errStore) {
		t.Fatalf("expected a save error, got %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("download waited for a timeout: %s", took)
	}
}

func TestSwarmRejectsBadData(t *testing.T) {
	data := []byte("the real contents of this file")
	_, _, m, goodAddr := startSeeder(t, data)

	// a seeder whose manifest for the same file points at other bytes
	liar := newStore(t)
	fake := share(t, liar, bytes.Repeat([]byte("x"), len(data)), 10)
	lie := *m
	lie.ChunkHashes = fake.ChunkHashes
	liar.WriteManifest(&lie)
	liar.MarkComplete(lie.FileHash)
	_, liarAddr := seederFor(t, liar)

	s := newStore(t)
	err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, liarAddr, m.FileHash)), nil)
	if !errors.Is(err, ErrNoPeers) {
		t.Fatalf("expected ErrNoPeers with only a lying peer, got %v", err)
	}
	if len(s.HaveChunks(m)) != 0 {
		t.Error("bad chunks were stored")
	}

	err = NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, liarAddr, m.FileHash), dial(t, goodAddr, m.FileHash)), nil)
	if err != nil {
		t.Fatalf("Download failed despite a good peer: %v", err)
	}
	if got := assemble(t, s, m); !bytes.Equal(got, data) {
		t.Error("downloaded file differs")
	}
}

func TestSwarmFetchesRepeatedChunksOnce(t *testing.T) {
	data := bytes.Repeat(randomData(t, 1024), 100) // like a disk image full of zeros
	_, m, addr := shareSized(t, data, 1024)
	counted, sent := proxy(t, addr, 0)

	s := newStore(t)
	if err := NewSwarm(m, s).Download(context.Background(), peersOf(dial(t, counted, m.FileHash)), nil); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if !bytes.Equal(assemble(t, s, m), data) {
		t.Fatal("downloaded file differs")
	}
	if sent.Load() > 4000 {
		t.Errorf("fetched %d bytes for one distinct 1 KB chunk", sent.Load())
	}
}

func TestSwarmRejectsInvalidManifest(t *testing.T) {
	m := &chunk.Manifest{
		FileHash:    hash.HashBytes([]byte("x")),
		TotalSize:   10,
		ChunkSize:   10,
		ChunkCount:  1,
		ChunkHashes: []string{"../../evil"},
	}
	if err := NewSwarm(m, newStore(t)).Download(context.Background(), peersOf(), nil); err == nil {
		t.Fatal("expected an error")
	}
}
