package p2p

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// DiscoverPublicAddress connects to the STUN server at stunAddr and returns
// our observed public IP:port — what the internet sees us as.
func DiscoverPublicAddress(stunAddr string, id *identity.Identity) (string, error) {
	conn, err := net.DialTimeout("tcp", stunAddr, 5*time.Second)
	if err != nil {
		return "", fmt.Errorf("failed to connect to STUN server: %w", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	req, err := protocol.Encode(protocol.PacketSTUNRequest, protocol.STUNRequestPayload{
		PeerID: id.PeerID,
	})
	if err != nil {
		return "", err
	}

	if _, err := fmt.Fprint(conn, req); err != nil {
		return "", fmt.Errorf("failed to send STUN request: %w", err)
	}

	line, err := protocol.ReadLine(bufio.NewReader(conn), protocol.MaxServerLine)
	if err != nil {
		return "", fmt.Errorf("failed to read STUN response: %w", err)
	}

	packet, err := protocol.Decode(strings.TrimSpace(line))
	if err != nil {
		return "", fmt.Errorf("failed to decode STUN response: %w", err)
	}

	var resp protocol.STUNResponsePayload
	if err := protocol.DecodePayload(packet.Payload, &resp); err != nil {
		return "", fmt.Errorf("failed to decode STUN payload: %w", err)
	}

	logx.Printf("[p2p] public address: %s", resp.ObservedAddress)
	return resp.ObservedAddress, nil
}

// HolePunch attempts to establish a direct connection to a peer
// by having both sides connect simultaneously at a coordinated time.
// Returns a PeerConn on success, error if hole punching fails.
func HolePunch(peerAddress string, connectAt time.Time, id *identity.Identity) (*PeerConn, error) {
	// wait until the coordinated connect time
	waitDuration := time.Until(connectAt)
	if waitDuration > 0 {
		logx.Printf("[p2p] hole punch in %dms...", waitDuration.Milliseconds())
		time.Sleep(waitDuration)
	}

	logx.Printf("[p2p] attempting hole punch to %s", peerAddress)

	// attempt connection — both peers do this simultaneously
	conn, err := net.DialTimeout("tcp", peerAddress, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("hole punch failed: %w", err)
	}

	pc, err := handshake(conn, id)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("hole punch handshake failed: %w", err)
	}

	logx.Printf("[p2p] hole punch succeeded to %s", hash.Short(pc.RemotePeerID))
	return pc, nil
}

// Connect attempts to reach a peer using the following strategy:
//  1. Direct TCP connection (works if peer has public IP)
//  2. Hole punching (works for most home NAT)
//  3. Returns error → caller falls back to relay
func Connect(peerAddress string, id *identity.Identity) (*PeerConn, error) {
	// try direct first
	pc, err := Dial(peerAddress, id)
	if err == nil {
		return pc, nil
	}

	logx.Printf("[p2p] direct failed, attempting hole punch")

	// hole punch — coordinate via tracker in production
	// for now attempt with 500ms delay as coordination
	connectAt := time.Now().Add(500 * time.Millisecond)
	pc, err = HolePunch(peerAddress, connectAt, id)
	if err != nil {
		return nil, fmt.Errorf("all direct connection methods failed: %w", err)
	}

	return pc, nil
}
