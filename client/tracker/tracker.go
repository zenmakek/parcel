// Package tracker is the client side of the tracker: a session that keeps
// this client's files listed while Parcel runs, and lookups.
package tracker

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	requestTimeout = 10 * time.Second
	pingInterval   = 30 * time.Second
	silenceLimit   = 90 * time.Second
)

// ErrUnreachable means the tracker could not be reached.
var ErrUnreachable = errors.New("can't reach the Parcel server")

// Peer is a client that shares a file.
type Peer struct {
	PeerID string
	Addrs  []string // LAN addresses first, then the public one
}

// Lookup asks the tracker at addr which peers share lookupID.
func Lookup(ctx context.Context, addr, lookupID string) ([]Peer, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	conn, err := dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	if err := send(conn, protocol.PacketLookup, protocol.LookupPayload{LookupID: lookupID}); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	var list protocol.PeerListPayload
	if err := expect(bufio.NewReader(conn), protocol.PacketPeerList, &list); err != nil {
		return nil, err
	}

	var peers []Peer
	for _, info := range list.Peers {
		if hash.Validate(info.PeerID) != nil {
			continue
		}
		p := Peer{PeerID: strings.ToLower(info.PeerID)}
		for _, a := range append(info.LANAddrs, info.Address) {
			if _, err := netip.ParseAddrPort(a); err == nil {
				p.Addrs = append(p.Addrs, a)
			}
		}
		if len(p.Addrs) > 0 {
			peers = append(peers, p)
		}
	}
	return peers, nil
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	conn.SetDeadline(time.Now().Add(requestTimeout))
	return conn, nil
}

func send(conn net.Conn, packetType string, payload any) error {
	raw, err := protocol.Encode(packetType, payload)
	if err != nil {
		return err
	}
	conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	_, err = io.WriteString(conn, raw)
	return err
}

func readPacket(r *bufio.Reader) (*protocol.Packet, error) {
	line, err := protocol.ReadLine(r, protocol.MaxServerLine)
	if err != nil {
		return nil, err
	}
	return protocol.Decode(strings.TrimSpace(line))
}

// expect reads one packet of packetType into payload. An ERROR from the
// tracker becomes an error with its message.
func expect(r *bufio.Reader, packetType string, payload any) error {
	packet, err := readPacket(r)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if packet.Type == protocol.PacketError {
		var e protocol.ErrorPayload
		protocol.DecodePayload(packet.Payload, &e)
		return fmt.Errorf("tracker: %s", e.Message)
	}
	if packet.Type != packetType {
		return fmt.Errorf("tracker sent %s, expected %s", packet.Type, packetType)
	}
	return protocol.DecodePayload(packet.Payload, payload)
}

// LANIPs returns up to protocol.MaxLANIPs private addresses of this
// machine, IPv4 first, for peers on the same network.
func LANIPs() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var v4, v6 []string
	for _, a := range addrs {
		prefix, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr().Unmap()
		switch {
		case !ip.IsPrivate():
		case ip.Is4():
			v4 = append(v4, ip.String())
		default:
			v6 = append(v6, ip.String())
		}
	}
	ips := append(v4, v6...)
	return ips[:min(len(ips), protocol.MaxLANIPs)]
}

func signHex(sign func([]byte) []byte, nonce string) string {
	return hex.EncodeToString(sign(protocol.TrackerProof(nonce)))
}
