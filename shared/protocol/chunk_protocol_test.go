package protocol

import (
	"testing"
)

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
