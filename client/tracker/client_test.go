package tracker

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	srv "github.com/zenmakek/parcel/server/tracker"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// server runs a real tracker that can be restarted on the same address.
type server struct {
	t    *testing.T
	addr string

	mu    sync.Mutex
	tr    *srv.Tracker
	ln    net.Listener
	conns []net.Conn
}

func startServer(t *testing.T) *server {
	t.Helper()
	s := &server{t: t}
	s.listen("127.0.0.1:0")
	t.Cleanup(s.stop)
	return s
}

func (s *server) listen(addr string) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mu.Lock()
	s.addr, s.ln, s.tr = ln.Addr().String(), ln, srv.New()
	tr := s.tr
	s.mu.Unlock()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			go tr.Serve(&oneConn{conn: conn})
		}
	}()
}

func (s *server) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ln.Close()
	for _, c := range s.conns {
		c.Close()
	}
	s.conns = nil
}

// restart drops every connection and starts an empty tracker.
func (s *server) restart() {
	s.stop()
	s.listen(s.addr)
}

func (s *server) tracker() *srv.Tracker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tr
}

// oneConn is a listener that hands out one connection, so the real
// Serve handles connections the test can close.
type oneConn struct {
	conn net.Conn
	done bool
}

func (l *oneConn) Accept() (net.Conn, error) {
	if l.done {
		return nil, net.ErrClosed
	}
	l.done = true
	return l.conn, nil
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.conn.LocalAddr() }

func makeIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.LoadFrom(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func peersOf(t *testing.T, addr, lookupID string) []Peer {
	t.Helper()
	peers, err := Lookup(context.Background(), addr, lookupID)
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	return peers
}

var fileID = protocol.LookupID(hash.HashBytes([]byte("file")))

func TestClientListsFiles(t *testing.T) {
	s := startServer(t)
	id := makeIdentity(t)
	c := Start(s.addr, id, 9000, nil)
	defer c.Close()

	c.Announce(fileID)
	waitFor(t, "the file to be listed", func() bool { return len(peersOf(t, s.addr, fileID)) == 1 })
	p := peersOf(t, s.addr, fileID)[0]
	if p.PeerID != id.PeerID || p.Addrs[len(p.Addrs)-1] != "127.0.0.1:9000" {
		t.Errorf("listed as %+v", p)
	}
	if st := c.State(); !st.Online || st.Address != "127.0.0.1:9000" || st.Err != nil {
		t.Errorf("state %+v", st)
	}

	c.Withdraw(fileID)
	waitFor(t, "the file to be unlisted", func() bool { return len(peersOf(t, s.addr, fileID)) == 0 })

	c.Announce(fileID)
	waitFor(t, "the file to be listed again", func() bool { return len(peersOf(t, s.addr, fileID)) == 1 })
	c.Close()
	waitFor(t, "Close to unlist the file", func() bool { return len(peersOf(t, s.addr, fileID)) == 0 })
	if c.State().Online {
		t.Error("still online after Close")
	}
}

func TestClientComesBackAfterTrackerRestart(t *testing.T) {
	first := firstRetry
	firstRetry = 50 * time.Millisecond
	defer func() { firstRetry = first }()

	s := startServer(t)
	c := Start(s.addr, makeIdentity(t), 9000, nil)
	defer c.Close()
	c.Announce(fileID)
	waitFor(t, "the file to be listed", func() bool { return len(peersOf(t, s.addr, fileID)) == 1 })

	s.restart()
	waitFor(t, "the file to be listed again", func() bool { return len(peersOf(t, s.addr, fileID)) == 1 })
	if !c.State().Online {
		t.Error("not online after reconnecting")
	}
}

func TestIncomingReachesClient(t *testing.T) {
	s := startServer(t)
	id := makeIdentity(t)
	got := make(chan [2]string, 1)
	c := Start(s.addr, id, 9000, func(token, lookupID string) { got <- [2]string{token, lookupID} })
	defer c.Close()
	c.Announce(fileID)
	waitFor(t, "the file to be listed", func() bool { return len(peersOf(t, s.addr, fileID)) == 1 })

	if err := s.tracker().Notify(id.PeerID, fileID, "token-1"); err != nil {
		t.Fatalf("Notify failed: %v", err)
	}
	select {
	case in := <-got:
		if in != [2]string{"token-1", fileID} {
			t.Errorf("got %v", in)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("INCOMING never reached the client")
	}
}

func deadAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestClientReportsOffline(t *testing.T) {
	c := Start(deadAddress(t), makeIdentity(t), 9000, nil)
	defer c.Close()
	waitFor(t, "the failure to show", func() bool { return errors.Is(c.State().Err, ErrUnreachable) })
	if c.State().Online {
		t.Error("online without a tracker")
	}
}

func TestLookupFailures(t *testing.T) {
	if _, err := Lookup(context.Background(), deadAddress(t), fileID); !errors.Is(err, ErrUnreachable) {
		t.Errorf("unreachable tracker: got %v", err)
	}

	s := startServer(t)
	if _, err := Lookup(context.Background(), s.addr, "not-a-lookup-id"); err == nil {
		t.Error("tracker should refuse a bad lookup ID")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Lookup(ctx, s.addr, fileID); err == nil {
		t.Error("cancelled lookup should fail")
	}
}

func TestLANIPs(t *testing.T) {
	ips := LANIPs()
	if len(ips) > protocol.MaxLANIPs {
		t.Errorf("%d addresses", len(ips))
	}
	if _, err := protocol.ParseLANIPs(ips); err != nil {
		t.Errorf("tracker would refuse %v: %v", ips, err)
	}
}
