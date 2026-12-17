package tracker

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// exchange sends one packet to a tracker and returns its reply.
func exchange(t *testing.T, tr *Tracker, packetType string, payload any) *protocol.Packet {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	go tr.handleConn(server)

	client.SetDeadline(time.Now().Add(3 * time.Second))
	raw, err := protocol.Encode(packetType, payload)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if _, err := fmt.Fprint(client, raw); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	line, err := bufio.NewReader(client).ReadString('\n')
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	packet, err := protocol.Decode(line)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	return packet
}

func TestMalformedPacketsAreRejected(t *testing.T) {
	fileHash := hash.HashBytes([]byte("file"))
	peerID := hash.HashBytes([]byte("peer"))
	addr := "1.2.3.4:9000"

	tests := []struct {
		name       string
		packetType string
		payload    any
	}{
		{"empty announce", protocol.PacketAnnounce, protocol.AnnouncePayload{}},
		{"short peer ID", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: fileHash, PeerID: "ab", Address: addr}},
		{"short file hash", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: "ab", PeerID: peerID, Address: addr}},
		{"address without port", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: fileHash, PeerID: peerID, Address: "1.2.3.4"}},
		{"address without host", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: fileHash, PeerID: peerID, Address: ":9000"}},
		{"bad port", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: fileHash, PeerID: peerID, Address: "1.2.3.4:0"}},
		{"long filename", protocol.PacketAnnounce, protocol.AnnouncePayload{FileHash: fileHash, PeerID: peerID, Address: addr, Filename: strings.Repeat("x", maxFilenameLen+1)}},
		{"empty lookup", protocol.PacketLookup, protocol.LookupPayload{}},
		{"short lookup", protocol.PacketLookup, protocol.LookupPayload{FileHash: "abc"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := New()
			reply := exchange(t, tr, tt.packetType, tt.payload)
			if reply.Type != protocol.PacketTransferError {
				t.Errorf("expected TRANSFER_ERROR got %s", reply.Type)
			}
			if tr.peerstore.total != 0 {
				t.Errorf("rejected announce was stored")
			}
		})
	}
}

func TestAnnounceThenLookupOverConnection(t *testing.T) {
	tr := New()
	fileHash := hash.HashBytes([]byte("file"))
	peerID := hash.HashBytes([]byte("peer"))

	reply := exchange(t, tr, protocol.PacketAnnounce, protocol.AnnouncePayload{
		FileHash: fileHash, PeerID: peerID, Address: "1.2.3.4:9000", Filename: "a.txt", Size: 1,
	})
	if reply.Type != protocol.PacketAck {
		t.Fatalf("expected ACK got %s", reply.Type)
	}

	reply = exchange(t, tr, protocol.PacketLookup, protocol.LookupPayload{FileHash: fileHash})
	var list protocol.PeerListPayload
	if err := protocol.DecodePayload(reply.Payload, &list); err != nil {
		t.Fatalf("DecodePayload failed: %v", err)
	}
	if len(list.Peers) != 1 || list.Peers[0].PeerID != peerID || list.Peers[0].Address != "1.2.3.4:9000" {
		t.Errorf("unexpected peers: %+v", list.Peers)
	}
}

func TestPeersPerFileCap(t *testing.T) {
	ps := NewPeerStore()
	for i := 0; i < maxPeersPerFile; i++ {
		if err := ps.Announce(&PeerEntry{PeerID: fmt.Sprint(i), FileHash: "f"}); err != nil {
			t.Fatalf("announce %d failed: %v", i, err)
		}
	}
	if err := ps.Announce(&PeerEntry{PeerID: "extra", FileHash: "f"}); !errors.Is(err, errFull) {
		t.Errorf("expected errFull, got %v", err)
	}
	if err := ps.Announce(&PeerEntry{PeerID: "0", FileHash: "f"}); err != nil {
		t.Errorf("a known peer must still be able to refresh: %v", err)
	}

	ps.Remove("f", "0")
	if ps.total != maxPeersPerFile-1 {
		t.Errorf("total is %d after removing one peer", ps.total)
	}
	if err := ps.Announce(&PeerEntry{PeerID: "extra", FileHash: "f"}); err != nil {
		t.Errorf("announce should work after a slot frees up: %v", err)
	}
}

func TestLookupReturnsCopies(t *testing.T) {
	ps := NewPeerStore()
	ps.Announce(&PeerEntry{PeerID: "a", Address: "old", FileHash: "f"})
	found := ps.Lookup("f")
	ps.Announce(&PeerEntry{PeerID: "a", Address: "new", FileHash: "f"})
	if found[0].Address != "old" {
		t.Error("lookup result changed after a later announce")
	}
}
