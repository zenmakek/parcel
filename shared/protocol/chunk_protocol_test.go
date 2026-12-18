package protocol

import (
	"testing"
)

func TestEncodeDecodeAnnounce(t *testing.T) {
	payload := AnnouncePayload{
		FileHash: "3a7bd3e2a7b9f1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6",
		PeerID:   "peer-abc123",
		Address:  "192.168.1.1:9000",
		Filename: "video.mp4",
		Size:     104857600,
	}

	encoded, err := Encode(PacketAnnounce, payload)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	packet, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}

	if packet.Type != PacketAnnounce {
		t.Errorf("expected type %s got %s", PacketAnnounce, packet.Type)
	}

	var decoded AnnouncePayload
	if err := DecodePayload(packet.Payload, &decoded); err != nil {
		t.Fatalf("DecodePayload failed: %v", err)
	}

	if decoded.FileHash != payload.FileHash {
		t.Errorf("file hash mismatch")
	}
	if decoded.Address != payload.Address {
		t.Errorf("address mismatch")
	}

	t.Logf("Announce: peer=%s file=%s", decoded.PeerID, decoded.FileHash[:12])
}

func TestEncodeDecodePeerList(t *testing.T) {
	payload := PeerListPayload{
		FileHash: "3a7bd3e2a7b9f1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6",
		Peers: []PeerInfo{
			{PeerID: "peer-aaa", Address: "1.2.3.4:9000"},
			{PeerID: "peer-bbb", Address: "5.6.7.8:9000"},
		},
	}

	encoded, err := Encode(PacketPeerList, payload)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	packet, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}

	var decoded PeerListPayload
	if err := DecodePayload(packet.Payload, &decoded); err != nil {
		t.Fatalf("DecodePayload failed: %v", err)
	}

	if len(decoded.Peers) != 2 {
		t.Errorf("expected 2 peers got %d", len(decoded.Peers))
	}
	if decoded.Peers[0].PeerID != "peer-aaa" {
		t.Errorf("peer ID mismatch")
	}

	t.Logf("PeerList: %d peers for hash %s", len(decoded.Peers), decoded.FileHash[:12])
}

func TestChunkResponseHeader(t *testing.T) {
	encoded, err := Encode(PacketChunkResponse, ChunkResponsePayload{ChunkIndex: 7, Size: 262144})
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	// the header stays small, since the data follows it as raw bytes
	if len(encoded) > 100 {
		t.Errorf("header is %d bytes: %s", len(encoded), encoded)
	}

	packet, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	var decoded ChunkResponsePayload
	if err := DecodePayload(packet.Payload, &decoded); err != nil {
		t.Fatalf("DecodePayload failed: %v", err)
	}
	if decoded.ChunkIndex != 7 || decoded.Size != 262144 || decoded.Error != "" {
		t.Errorf("decoded %+v", decoded)
	}
}
