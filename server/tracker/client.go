package tracker

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// client is a registered connection.
type client struct {
	peerID string
	conn   net.Conn
	ip     netip.Addr // as the tracker sees it
	port   uint16
	lan    []netip.Addr
	files  map[string]bool // lookup IDs; guarded by Tracker.mu
	wmu    sync.Mutex
}

func (c *client) address() string {
	return netip.AddrPortFrom(c.ip, c.port).String()
}

// send writes one packet; replies and INCOMING may be sent at once.
func (c *client) send(packetType string, payload any) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return send(c.conn, packetType, payload)
}

// serveClient registers a client and answers its requests, in order,
// until it leaves or goes quiet.
func (t *Tracker) serveClient(conn net.Conn, r *bufio.Reader, first *protocol.Packet) {
	c, err := t.register(conn, r, first)
	if err != nil {
		fmt.Printf("[tracker] %s not registered: %v\n", conn.RemoteAddr(), err)
		sendError(conn, err.Error())
		return
	}
	defer t.remove(c)

	for {
		conn.SetReadDeadline(time.Now().Add(t.idle))
		packet, err := readPacket(r)
		if err != nil {
			return
		}
		if err := t.handleRequest(c, packet); err != nil {
			return
		}
	}
}

// handleRequest answers one request. An error ends the session.
func (t *Tracker) handleRequest(c *client, packet *protocol.Packet) error {
	switch packet.Type {
	case protocol.PacketAnnounce:
		var req protocol.AnnouncePayload
		id, err := decodeLookupID(packet, &req, &req.LookupID)
		if err == nil {
			err = t.announce(c, id)
		}
		return c.reply(err)
	case protocol.PacketWithdraw:
		var req protocol.WithdrawPayload
		id, err := decodeLookupID(packet, &req, &req.LookupID)
		if err == nil {
			t.withdraw(c, id)
		}
		return c.reply(err)
	case protocol.PacketPing:
		return c.send(protocol.PacketPong, struct{}{})
	default:
		c.send(protocol.PacketError, protocol.ErrorPayload{Message: "unexpected " + packet.Type})
		return errors.New("unexpected " + packet.Type)
	}
}

// reply answers a request with ACK, or ERROR if it failed.
func (c *client) reply(failed error) error {
	if failed != nil {
		return c.send(protocol.PacketError, protocol.ErrorPayload{Message: failed.Error()})
	}
	return c.send(protocol.PacketAck, protocol.AckPayload{})
}

// register checks a REGISTER, has the client sign a fresh challenge with
// the key it claims, and adds it. A client already registered with the
// same key is replaced, since only its owner can sign.
func (t *Tracker) register(conn net.Conn, r *bufio.Reader, first *protocol.Packet) (*client, error) {
	var req protocol.RegisterPayload
	if err := protocol.DecodePayload(first.Payload, &req); err != nil {
		return nil, errors.New("malformed REGISTER")
	}
	pub, err := protocol.ParsePublicKey(req.PublicKey)
	if err != nil {
		return nil, err
	}
	if req.Port < 1 || req.Port > 65535 {
		return nil, errors.New("bad port")
	}
	lan, err := protocol.ParseLANIPs(req.LANIPs)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, 32)
	rand.Read(nonce)
	challenge := hex.EncodeToString(nonce)
	if err := send(conn, protocol.PacketChallenge, protocol.ChallengePayload{Nonce: challenge}); err != nil {
		return nil, err
	}
	packet, err := readPacket(r)
	if err != nil {
		return nil, err
	}
	var proof protocol.ProofPayload
	if packet.Type != protocol.PacketProof || protocol.DecodePayload(packet.Payload, &proof) != nil {
		return nil, errors.New("expected PROOF")
	}
	sig, err := hex.DecodeString(proof.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, protocol.TrackerProof(challenge), sig) {
		return nil, errors.New("proof of identity failed")
	}

	c := &client{
		peerID: hash.HashBytes(pub),
		conn:   conn,
		ip:     limit.IP(conn.RemoteAddr()),
		port:   uint16(req.Port),
		lan:    lan,
		files:  make(map[string]bool),
	}
	if err := t.add(c); err != nil {
		return nil, err
	}
	if err := c.send(protocol.PacketRegistered, protocol.RegisteredPayload{PeerID: c.peerID, Address: c.address()}); err != nil {
		t.remove(c)
		return nil, err
	}
	fmt.Printf("[tracker] %s registered from %s\n", hash.Short(c.peerID), c.address())
	return c, nil
}

func (t *Tracker) add(c *client) error {
	t.mu.Lock()
	old := t.clients[c.peerID]
	if old == nil && len(t.clients) >= t.limits.clients {
		t.mu.Unlock()
		return errFull
	}
	if old != nil {
		t.dropLocked(old)
	}
	t.clients[c.peerID] = c
	t.mu.Unlock()

	if old != nil {
		old.conn.Close()
	}
	return nil
}

// remove drops c and its files, unless a newer session has replaced it.
func (t *Tracker) remove(c *client) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clients[c.peerID] == c {
		n := len(c.files)
		t.dropLocked(c)
		fmt.Printf("[tracker] %s left, %d files unlisted\n", hash.Short(c.peerID), n)
	}
}

func (t *Tracker) dropLocked(c *client) {
	delete(t.clients, c.peerID)
	for id := range c.files {
		t.unlistLocked(c, id)
	}
}

func (t *Tracker) announce(c *client, lookupID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.clients[c.peerID] != c:
		return errors.New("session replaced")
	case c.files[lookupID]:
		return nil
	case len(c.files) >= t.limits.filesPerClient:
		return fmt.Errorf("you can share at most %d files", t.limits.filesPerClient)
	case len(t.files[lookupID]) >= t.limits.peersPerFile:
		return errors.New("too many peers already share this file")
	case t.entries >= t.limits.entries:
		return errFull
	}

	peers := t.files[lookupID]
	if peers == nil {
		peers = make(map[*client]bool)
		t.files[lookupID] = peers
	}
	peers[c] = true
	c.files[lookupID] = true
	t.entries++
	return nil
}

func (t *Tracker) withdraw(c *client, lookupID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.unlistLocked(c, lookupID)
}

func (t *Tracker) unlistLocked(c *client, lookupID string) {
	if !c.files[lookupID] {
		return
	}
	delete(c.files, lookupID)
	peers := t.files[lookupID]
	delete(peers, c)
	if len(peers) == 0 {
		delete(t.files, lookupID)
	}
	t.entries--
}

// lookup returns up to maxPeersListed clients sharing lookupID. LAN
// addresses go only to an asker behind the same public IP, or come from a
// client the tracker itself sees on a private network.
func (t *Tracker) lookup(lookupID string, asker netip.Addr) []protocol.PeerInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	peers := []protocol.PeerInfo{}
	for c := range t.files[lookupID] {
		if len(peers) == maxPeersListed {
			break
		}
		info := protocol.PeerInfo{PeerID: c.peerID, Address: c.address()}
		if c.ip == asker || c.ip.IsPrivate() || c.ip.IsLoopback() {
			for _, ip := range c.lan {
				info.LANAddrs = append(info.LANAddrs, netip.AddrPortFrom(ip, c.port).String())
			}
		}
		peers = append(peers, info)
	}
	return peers
}
