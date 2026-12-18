package tracker

import (
	"bufio"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// startTracker serves a tracker on a free local port, after configure
// changes its settings.
func startTracker(t *testing.T, configure ...func(*Tracker)) (*Tracker, string) {
	t.Helper()
	tr := New()
	for _, f := range configure {
		f(tr)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go tr.Serve(ln)
	t.Cleanup(func() { ln.Close() })
	return tr, ln.Addr().String()
}

type testConn struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

func connect(t *testing.T, addr string) *testConn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return &testConn{t: t, conn: conn, r: bufio.NewReader(conn)}
}

func (c *testConn) send(packetType string, payload any) {
	c.t.Helper()
	raw, err := protocol.Encode(packetType, payload)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := io.WriteString(c.conn, raw); err != nil {
		c.t.Fatalf("sending %s: %v", packetType, err)
	}
}

// expect reads the next packet, checks its type and decodes it into payload.
func (c *testConn) expect(packetType string, payload any) {
	c.t.Helper()
	line, err := protocol.ReadLine(c.r, protocol.MaxServerLine)
	if err != nil {
		c.t.Fatalf("waiting for %s: %v", packetType, err)
	}
	packet, err := protocol.Decode(line)
	if err != nil {
		c.t.Fatal(err)
	}
	if packet.Type != packetType {
		c.t.Fatalf("expected %s, got %s %s", packetType, packet.Type, packet.Payload)
	}
	if payload != nil {
		if err := protocol.DecodePayload(packet.Payload, payload); err != nil {
			c.t.Fatal(err)
		}
	}
}

// expectClosed checks that the tracker closed the connection.
func (c *testConn) expectClosed() {
	c.t.Helper()
	if line, err := protocol.ReadLine(c.r, protocol.MaxServerLine); err == nil {
		c.t.Fatalf("connection still open, got %s", line)
	}
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

// register opens a session for a new identity and returns its PeerID.
func register(t *testing.T, addr string, port int, lan ...string) (*testConn, string) {
	t.Helper()
	pub, priv := newKey(t)
	return registerKey(t, addr, pub, priv, port, lan...)
}

func registerKey(t *testing.T, addr string, pub ed25519.PublicKey, priv ed25519.PrivateKey, port int, lan ...string) (*testConn, string) {
	t.Helper()
	c := connect(t, addr)
	c.send(protocol.PacketRegister, protocol.RegisterPayload{PublicKey: hex.EncodeToString(pub), Port: port, LANIPs: lan})
	var ch protocol.ChallengePayload
	c.expect(protocol.PacketChallenge, &ch)
	sig := ed25519.Sign(priv, protocol.TrackerProof(ch.Nonce))
	c.send(protocol.PacketProof, protocol.ProofPayload{Signature: hex.EncodeToString(sig)})
	var reg protocol.RegisteredPayload
	c.expect(protocol.PacketRegistered, &reg)
	if reg.PeerID != hash.HashBytes(pub) {
		t.Fatalf("registered as %s, want the hash of the key", reg.PeerID)
	}
	if want := fmt.Sprintf("127.0.0.1:%d", port); reg.Address != want {
		t.Errorf("told address %s, want %s", reg.Address, want)
	}
	return c, reg.PeerID
}

func lookupID(name string) string {
	return hash.HashBytes([]byte(name))
}

func (c *testConn) announce(id string) {
	c.t.Helper()
	c.send(protocol.PacketAnnounce, protocol.AnnouncePayload{LookupID: id})
	c.expect(protocol.PacketAck, nil)
}

func (c *testConn) announceFails(id string) {
	c.t.Helper()
	c.send(protocol.PacketAnnounce, protocol.AnnouncePayload{LookupID: id})
	c.expect(protocol.PacketError, nil)
}

func lookup(t *testing.T, addr, id string) []protocol.PeerInfo {
	t.Helper()
	c := connect(t, addr)
	c.send(protocol.PacketLookup, protocol.LookupPayload{LookupID: id})
	var list protocol.PeerListPayload
	c.expect(protocol.PacketPeerList, &list)
	if list.LookupID != strings.ToLower(id) {
		t.Errorf("answer is for %s", list.LookupID)
	}
	return list.Peers
}

// waitForPeers polls until lookup returns n peers.
func waitForPeers(t *testing.T, addr, id string, n int) []protocol.PeerInfo {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		peers := lookup(t, addr, id)
		if len(peers) == n || time.Now().After(deadline) {
			if len(peers) != n {
				t.Fatalf("lookup found %d peers, want %d", len(peers), n)
			}
			return peers
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRegisterAnnounceLookup(t *testing.T) {
	_, addr := startTracker(t)
	c, peerID := register(t, addr, 9000, "192.168.1.5")
	id := lookupID("file")
	c.announce(strings.ToUpper(id))

	peers := lookup(t, addr, id)
	if len(peers) != 1 {
		t.Fatalf("found %d peers", len(peers))
	}
	p := peers[0]
	if p.PeerID != peerID || p.Address != "127.0.0.1:9000" {
		t.Errorf("got %+v", p)
	}
	if len(p.LANAddrs) != 1 || p.LANAddrs[0] != "192.168.1.5:9000" {
		t.Errorf("asker on the same IP should get LAN addresses, got %v", p.LANAddrs)
	}
	if n := len(lookup(t, addr, lookupID("other"))); n != 0 {
		t.Errorf("found %d peers for a file nobody shares", n)
	}
}

func TestFilesAreUnlistedWhenClientLeaves(t *testing.T) {
	_, addr := startTracker(t)
	c, _ := register(t, addr, 9000)
	id := lookupID("file")
	c.announce(id)
	waitForPeers(t, addr, id, 1)

	c.conn.Close()
	waitForPeers(t, addr, id, 0)
}

func TestRequestsAreAnsweredInOrder(t *testing.T) {
	_, addr := startTracker(t)
	c, _ := register(t, addr, 9000)
	id := lookupID("file")

	c.send(protocol.PacketPing, struct{}{})
	c.send(protocol.PacketAnnounce, protocol.AnnouncePayload{LookupID: "not-a-hash"})
	c.send(protocol.PacketAnnounce, protocol.AnnouncePayload{LookupID: id})
	c.send(protocol.PacketWithdraw, protocol.WithdrawPayload{LookupID: id})
	c.send(protocol.PacketWithdraw, protocol.WithdrawPayload{LookupID: lookupID("never shared")})
	c.expect(protocol.PacketPong, nil)
	c.expect(protocol.PacketError, nil)
	c.expect(protocol.PacketAck, nil)
	c.expect(protocol.PacketAck, nil)
	c.expect(protocol.PacketAck, nil)

	if n := len(lookup(t, addr, id)); n != 0 {
		t.Errorf("withdrawn file still listed by %d peers", n)
	}
}

func TestRegistrationIsChecked(t *testing.T) {
	pub, priv := newKey(t)
	key := hex.EncodeToString(pub)
	tests := []struct {
		name  string
		req   protocol.RegisterPayload
		proof func(nonce string) string
	}{
		{"bad key", protocol.RegisterPayload{PublicKey: "abcd", Port: 9000}, nil},
		{"port zero", protocol.RegisterPayload{PublicKey: key, Port: 0}, nil},
		{"port too high", protocol.RegisterPayload{PublicKey: key, Port: 70000}, nil},
		{"public LAN address", protocol.RegisterPayload{PublicKey: key, Port: 9000, LANIPs: []string{"8.8.8.8"}}, nil},
		{"too many LAN addresses", protocol.RegisterPayload{PublicKey: key, Port: 9000, LANIPs: strings.Fields("10.0.0.1 10.0.0.2 10.0.0.3 10.0.0.4 10.0.0.5")}, nil},
		{"signature of another nonce", protocol.RegisterPayload{PublicKey: key, Port: 9000}, func(string) string {
			return hex.EncodeToString(ed25519.Sign(priv, protocol.TrackerProof("other")))
		}},
		{"signature by another key", protocol.RegisterPayload{PublicKey: key, Port: 9000}, func(nonce string) string {
			_, other := newKey(t)
			return hex.EncodeToString(ed25519.Sign(other, protocol.TrackerProof(nonce)))
		}},
		{"garbage signature", protocol.RegisterPayload{PublicKey: key, Port: 9000}, func(string) string { return "zz" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, addr := startTracker(t)
			c := connect(t, addr)
			c.send(protocol.PacketRegister, tt.req)
			if tt.proof != nil {
				var ch protocol.ChallengePayload
				c.expect(protocol.PacketChallenge, &ch)
				c.send(protocol.PacketProof, protocol.ProofPayload{Signature: tt.proof(ch.Nonce)})
			}
			c.expect(protocol.PacketError, nil)
			c.expectClosed()
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if len(tr.clients) != 0 {
				t.Error("client was registered")
			}
		})
	}
}

func TestOtherFirstPacketsAreRefused(t *testing.T) {
	_, addr := startTracker(t)
	for _, packetType := range []string{protocol.PacketAnnounce, protocol.PacketProof, protocol.PacketHello} {
		c := connect(t, addr)
		c.send(packetType, protocol.AnnouncePayload{LookupID: lookupID("x")})
		c.expect(protocol.PacketError, nil)
		c.expectClosed()
	}

	c := connect(t, addr)
	io.WriteString(c.conn, "not json\n")
	c.expectClosed()

	c = connect(t, addr)
	c.send(protocol.PacketLookup, protocol.LookupPayload{LookupID: "short"})
	c.expect(protocol.PacketError, nil)
}

func TestUnknownRequestEndsSession(t *testing.T) {
	_, addr := startTracker(t)
	c, _ := register(t, addr, 9000)
	id := lookupID("file")
	c.announce(id)
	c.send(protocol.PacketLookup, protocol.LookupPayload{LookupID: id})
	c.expect(protocol.PacketError, nil)
	c.expectClosed()
	waitForPeers(t, addr, id, 0)
}

func TestNewSessionReplacesOld(t *testing.T) {
	_, addr := startTracker(t)
	pub, priv := newKey(t)
	id := lookupID("file")

	first, peerID := registerKey(t, addr, pub, priv, 9000)
	first.announce(id)
	second, _ := registerKey(t, addr, pub, priv, 9001)
	first.expectClosed()
	waitForPeers(t, addr, id, 0)

	second.announce(id)
	peers := lookup(t, addr, id)
	if len(peers) != 1 || peers[0].PeerID != peerID || peers[0].Address != "127.0.0.1:9001" {
		t.Errorf("got %+v", peers)
	}
}

func TestIdleClientIsDropped(t *testing.T) {
	_, addr := startTracker(t, func(tr *Tracker) { tr.idle = 200 * time.Millisecond })
	c, _ := register(t, addr, 9000)
	id := lookupID("file")
	c.announce(id)

	// pings keep it alive
	for i := 0; i < 4; i++ {
		time.Sleep(100 * time.Millisecond)
		c.send(protocol.PacketPing, struct{}{})
		c.expect(protocol.PacketPong, nil)
	}
	c.expectClosed()
	waitForPeers(t, addr, id, 0)
}

func TestLimits(t *testing.T) {
	_, addr := startTracker(t, func(tr *Tracker) {
		tr.limits = limits{clients: 3, filesPerClient: 2, peersPerFile: 2, entries: 3}
	})
	a, _ := register(t, addr, 9000)
	b, _ := register(t, addr, 9001)
	c, _ := register(t, addr, 9002)

	// a fourth client proves its identity but finds the tracker full
	fourth := connect(t, addr)
	pub, priv := newKey(t)
	fourth.send(protocol.PacketRegister, protocol.RegisterPayload{PublicKey: hex.EncodeToString(pub), Port: 9003})
	var ch protocol.ChallengePayload
	fourth.expect(protocol.PacketChallenge, &ch)
	fourth.send(protocol.PacketProof, protocol.ProofPayload{Signature: hex.EncodeToString(ed25519.Sign(priv, protocol.TrackerProof(ch.Nonce)))})
	var refusal protocol.ErrorPayload
	fourth.expect(protocol.PacketError, &refusal)
	if !strings.Contains(refusal.Message, "full") {
		t.Errorf("fourth client was told %q", refusal.Message)
	}

	one, two, three := lookupID("1"), lookupID("2"), lookupID("3")
	a.announce(one)
	a.announce(two)
	a.announce(two) // already listed
	a.announceFails(three)
	b.announce(one)
	c.announceFails(one)   // two peers share it already
	b.announceFails(three) // three entries in all
}

func TestNotify(t *testing.T) {
	tr, addr := startTracker(t)
	c, peerID := register(t, addr, 9000)
	id := lookupID("file")
	c.announce(id)

	if err := tr.Notify(strings.ToUpper(peerID), id, "token-1"); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	var in protocol.IncomingPayload
	c.expect(protocol.PacketIncoming, &in)
	if in.Token != "token-1" || in.LookupID != id {
		t.Errorf("got %+v", in)
	}

	if err := tr.Notify(peerID, lookupID("other"), "t"); !errors.Is(err, ErrNotShared) {
		t.Errorf("file not shared: got %v", err)
	}
	if err := tr.Notify(lookupID("nobody"), id, "t"); !errors.Is(err, ErrOffline) {
		t.Errorf("unknown peer: got %v", err)
	}
}

// fakeClient adds a client with no connection, as if seen at ip.
func fakeClient(t *testing.T, tr *Tracker, name, ip string, lan ...string) *client {
	t.Helper()
	var addrs []netip.Addr
	for _, s := range lan {
		addrs = append(addrs, netip.MustParseAddr(s))
	}
	c := &client{peerID: lookupID(name), ip: netip.MustParseAddr(ip), port: 9000, lan: addrs, files: map[string]bool{}}
	if err := tr.add(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLANAddressesOnlyForSameNetwork(t *testing.T) {
	tr := New()
	id := lookupID("file")
	home := fakeClient(t, tr, "home", "203.0.113.5", "192.168.1.5")
	selfHosted := fakeClient(t, tr, "lan", "10.0.0.8", "10.0.0.8")
	tr.announce(home, id)
	tr.announce(selfHosted, id)

	lan := func(asker string) map[string][]string {
		got := map[string][]string{}
		for _, p := range tr.lookup(id, netip.MustParseAddr(asker)) {
			got[p.PeerID] = p.LANAddrs
		}
		return got
	}
	same, other := lan("203.0.113.5"), lan("198.51.100.7")
	if len(same[home.peerID]) != 1 || same[home.peerID][0] != "192.168.1.5:9000" {
		t.Errorf("same public IP should get LAN addresses: %v", same[home.peerID])
	}
	if len(other[home.peerID]) != 0 {
		t.Errorf("another network got LAN addresses: %v", other[home.peerID])
	}
	if len(other[selfHosted.peerID]) != 1 {
		t.Errorf("a client the tracker sees on a LAN should give its LAN addresses: %v", other[selfHosted.peerID])
	}
}

func TestLookupListsAtMost50(t *testing.T) {
	tr := New()
	tr.limits.peersPerFile = 100
	id := lookupID("file")
	for i := 0; i < 60; i++ {
		if err := tr.announce(fakeClient(t, tr, fmt.Sprint(i), "203.0.113.5"), id); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tr.lookup(id, netip.Addr{})); n != maxPeersListed {
		t.Errorf("listed %d peers", n)
	}
}

func FuzzFirstPacket(f *testing.F) {
	pub, _, _ := ed25519.GenerateKey(nil)
	register, _ := protocol.Encode(protocol.PacketRegister, protocol.RegisterPayload{PublicKey: hex.EncodeToString(pub), Port: 9000})
	lookup, _ := protocol.Encode(protocol.PacketLookup, protocol.LookupPayload{LookupID: lookupID("x")})
	f.Add(register + `{"type":"PROOF","payload":{"signature":"00"}}` + "\n")
	f.Add(lookup + lookup)
	f.Add("{}\n")
	tr := New()
	f.Fuzz(func(t *testing.T, input string) {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			tr.handleConn(server)
			close(done)
		}()
		go io.Copy(io.Discard, client)
		client.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(client, input)
		client.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("tracker kept the connection open")
		}
	})
}

func FuzzRequests(f *testing.F) {
	f.Add(`{"type":"ANNOUNCE","payload":{"lookup_id":"` + lookupID("a") + `"}}`)
	f.Add(`{"type":"WITHDRAW","payload":{"lookup_id":"` + strings.ToUpper(lookupID("a")) + `"}}`)
	f.Add(`{"type":"PING"}`)
	f.Add(`{"type":"ANNOUNCE","payload":[]}`)
	tr := New()
	server, peer := net.Pipe()
	go io.Copy(io.Discard, peer)
	c := &client{peerID: lookupID("me"), conn: server, files: map[string]bool{}}
	tr.add(c)
	f.Fuzz(func(t *testing.T, line string) {
		packet, err := protocol.Decode(line)
		if err != nil {
			return
		}
		tr.handleRequest(c, packet)
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if tr.entries != len(c.files) {
			t.Fatalf("%d entries counted for %d files", tr.entries, len(c.files))
		}
		for id := range c.files {
			if !isLookupID(id) || !tr.files[id][c] {
				t.Fatalf("bad listing %q", id)
			}
		}
	})
}
