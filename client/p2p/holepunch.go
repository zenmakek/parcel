package p2p

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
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

