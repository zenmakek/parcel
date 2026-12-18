package p2p

import (
	"bufio"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	handshakeTimeout = 10 * time.Second
	maxHandshakeLine = 4 * 1024
)

// PeerConn represents an authenticated connection to a remote peer.
type PeerConn struct {
	conn            net.Conn
	reader          *bufio.Reader
	mu              sync.Mutex
	maxLine         int // largest packet accepted from the peer
	RemotePeerID    string
	RemotePublicKey ed25519.PublicKey
	LocalIdentity   *identity.Identity
}

// handshake performs mutual identity exchange over a connection.
// Both peers send their PeerID and public key, verify each other,
// then sign a challenge to prove key ownership.
// The whole exchange must finish within handshakeTimeout.
func handshake(conn net.Conn, id *identity.Identity) (*PeerConn, error) {
	if err := conn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, fmt.Errorf("failed to set handshake deadline: %w", err)
	}
	reader := bufio.NewReader(conn)

	// send our hello with public key
	hello, err := protocol.Encode(protocol.PacketHello, protocol.HelloPayload{
		Version: "2.0.0",
		Role:    id.PublicKeyHex(),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode hello: %w", err)
	}
	if _, err := fmt.Fprint(conn, hello); err != nil {
		return nil, fmt.Errorf("failed to send hello: %w", err)
	}

	// read remote hello
	line, err := protocol.ReadLine(reader, maxHandshakeLine)
	if err != nil {
		return nil, fmt.Errorf("failed to read remote hello: %w", err)
	}

	packet, err := protocol.Decode(strings.TrimSpace(line))
	if err != nil {
		return nil, fmt.Errorf("failed to decode remote hello: %w", err)
	}

	if packet.Type != protocol.PacketHello {
		return nil, fmt.Errorf("expected HELLO got %s", packet.Type)
	}

	var remoteHello protocol.HelloPayload
	if err := protocol.DecodePayload(packet.Payload, &remoteHello); err != nil {
		return nil, fmt.Errorf("failed to decode remote hello payload: %w", err)
	}

	remotePub, err := identity.PublicKeyFromHex(remoteHello.Role)
	if err != nil {
		return nil, fmt.Errorf("invalid remote public key: %w", err)
	}

	remotePeerID := derivePeerID(remotePub)
	// sign our PeerID as proof of key ownership
	sig := id.Sign([]byte(id.PeerID))
	sigPacket, err := protocol.Encode(protocol.PacketAck, protocol.AckPayload{
		Message: fmt.Sprintf("%x", sig),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to encode signature: %w", err)
	}
	if _, err := fmt.Fprint(conn, sigPacket); err != nil {
		return nil, fmt.Errorf("failed to send signature: %w", err)
	}

	// read remote signature
	sigLine, err := protocol.ReadLine(reader, maxHandshakeLine)
	if err != nil {
		return nil, fmt.Errorf("failed to read remote signature: %w", err)
	}

	sigPkt, err := protocol.Decode(strings.TrimSpace(sigLine))
	if err != nil {
		return nil, fmt.Errorf("failed to decode remote signature: %w", err)
	}

	var sigPayload protocol.AckPayload
	if err := protocol.DecodePayload(sigPkt.Payload, &sigPayload); err != nil {
		return nil, fmt.Errorf("failed to decode signature payload: %w", err)
	}

	remoteSig, err := hex.DecodeString(sigPayload.Message)
	if err != nil {
		return nil, fmt.Errorf("failed to decode remote signature: %w", err)
	}

	if !identity.Verify(remotePub, []byte(remotePeerID), remoteSig) {
		return nil, fmt.Errorf("remote peer failed signature verification")
	}

	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, fmt.Errorf("failed to clear handshake deadline: %w", err)
	}

	return &PeerConn{
		conn:            conn,
		reader:          reader,
		maxLine:         protocol.MaxPeerLine,
		RemotePeerID:    remotePeerID,
		RemotePublicKey: remotePub,
		LocalIdentity:   id,
	}, nil
}

// Send encodes and sends a packet to the remote peer.
func (pc *PeerConn) Send(packetType string, payload any) error {
	encoded, err := protocol.Encode(packetType, payload)
	if err != nil {
		return fmt.Errorf("failed to encode packet: %w", err)
	}
	if _, err := fmt.Fprint(pc.conn, encoded); err != nil {
		return fmt.Errorf("failed to send packet: %w", err)
	}
	return nil
}

// Receive reads and decodes the next packet from the remote peer.
func (pc *PeerConn) Receive() (*protocol.Packet, error) {
	line, err := protocol.ReadLine(pc.reader, pc.maxLine)
	if err != nil {
		return nil, fmt.Errorf("failed to read packet: %w", err)
	}
	return protocol.Decode(strings.TrimSpace(line))
}

// Close closes the underlying connection.
func (pc *PeerConn) Close() {
	pc.conn.Close()
}

func derivePeerID(pub ed25519.PublicKey) string {
	return hash.HashBytes(pub)
}
