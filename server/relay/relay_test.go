package relay

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

type notifierFunc func(peerID, lookupID, token string) error

func (f notifierFunc) Notify(peerID, lookupID, token string) error {
	return f(peerID, lookupID, token)
}

// startRelay serves a relay on a free local port, after configure changes
// its circuit settings.
func startRelay(t *testing.T, n Notifier, configure ...func(*circuits)) (*Server, string) {
	t.Helper()
	s := New(n)
	for _, f := range configure {
		f(s.circuits)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	t.Cleanup(func() { ln.Close() })
	return s, ln.Addr().String()
}

type testConn struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

// hello connects to the relay in role.
func hello(t *testing.T, addr, role string) *testConn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Error(err)
		return nil
	}
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { conn.Close() })
	c := &testConn{t: t, conn: conn, r: bufio.NewReader(conn)}
	c.send(protocol.PacketHello, protocol.HelloPayload{Version: "test", Role: role})
	return c
}

func (c *testConn) send(packetType string, payload any) {
	raw, _ := protocol.Encode(packetType, payload)
	if _, err := io.WriteString(c.conn, raw); err != nil {
		c.t.Errorf("sending %s: %v", packetType, err)
	}
}

// expect reads the next packet, checks its type and decodes it into payload.
func (c *testConn) expect(packetType string, payload any) bool {
	c.t.Helper()
	line, err := protocol.ReadLine(c.r, protocol.MaxServerLine)
	if err != nil {
		c.t.Errorf("waiting for %s: %v", packetType, err)
		return false
	}
	packet, err := protocol.Decode(line)
	if err != nil || packet.Type != packetType {
		c.t.Errorf("expected %s, got %q", packetType, line)
		return false
	}
	if payload != nil {
		protocol.DecodePayload(packet.Payload, payload)
	}
	return true
}

func (c *testConn) expectClosed() {
	c.t.Helper()
	if _, err := c.r.ReadByte(); err == nil {
		c.t.Error("connection still open")
	}
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

var (
	peerID   = hash.HashBytes([]byte("peer"))
	lookupID = hash.HashBytes([]byte("file"))
)

// answering returns a notifier that makes the peer accept every request,
// sending early right after its request line.
func answering(t *testing.T, addr *string, early []byte, accepted chan<- *testConn) Notifier {
	return notifierFunc(func(gotPeer, gotLookup, token string) error {
		if gotPeer != peerID || gotLookup != lookupID {
			t.Errorf("notified %s for %s", gotPeer, gotLookup)
		}
		go func() {
			c := hello(t, *addr, protocol.RoleAccept)
			raw, _ := protocol.Encode(protocol.PacketRelayAccept, protocol.RelayAcceptPayload{Token: token})
			c.conn.Write(append([]byte(raw), early...))
			accepted <- c
		}()
		return nil
	})
}

func dial(t *testing.T, addr string) *testConn {
	t.Helper()
	d := hello(t, addr, protocol.RoleDial)
	d.send(protocol.PacketRelayDial, protocol.RelayDialPayload{PeerID: peerID, LookupID: lookupID})
	return d
}

func TestCircuitPassesBytesBothWays(t *testing.T) {
	var addr string
	accepted := make(chan *testConn, 1)
	_, addr = startRelay(t, answering(t, &addr, []byte("sent early"), accepted))

	d := dial(t, addr)
	d.expect(protocol.PacketRelayReady, nil)
	peer := <-accepted
	peer.expect(protocol.PacketRelayReady, nil)

	early := make([]byte, len("sent early"))
	if _, err := io.ReadFull(d.r, early); err != nil || string(early) != "sent early" {
		t.Fatalf("bytes sent with the request line were lost: %q %v", early, err)
	}

	up, down := random(1<<20), random(1<<20)
	go d.conn.Write(up)
	got := make([]byte, len(up))
	if _, err := io.ReadFull(peer.r, got); err != nil || !bytes.Equal(got, up) {
		t.Fatalf("downloader to peer: %v", err)
	}
	go peer.conn.Write(down)
	if _, err := io.ReadFull(d.r, got); err != nil || !bytes.Equal(got, down) {
		t.Fatalf("peer to downloader: %v", err)
	}

	d.conn.Close()
	peer.expectClosed()
}

func TestDialFailsAtOnceWhenPeerIsOffline(t *testing.T) {
	_, addr := startRelay(t, notifierFunc(func(string, string, string) error {
		return errors.New("peer is not online")
	}))
	start := time.Now()
	d := dial(t, addr)
	var e protocol.ErrorPayload
	d.expect(protocol.PacketError, &e)
	if e.Message != "peer is not online" || time.Since(start) > time.Second {
		t.Errorf("got %q after %s", e.Message, time.Since(start))
	}
	d.expectClosed()
}

func TestPeerThatDoesNotAnswer(t *testing.T) {
	tokens := make(chan string, 1)
	_, addr := startRelay(t, notifierFunc(func(_, _, token string) error {
		tokens <- token
		return nil
	}), func(c *circuits) { c.connect = 200 * time.Millisecond })

	d := dial(t, addr)
	var e protocol.ErrorPayload
	d.expect(protocol.PacketError, &e)
	if e.Message != "peer did not answer" {
		t.Errorf("got %q", e.Message)
	}

	late := hello(t, addr, protocol.RoleAccept)
	late.send(protocol.PacketRelayAccept, protocol.RelayAcceptPayload{Token: <-tokens})
	late.expect(protocol.PacketError, &e)
	if !strings.Contains(e.Message, "token") {
		t.Errorf("late answer got %q", e.Message)
	}
}

func TestBadCircuitRequests(t *testing.T) {
	var called atomic.Bool
	_, addr := startRelay(t, notifierFunc(func(string, string, string) error {
		called.Store(true)
		return nil
	}))
	tests := []struct {
		role       string
		packetType string
		payload    any
	}{
		{protocol.RoleDial, protocol.PacketRelayDial, protocol.RelayDialPayload{PeerID: "short", LookupID: lookupID}},
		{protocol.RoleDial, protocol.PacketRelayDial, protocol.RelayDialPayload{PeerID: peerID}},
		{protocol.RoleDial, protocol.PacketRelayAccept, protocol.RelayAcceptPayload{Token: "x"}},
		{protocol.RoleAccept, protocol.PacketRelayAccept, protocol.RelayAcceptPayload{Token: "made-up"}},
		{protocol.RoleAccept, protocol.PacketRelayDial, protocol.RelayDialPayload{PeerID: peerID, LookupID: lookupID}},
	}
	for _, tt := range tests {
		c := hello(t, addr, tt.role)
		c.send(tt.packetType, tt.payload)
		c.expect(protocol.PacketError, nil)
		c.expectClosed()
	}
	if called.Load() {
		t.Error("a bad request reached the tracker")
	}
}

func TestCircuitLimits(t *testing.T) {
	s, addr := startRelay(t, notifierFunc(func(string, string, string) error { return nil }), func(c *circuits) {
		c.connect = 500 * time.Millisecond
		c.perIP = limit.NewCounter(2)
	})

	// two dials wait for a peer; a third from the same IP is refused at once
	first, second := dial(t, addr), dial(t, addr)
	time.Sleep(100 * time.Millisecond)
	third := dial(t, addr)
	var e protocol.ErrorPayload
	third.expect(protocol.PacketError, &e)
	if !strings.Contains(e.Message, "busy") {
		t.Errorf("third dial got %q", e.Message)
	}

	// their slots free up once they give up
	first.expect(protocol.PacketError, nil)
	second.expect(protocol.PacketError, nil)
	fourth := dial(t, addr)
	fourth.expect(protocol.PacketError, &e)
	if e.Message != "peer did not answer" {
		t.Errorf("fourth dial got %q", e.Message)
	}

	s.circuits.mu.Lock()
	s.circuits.max = 0
	s.circuits.mu.Unlock()
	fifth := dial(t, addr)
	fifth.expect(protocol.PacketError, &e)
	if !strings.Contains(e.Message, "busy") {
		t.Errorf("dial over the total limit got %q", e.Message)
	}
}

func TestIdleCircuitIsClosed(t *testing.T) {
	var addr string
	accepted := make(chan *testConn, 1)
	_, addr = startRelay(t, answering(t, &addr, nil, accepted), func(c *circuits) { c.idle = 300 * time.Millisecond })

	d := dial(t, addr)
	d.expect(protocol.PacketRelayReady, nil)
	peer := <-accepted
	peer.expect(protocol.PacketRelayReady, nil)

	// traffic one way keeps the circuit open
	for i := 0; i < 6; i++ {
		time.Sleep(100 * time.Millisecond)
		if _, err := peer.conn.Write([]byte{byte(i)}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if b, err := d.r.ReadByte(); err != nil || b != byte(i) {
			t.Fatalf("read %d: %v %v", i, b, err)
		}
	}

	start := time.Now()
	d.expectClosed()
	peer.expectClosed()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("idle circuit stayed open for %s", took)
	}
}

// v1 transfers by one-time code

func startTransfer(t *testing.T, addr string, size int64) (*testConn, string) {
	t.Helper()
	sender := hello(t, addr, "sender")
	var ack protocol.AckPayload
	sender.expect(protocol.PacketAck, &ack)
	sender.send(protocol.PacketTransferInit, protocol.TransferInitPayload{Filename: "a.bin", Size: size})
	return sender, ack.Message
}

func join(t *testing.T, addr, code string) *testConn {
	t.Helper()
	receiver := hello(t, addr, "receiver")
	receiver.send(protocol.PacketOTPJoin, protocol.OTPJoinPayload{OTP: code})
	return receiver
}

func TestV1Transfer(t *testing.T) {
	_, addr := startRelay(t, nil)
	data := random(300 * 1024)
	sender, code := startTransfer(t, addr, int64(len(data)))

	receiver := join(t, addr, code)
	var init protocol.TransferInitPayload
	receiver.expect(protocol.PacketTransferInit, &init)
	if init.Filename != "a.bin" || init.Size != int64(len(data)) {
		t.Fatalf("receiver was told %+v", init)
	}
	sender.expect(protocol.PacketTransferReady, nil)
	go sender.conn.Write(data)

	got := make([]byte, len(data))
	if _, err := io.ReadFull(receiver.r, got); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file differs: %v", err)
	}
	receiver.expectClosed()
}

// waitForNoGoroutine waits until no goroutine is running fn.
func waitForNoGoroutine(t *testing.T, fn string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, fn) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is still running", fn)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestV1ReceiverIsReleasedWhenSenderDrops(t *testing.T) {
	_, addr := startRelay(t, nil)
	sender, code := startTransfer(t, addr, 1000)
	receiver := join(t, addr, code)
	receiver.expect(protocol.PacketTransferInit, nil)
	sender.expect(protocol.PacketTransferReady, nil)

	sender.conn.Write(random(500))
	sender.conn.Close()

	io.Copy(io.Discard, receiver.r)
	waitForNoGoroutine(t, "relay.(*Server).handleReceiver")
}

func TestV1ReceiverCannotJoinBeforeFileDetails(t *testing.T) {
	_, addr := startRelay(t, nil)
	sender := hello(t, addr, "sender")
	var ack protocol.AckPayload
	sender.expect(protocol.PacketAck, &ack)

	early := join(t, addr, ack.Message)
	early.expect(protocol.PacketOTPInvalid, nil)

	sender.send(protocol.PacketTransferInit, protocol.TransferInitPayload{Filename: "a.bin", Size: 1})
	time.Sleep(50 * time.Millisecond)
	join(t, addr, ack.Message).expect(protocol.PacketTransferInit, nil)
}

func TestV1WrongCodesAreLimited(t *testing.T) {
	_, addr := startRelay(t, nil)
	_, code := startTransfer(t, addr, 1)
	time.Sleep(50 * time.Millisecond)

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxWrongCodes; i++ {
		join(t, addr, wrong).expect(protocol.PacketOTPInvalid, nil)
	}
	join(t, addr, code).expect(protocol.PacketOTPInvalid, nil)
}

func TestV1RejectsBadHello(t *testing.T) {
	_, addr := startRelay(t, nil)
	for _, line := range []string{"nonsense\n", `{"type":"ACK","payload":{}}` + "\n", `{"type":"HELLO","payload":{"role":"admin"}}` + "\n"} {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(conn, line)
		c := &testConn{t: t, conn: conn, r: bufio.NewReader(conn)}
		c.expect(protocol.PacketTransferError, nil)
		c.expectClosed()
	}
}
