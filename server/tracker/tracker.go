// Package tracker tells downloaders which connected clients share a file.
package tracker

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	registerTimeout  = 10 * time.Second
	lookupIdle       = 10 * time.Second
	writeTimeout     = 10 * time.Second
	defaultIdle      = 90 * time.Second // clients ping every 30 s
	maxPeersListed   = 50
	acceptRetryDelay = 500 * time.Millisecond
)

var (
	// ErrOffline means no connected client has the PeerID.
	ErrOffline = errors.New("peer is not online")
	// ErrNotShared means the client does not share the file.
	ErrNotShared = errors.New("peer does not share this file")

	errFull = errors.New("tracker is full, try again later")
)

type limits struct {
	clients        int
	filesPerClient int
	peersPerFile   int
	entries        int // files listed, across all clients
}

// Tracker lists the files each connected client shares. A client's
// files are dropped when its connection closes.
type Tracker struct {
	limits limits
	idle   time.Duration

	mu      sync.Mutex
	clients map[string]*client          // by PeerID
	files   map[string]map[*client]bool // lookup ID → clients sharing it
	entries int
}

func New() *Tracker {
	return &Tracker{
		limits:  limits{clients: 5000, filesPerClient: 1000, peersPerFile: 200, entries: 100000},
		idle:    defaultIdle,
		clients: make(map[string]*client),
		files:   make(map[string]map[*client]bool),
	}
}

// Serve handles connections from ln until it is closed.
func (t *Tracker) Serve(ln net.Listener) error {
	fmt.Printf("[tracker] listening on %s\n", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			fmt.Printf("[tracker] accept error: %v\n", err)
			time.Sleep(acceptRetryDelay)
			continue
		}
		go t.handleConn(conn)
	}
}

func (t *Tracker) handleConn(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(registerTimeout))
	first, err := readPacket(r)
	if err != nil {
		return
	}

	switch first.Type {
	case protocol.PacketRegister:
		t.serveClient(conn, r, first)
	case protocol.PacketLookup:
		t.serveLookups(conn, r, first)
	default:
		sendError(conn, "expected REGISTER or LOOKUP")
	}
}

// serveLookups answers LOOKUP requests until the asker goes quiet.
func (t *Tracker) serveLookups(conn net.Conn, r *bufio.Reader, packet *protocol.Packet) {
	asker := limit.IP(conn.RemoteAddr())
	for {
		if packet.Type != protocol.PacketLookup {
			sendError(conn, "expected LOOKUP")
			return
		}
		var req protocol.LookupPayload
		id, err := decodeLookupID(packet, &req, &req.LookupID)
		if err != nil {
			sendError(conn, err.Error())
			return
		}
		peers := t.lookup(id, asker)
		fmt.Printf("[tracker] lookup %s: %d peers\n", id[:12], len(peers))
		if err := send(conn, protocol.PacketPeerList, protocol.PeerListPayload{LookupID: id, Peers: peers}); err != nil {
			return
		}

		conn.SetReadDeadline(time.Now().Add(lookupIdle))
		if packet, err = readPacket(r); err != nil {
			return
		}
	}
}

// Notify asks the client with peerID to accept a relayed connection for
// lookupID by sending token to the relay.
func (t *Tracker) Notify(peerID, lookupID, token string) error {
	peerID, lookupID = strings.ToLower(peerID), strings.ToLower(lookupID)
	t.mu.Lock()
	c := t.clients[peerID]
	shared := c != nil && c.files[lookupID]
	t.mu.Unlock()
	if c == nil {
		return ErrOffline
	}
	if !shared {
		return ErrNotShared
	}
	if err := c.send(protocol.PacketIncoming, protocol.IncomingPayload{Token: token, LookupID: lookupID}); err != nil {
		c.conn.Close() // its handler then removes it
		return ErrOffline
	}
	return nil
}

func readPacket(r *bufio.Reader) (*protocol.Packet, error) {
	line, err := protocol.ReadLine(r, protocol.MaxServerLine)
	if err != nil {
		return nil, err
	}
	return protocol.Decode(strings.TrimSpace(line))
}

// decodeLookupID decodes packet into payload and checks the lookup ID
// that field points to, returning it in lower case.
func decodeLookupID(packet *protocol.Packet, payload any, field *string) (string, error) {
	if err := protocol.DecodePayload(packet.Payload, payload); err != nil {
		return "", fmt.Errorf("malformed %s", packet.Type)
	}
	id := strings.ToLower(*field)
	if !isLookupID(id) {
		return "", errors.New("bad lookup ID")
	}
	return id, nil
}

func isLookupID(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func send(conn net.Conn, packetType string, payload any) error {
	raw, err := protocol.Encode(packetType, payload)
	if err != nil {
		return err
	}
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err = io.WriteString(conn, raw)
	return err
}

func sendError(conn net.Conn, message string) error {
	return send(conn, protocol.PacketError, protocol.ErrorPayload{Message: message})
}
