package p2p

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/protocol"
)

func TestSeederServesManifest(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("a file that spans several chunks"))
	pc := dial(t, addr, m.FileHash)

	if err := pc.Send(protocol.PacketManifestRequest, protocol.ManifestRequestPayload{}); err != nil {
		t.Fatal(err)
	}
	packet, err := pc.Receive(protocol.MaxPeerLine)
	if err != nil {
		t.Fatalf("no manifest: %v", err)
	}
	var resp protocol.ManifestResponsePayload
	protocol.DecodePayload(packet.Payload, &resp)
	if resp.FileHash != m.FileHash || resp.ChunkCount != m.ChunkCount || resp.Filename != "test.bin" {
		t.Errorf("unexpected manifest %+v", resp)
	}
}

func TestSeederAnswersPipelinedRequestsInOrder(t *testing.T) {
	data := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	_, _, m, addr := startSeeder(t, data)
	pc := dial(t, addr, m.FileHash)

	order := []int{3, 0, 2, 1}
	for _, i := range order {
		if err := pc.RequestChunk(i); err != nil {
			t.Fatal(err)
		}
	}
	for _, i := range order {
		got, err := pc.ReadChunk(i, m.ChunkLen(i))
		if err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
		if want := data[i*10 : i*10+m.ChunkLen(i)]; !bytes.Equal(got, want) {
			t.Errorf("chunk %d = %q, want %q", i, got, want)
		}
	}
}

func TestSeederRefusesBadRequests(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("some file contents"))
	pc := dial(t, addr, m.FileHash)

	for _, payload := range []any{
		protocol.ChunkRequestPayload{ChunkIndex: -1},
		protocol.ChunkRequestPayload{ChunkIndex: 99},
		"not a request",
	} {
		pc.Send(protocol.PacketChunkRequest, payload)
		packet, err := pc.Receive(protocol.MaxRequestLine)
		if err != nil {
			t.Fatalf("%v: no reply: %v", payload, err)
		}
		var resp protocol.ChunkResponsePayload
		protocol.DecodePayload(packet.Payload, &resp)
		if resp.Error == "" || resp.Size != 0 {
			t.Errorf("%v: expected a refusal, got %+v", payload, resp)
		}
	}

	// the connection is still usable afterwards
	pc.RequestChunk(0)
	if _, err := pc.ReadChunk(0, m.ChunkLen(0)); err != nil {
		t.Fatalf("good request failed after bad ones: %v", err)
	}
}

func TestSeederStopsServingRemovedFile(t *testing.T) {
	_, s, m, addr := startSeeder(t, []byte("some file contents"))
	pc := dial(t, addr, m.FileHash)
	s.DeleteChunks(m)

	pc.RequestChunk(0)
	if _, err := pc.ReadChunk(0, m.ChunkLen(0)); err == nil {
		t.Fatal("served a chunk of a removed file")
	}
}

func TestSeederClosesOnUnknownRequest(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("data"))
	pc := dial(t, addr, m.FileHash)
	pc.Send("BITFIELD", map[string]int{})
	if _, err := pc.Receive(protocol.MaxRequestLine); err == nil {
		t.Fatal("expected the seeder to hang up")
	}
}

func TestSeederServesRelayedConnections(t *testing.T) {
	sd, _, m, _ := startSeeder(t, []byte("relayed data"))
	a, b := net.Pipe()
	sd.Serve(b)

	pc, err := Open(a, makeIdentity(t), m.FileHash, sd.id.PeerID)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer pc.Close()
	pc.SetDeadline(time.Now().Add(5 * time.Second))
	pc.RequestChunk(0)
	if got, err := pc.ReadChunk(0, m.ChunkLen(0)); err != nil || string(got) != "relayed da" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSilentClientDoesNotBlockOthers(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("data"))

	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer silent.Close()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	dial(t, addr, m.FileHash)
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

func TestSeederCountsPeersAndStops(t *testing.T) {
	sd, _, m, addr := startSeeder(t, []byte("data"))
	id := makeIdentity(t)

	first, err := Dial(addr, id, m.FileHash, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := Dial(addr, id, m.FileHash, "")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	waitForPeers(t, sd, 2)
	first.Close()
	waitForPeers(t, sd, 1)

	sd.Stop()
	sd.Stop() // must not panic
	second.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := second.Receive(protocol.MaxRequestLine); err == nil {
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
