package protocol

import (
	"encoding/json"
	"fmt"
)

type Packet struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type HelloPayload struct {
	Version string `json:"version"`
	Role    string `json:"role"`
}

type AckPayload struct {
	Message string `json:"message"`
}

type TransferInitPayload struct {
	OTP       string `json:"otp"`
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	IsArchive bool   `json:"isArchive"`
}

type TransferReadyPayload struct {
	OTP string `json:"otp"`
}

type TransferBeginPayload struct {
	OTP string `json:"otp"`
}

type TransferCompletePayload struct {
	OTP      string `json:"otp"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

type TransferErrorPayload struct {
	OTP     string `json:"otp"`
	Message string `json:"message"`
}

type OTPJoinPayload struct {
	OTP string `json:"otp"`
}

type OTPExpiredPayload struct {
	OTP string `json:"otp"`
}

type OTPInvalidPayload struct {
	OTP string `json:"otp"`
}

// The messages below travel inside an encrypted peer connection, which is
// already tied to one file, so they do not name it.

// ManifestRequestPayload asks a seeder for the file's manifest.
type ManifestRequestPayload struct{}

// ManifestResponsePayload carries the manifest, or Error if the seeder
// cannot serve the file.
type ManifestResponsePayload struct {
	FileHash    string   `json:"file_hash"`
	Filename    string   `json:"filename"`
	TotalSize   int64    `json:"total_size"`
	ChunkSize   int      `json:"chunk_size"`
	ChunkCount  int      `json:"chunk_count"`
	ChunkHashes []string `json:"chunk_hashes"`
	IsArchive   bool     `json:"is_archive"`
	Error       string   `json:"error,omitempty"`
}

// ChunkRequestPayload asks for one chunk. A downloader may send several
// before reading the replies, which come back in the same order.
type ChunkRequestPayload struct {
	ChunkIndex int `json:"chunk_index"`
}

// ChunkResponsePayload is followed by Size raw bytes of chunk data, or
// by nothing if Error is set. The downloader checks the data against
// its manifest.
type ChunkResponsePayload struct {
	ChunkIndex int    `json:"chunk_index"`
	Size       int    `json:"size"`
	Error      string `json:"error,omitempty"`
}

func Encode(packetType string, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal payload: %w", err)
	}

	packet := Packet{
		Type:    packetType,
		Payload: json.RawMessage(raw),
	}

	data, err := json.Marshal(packet)
	if err != nil {
		return "", fmt.Errorf("failed to marshal packet: %w", err)
	}

	return string(data) + "\n", nil
}

func Decode(raw string) (*Packet, error) {
	var packet Packet
	if err := json.Unmarshal([]byte(raw), &packet); err != nil {
		return nil, fmt.Errorf("failed to unmarshal packet: %w", err)
	}
	return &packet, nil
}

func DecodePayload(raw json.RawMessage, target any) error {
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("failed to unmarshal payload: %w", err)
	}
	return nil
}

type STUNRequestPayload struct {
	PeerID string `json:"peer_id"`
}

type STUNResponsePayload struct {
	ObservedAddress string `json:"observed_address"`
}

// HolePunchReadyPayload is sent by the tracker to both peers
// telling them to connect to each other simultaneously.
type HolePunchReadyPayload struct {
	FileHash    string `json:"file_hash"`
	PeerAddress string `json:"peer_address"` // the other peer's observed address
	ConnectAt   int64  `json:"connect_at"`   // unix timestamp in ms — when to connect
}
