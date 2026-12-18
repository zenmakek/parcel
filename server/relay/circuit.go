package relay

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// Notifier reaches a peer through its tracker connection.
type Notifier interface {
	// Notify asks the peer with peerID to accept a relayed connection for
	// lookupID by presenting token. It fails at once if the peer is not
	// online or does not share the file.
	Notify(peerID, lookupID, token string) error
}

const (
	setupTimeout = 10 * time.Second
	writeTimeout = 10 * time.Second
)

// circuits joins a downloader's connection to a peer's. The relay only
// copies bytes; both ends encrypt them.
type circuits struct {
	notifier Notifier
	max      int // circuits open or waiting for a peer
	perIP    *limit.Counter
	connect  time.Duration // how long a peer has to answer
	idle     time.Duration // closed after this long with no bytes either way

	mu      sync.Mutex
	open    int
	waiting map[string]chan end // by token
}

func newCircuits(n Notifier) *circuits {
	return &circuits{
		notifier: n,
		max:      256,
		perIP:    limit.NewCounter(16),
		connect:  10 * time.Second,
		idle:     2 * time.Minute,
		waiting:  make(map[string]chan end),
	}
}

// end is one side of a circuit. reader holds any bytes read past the
// request line, so none are lost.
type end struct {
	conn   net.Conn
	reader *bufio.Reader
	done   chan struct{} // closed when the circuit is over
}

// dial handles a downloader: it asks the peer to connect, waits for it,
// and then runs the circuit.
func (cs *circuits) dial(conn net.Conn, r *bufio.Reader) {
	conn.SetDeadline(time.Now().Add(setupTimeout))
	var req protocol.RelayDialPayload
	if err := readRequest(r, protocol.PacketRelayDial, &req); err != nil {
		replyError(conn, err.Error())
		return
	}
	if hash.Validate(req.PeerID) != nil || hash.Validate(req.LookupID) != nil {
		replyError(conn, "bad peer or lookup ID")
		return
	}

	ip := limit.IP(conn.RemoteAddr())
	if !cs.reserve(ip) {
		replyError(conn, "relay is busy, try again later")
		return
	}
	defer cs.release(ip)

	token := newToken()
	answer := make(chan end, 1)
	cs.mu.Lock()
	cs.waiting[token] = answer
	cs.mu.Unlock()

	peerID := hash.Short(req.PeerID)
	if err := cs.notifier.Notify(req.PeerID, req.LookupID, token); err != nil {
		cs.forget(token)
		replyError(conn, err.Error())
		return
	}

	timer := time.NewTimer(cs.connect)
	defer timer.Stop()
	var peer end
	select {
	case peer = <-answer:
	case <-timer.C:
		if cs.forget(token) {
			fmt.Printf("[relay] peer %s did not answer\n", peerID)
			replyError(conn, "peer did not answer")
			return
		}
		peer = <-answer // it answered just now
	}
	defer close(peer.done)

	for _, c := range []net.Conn{conn, peer.conn} {
		if err := send(c, protocol.PacketRelayReady, protocol.RelayReadyPayload{}); err != nil {
			return
		}
	}

	fmt.Printf("[relay] circuit to %s opened\n", peerID)
	up, down := splice(end{conn: conn, reader: r}, peer, cs.idle)
	fmt.Printf("[relay] circuit to %s closed: %d bytes up, %d down\n", peerID, up, down)
}

// accept handles a peer answering an INCOMING. The downloader's goroutine
// runs the circuit; this one keeps the connection open until it ends.
func (cs *circuits) accept(conn net.Conn, r *bufio.Reader) {
	conn.SetDeadline(time.Now().Add(setupTimeout))
	var req protocol.RelayAcceptPayload
	if err := readRequest(r, protocol.PacketRelayAccept, &req); err != nil {
		replyError(conn, err.Error())
		return
	}

	cs.mu.Lock()
	answer, ok := cs.waiting[req.Token]
	delete(cs.waiting, req.Token)
	cs.mu.Unlock()
	if !ok {
		replyError(conn, "unknown or expired token")
		return
	}

	done := make(chan struct{})
	answer <- end{conn: conn, reader: r, done: done}
	<-done
}

// reserve counts a new circuit, or returns false if there are too many.
func (cs *circuits) reserve(ip netip.Addr) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.open >= cs.max || !cs.perIP.Acquire(ip) {
		return false
	}
	cs.open++
	return true
}

func (cs *circuits) release(ip netip.Addr) {
	cs.mu.Lock()
	cs.open--
	cs.mu.Unlock()
	cs.perIP.Release(ip)
}

// forget drops a token, returning false if a peer has already claimed it.
func (cs *circuits) forget(token string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	_, ok := cs.waiting[token]
	delete(cs.waiting, token)
	return ok
}

// splice passes bytes both ways until either side closes, or nothing
// moves either way for idle. It returns the bytes passed each way.
func splice(a, b end, idle time.Duration) (aToB, bToA int64) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		aToB = pipe(b.conn, a, &last, idle)
		a.conn.Close()
		b.conn.Close()
	}()
	go func() {
		defer wg.Done()
		bToA = pipe(a.conn, b, &last, idle)
		a.conn.Close()
		b.conn.Close()
	}()
	wg.Wait()
	return aToB, bToA
}

// pipe copies from src to dst. A quiet src is fine while bytes still move
// the other way, as when a peer sends a large chunk to a downloader that
// has nothing to say.
func pipe(dst net.Conn, src end, last *atomic.Int64, idle time.Duration) int64 {
	buf := make([]byte, 32*1024)
	var total int64
	for {
		src.conn.SetReadDeadline(time.Now().Add(idle))
		n, err := src.reader.Read(buf)
		if n > 0 {
			last.Store(time.Now().UnixNano())
			dst.SetWriteDeadline(time.Now().Add(idle))
			if _, err := dst.Write(buf[:n]); err != nil {
				return total
			}
			total += int64(n)
		}
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < idle {
				continue
			}
			return total
		}
	}
}

func readRequest(r *bufio.Reader, packetType string, payload any) error {
	line, err := protocol.ReadLine(r, protocol.MaxServerLine)
	if err != nil {
		return fmt.Errorf("expected %s", packetType)
	}
	packet, err := protocol.Decode(strings.TrimSpace(line))
	if err != nil || packet.Type != packetType {
		return fmt.Errorf("expected %s", packetType)
	}
	if err := protocol.DecodePayload(packet.Payload, payload); err != nil {
		return fmt.Errorf("malformed %s", packetType)
	}
	return nil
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

func replyError(conn net.Conn, message string) {
	send(conn, protocol.PacketError, protocol.ErrorPayload{Message: message})
}

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
