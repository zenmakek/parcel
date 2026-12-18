package p2p

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/zenmakek/parcel/shared/protocol"
)

// relayTimeout covers the relay's own 10 seconds of waiting for the peer.
const relayTimeout = 15 * time.Second

// DialRelay asks the relay at addr to join this client to peerID, which
// shares lookupID. The connection that comes back is then opened with
// Open, like a direct one.
func DialRelay(ctx context.Context, addr, peerID, lookupID string) (net.Conn, error) {
	return joinRelay(ctx, addr, protocol.RoleDial, protocol.PacketRelayDial,
		protocol.RelayDialPayload{PeerID: peerID, LookupID: lookupID})
}

// AcceptRelay answers an INCOMING by joining the relay at addr with
// token. The connection that comes back goes to the seeder.
func AcceptRelay(ctx context.Context, addr, token string) (net.Conn, error) {
	return joinRelay(ctx, addr, protocol.RoleAccept, protocol.PacketRelayAccept,
		protocol.RelayAcceptPayload{Token: token})
}

func joinRelay(ctx context.Context, addr, role, packetType string, payload any) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, relayTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("failed to reach relay: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	hello, err := protocol.Encode(protocol.PacketHello, protocol.HelloPayload{Version: "2.1", Role: role})
	if err != nil {
		conn.Close()
		return nil, err
	}
	request, err := protocol.Encode(packetType, payload)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if _, err := io.WriteString(conn, hello+request); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to reach relay: %w", err)
	}

	r := bufio.NewReader(conn)
	line, err := protocol.ReadLine(r, protocol.MaxServerLine)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("relay did not answer: %w", err)
	}
	packet, err := protocol.Decode(strings.TrimSpace(line))
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("bad reply from relay: %w", err)
	}

	switch packet.Type {
	case protocol.PacketRelayReady:
		if !stop() {
			conn.Close() // cancelled just now
			return nil, ctx.Err()
		}
		conn.SetDeadline(time.Time{})
		return &bufferedConn{Conn: conn, r: r}, nil
	case protocol.PacketError:
		var e protocol.ErrorPayload
		protocol.DecodePayload(packet.Payload, &e)
		conn.Close()
		return nil, fmt.Errorf("relay: %s", e.Message)
	default:
		conn.Close()
		return nil, fmt.Errorf("unexpected %s from relay", packet.Type)
	}
}

// bufferedConn reads through r, which may already hold bytes that came
// right behind the relay's reply.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}
