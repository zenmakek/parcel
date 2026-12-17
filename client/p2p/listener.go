package p2p

import (
	"fmt"
	"net"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/hash"
)

// Listener accepts incoming peer connections on a TCP port.
type Listener struct {
	listener net.Listener
	id       *identity.Identity
	Port     string
}

// NewListener creates a Listener on the given port.
func NewListener(port string, id *identity.Identity) (*Listener, error) {
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return nil, fmt.Errorf("failed to listen on port %s: %w", port, err)
	}

	logx.Printf("[p2p] listening for peers on :%s", port)
	return &Listener{listener: ln, id: id, Port: port}, nil
}

// Accept blocks until an incoming peer connection is established
// and the handshake completes. Returns an authenticated PeerConn.
// A slow peer holds up later ones, so the Seeder uses the two steps below.
func (l *Listener) Accept() (*PeerConn, error) {
	conn, err := l.acceptConn()
	if err != nil {
		return nil, err
	}
	return l.authenticate(conn)
}

func (l *Listener) acceptConn() (net.Conn, error) {
	conn, err := l.listener.Accept()
	if err != nil {
		return nil, fmt.Errorf("failed to accept connection: %w", err)
	}
	return conn, nil
}

// authenticate runs the handshake, closing conn if it fails.
func (l *Listener) authenticate(conn net.Conn) (*PeerConn, error) {
	pc, err := handshake(conn, l.id)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("handshake failed: %w", err)
	}

	logx.Printf("[p2p] accepted peer %s from %s", hash.Short(pc.RemotePeerID), conn.RemoteAddr())
	return pc, nil
}

// Close shuts down the listener.
func (l *Listener) Close() error {
	return l.listener.Close()
}

// Address returns the full listen address including port.
func (l *Listener) Address() string {
	return l.listener.Addr().String()
}
