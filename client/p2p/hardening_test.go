package p2p

import (
	"bytes"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.NewAt(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	return s
}

// startSeeder serves data in 10-byte chunks and returns the seeder,
// its store, the file's manifest and the address to dial.
func startSeeder(t *testing.T, data []byte) (*Seeder, *store.Store, *chunk.Manifest, string) {
	t.Helper()
	s := newStore(t)
	m, err := chunk.Split(bytes.NewReader(data), 10, s.WriteChunk)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	m.Filename = "test.bin"
	if err := s.WriteManifest(m); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}

	sd, err := NewSeeder("0", s, makeIdentity(t))
	if err != nil {
		t.Fatalf("NewSeeder failed: %v", err)
	}
	sd.Start()
	t.Cleanup(sd.Stop)

	_, port, _ := net.SplitHostPort(sd.listener.Address())
	return sd, s, m, "127.0.0.1:" + port
}

func dial(t *testing.T, addr string) *PeerConn {
	t.Helper()
	pc, err := Dial(addr, makeIdentity(t))
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	t.Cleanup(pc.Close)
	pc.conn.SetDeadline(time.Now().Add(5 * time.Second))
	return pc
}

func TestSeederRefusesBadRequests(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("some file contents"))
	pc := dial(t, addr)

	tests := []struct {
		name, packetType string
		payload          any
	}{
		{"negative index", protocol.PacketChunkRequest, protocol.ChunkRequestPayload{FileHash: m.FileHash, ChunkIndex: -1}},
		{"index too high", protocol.PacketChunkRequest, protocol.ChunkRequestPayload{FileHash: m.FileHash, ChunkIndex: 99}},
		{"short hash", protocol.PacketChunkRequest, protocol.ChunkRequestPayload{FileHash: "ab"}},
		{"unknown manifest", protocol.PacketManifestRequest, protocol.ManifestRequestPayload{FileHash: "ab"}},
		{"unknown bitfield", protocol.PacketBitfield, protocol.BitfieldPayload{FileHash: "ab"}},
		{"wrong payload type", protocol.PacketChunkRequest, "text"},
	}
	for _, tt := range tests {
		if err := pc.Send(tt.packetType, tt.payload); err != nil {
			t.Fatalf("%s: send failed: %v", tt.name, err)
		}
		reply, err := pc.Receive()
		if err != nil {
			t.Fatalf("%s: no reply: %v", tt.name, err)
		}
		if reply.Type != protocol.PacketTransferError {
			t.Errorf("%s: expected TRANSFER_ERROR got %s", tt.name, reply.Type)
		}
	}
}

func TestSilentClientDoesNotBlockOthers(t *testing.T) {
	_, _, _, addr := startSeeder(t, []byte("data"))

	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer silent.Close()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	dial(t, addr)
	if took := time.Since(start); took > handshakeTimeout/2 {
		t.Errorf("second client waited %s", took)
	}
}

func TestSeederConnectionLimit(t *testing.T) {
	sd, _, _, _ := startSeeder(t, []byte("data"))
	for i := 0; i < maxSeederConns; i++ {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		if !sd.track(a) {
			t.Fatalf("connection %d was refused", i)
		}
	}
	extra, other := net.Pipe()
	defer extra.Close()
	defer other.Close()
	if sd.track(extra) {
		t.Error("expected the connection over the limit to be refused")
	}
}

func TestSeederTracksSamePeerTwice(t *testing.T) {
	sd, _, _, addr := startSeeder(t, []byte("data"))
	id := makeIdentity(t)

	first, err := Dial(addr, id)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Dial(addr, id)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	waitForPeers(t, sd, 2)
	first.Close()
	waitForPeers(t, sd, 1)

	sd.Stop()
	sd.Stop() // must not panic
	second.conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := second.Receive(); err == nil {
		t.Error("Stop should close every connection")
	}
}

func waitForPeers(t *testing.T, sd *Seeder, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for sd.ActivePeers() != want {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d active peers, got %d", want, sd.ActivePeers())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSwarmEndToEndSkipsPeerWithMissingChunks(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abc"), 20)
	_, _, m, fullAddr := startSeeder(t, data)
	_, partial, _, partialAddr := startSeeder(t, data)

	// the second peer knows the file but has lost its chunks
	if err := partial.DeleteChunks(m); err != nil {
		t.Fatal(err)
	}
	if err := partial.WriteManifest(m); err != nil {
		t.Fatal(err)
	}

	s := newStore(t)
	sw := NewSwarm(m, s, makeIdentity(t))
	defer sw.Close()
	sw.AddPeer(dial(t, partialAddr))
	sw.AddPeer(dial(t, fullAddr))

	start := time.Now()
	if err := sw.Download(); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("download waited for a timeout: %s", took)
	}
	if len(sw.peers) != 2 {
		t.Error("a peer that only refuses requests should stay connected")
	}

	dest := filepath.Join(t.TempDir(), "out.bin")
	err := chunk.AssembleFile(m, dest, func(i int) (*chunk.Chunk, error) {
		return s.ReadChunk(m.ChunkHashes[i], i)
	})
	if err != nil {
		t.Fatalf("AssembleFile failed: %v", err)
	}
}

func TestSwarmDropsPeerSendingBadData(t *testing.T) {
	data := []byte("the real contents of this file")
	_, _, m, goodAddr := startSeeder(t, data)

	// serves wrong bytes for every chunk
	bad := make([]*chunk.Chunk, m.ChunkCount)
	for i := range bad {
		bad[i] = &chunk.Chunk{Index: i, Hash: m.ChunkHashes[i], Data: []byte("evil")}
	}
	mockSeeder(t, "19030", bad, m, makeIdentity(t))

	sw := NewSwarm(m, newStore(t), makeIdentity(t))
	defer sw.Close()
	sw.AddPeer(dial(t, "127.0.0.1:19030"))
	if err := sw.Download(); err == nil {
		t.Fatal("expected failure with only a bad peer")
	}
	if len(sw.peers) != 0 {
		t.Error("bad peer was kept")
	}

	sw.AddPeer(dial(t, "127.0.0.1:19030"))
	sw.AddPeer(dial(t, goodAddr))
	if err := sw.Download(); err != nil {
		t.Fatalf("Download failed despite a good peer: %v", err)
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
	if err := NewSwarm(m, newStore(t), makeIdentity(t)).Download(); err == nil {
		t.Fatal("expected an error")
	}
}
