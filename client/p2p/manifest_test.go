package p2p

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// fakeSeeder accepts one connection for fileHash and lets reply answer it.
func fakeSeeder(t *testing.T, fileHash string, reply func(pc *PeerConn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	id := makeIdentity(t)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		pc, err := accept(conn, id, func(string) (string, bool) { return fileHash, true })
		if err != nil {
			return
		}
		pc.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := pc.Receive(protocol.MaxRequestLine); err == nil {
			reply(pc)
		}
	}()
	return ln.Addr().String()
}

func TestFetchManifest(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("a file of a few chunks"))
	got, err := FetchManifest(dial(t, addr, m.FileHash))
	if err != nil {
		t.Fatalf("FetchManifest failed: %v", err)
	}
	if got.FileHash != m.FileHash || got.Filename != m.Filename || len(got.ChunkHashes) != m.ChunkCount {
		t.Errorf("got %+v", got)
	}
}

func TestFetchManifestRejectsBadReplies(t *testing.T) {
	fileHash := hash.HashBytes([]byte("the file"))
	good := protocol.ManifestResponsePayload{
		FileHash:    fileHash,
		Filename:    "a.txt",
		TotalSize:   3,
		ChunkSize:   4,
		ChunkCount:  1,
		ChunkHashes: []string{hash.HashBytes([]byte("abc"))},
	}

	tests := []struct {
		name   string
		packet string
		edit   func(p *protocol.ManifestResponsePayload)
	}{
		{"another file", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) {
			p.FileHash = hash.HashBytes([]byte("other"))
		}},
		{"too few chunks", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) { p.TotalSize = 400 }},
		{"bad chunk hash", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) { p.ChunkHashes = []string{"../x"} }},
		{"huge chunks", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) { p.ChunkSize = 1 << 30 }},
		{"long name", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) { p.Filename = strings.Repeat("x", 5000) }},
		{"refusal", protocol.PacketManifestResponse, func(p *protocol.ManifestResponsePayload) { p.Error = "no" }},
		{"wrong packet", protocol.PacketChunkResponse, func(*protocol.ManifestResponsePayload) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := good
			payload.ChunkHashes = append([]string{}, good.ChunkHashes...)
			tt.edit(&payload)
			addr := fakeSeeder(t, fileHash, func(pc *PeerConn) { pc.Send(tt.packet, payload) })

			if _, err := FetchManifest(dial(t, addr, fileHash)); err == nil {
				t.Fatal("bad manifest was accepted")
			}
		})
	}

	// and the unchanged reply is accepted
	addr := fakeSeeder(t, fileHash, func(pc *PeerConn) { pc.Send(protocol.PacketManifestResponse, good) })
	if _, err := FetchManifest(dial(t, addr, fileHash)); err != nil {
		t.Fatalf("good manifest rejected: %v", err)
	}
}
