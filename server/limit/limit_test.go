package limit

import (
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestCounter(t *testing.T) {
	c := NewCounter(2)
	a, b := netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("5.6.7.8")
	if !c.Acquire(a) || !c.Acquire(a) {
		t.Fatal("first two should be allowed")
	}
	if c.Acquire(a) {
		t.Error("third should be refused")
	}
	if !c.Acquire(b) {
		t.Error("another IP has its own count")
	}
	c.Release(a)
	if !c.Acquire(a) {
		t.Error("a released slot should be free again")
	}
	c.Release(a)
	c.Release(a)
	c.Release(b)
	if len(c.count) != 0 {
		t.Errorf("counts left behind: %v", c.count)
	}
}

func TestListenerClosesConnectionsOverTheLimit(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := Listener(raw, NewCounter(2))
	defer ln.Close()

	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()

	var clients []net.Conn
	for i := 0; i < 3; i++ {
		c, err := net.Dial("tcp", raw.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		clients = append(clients, c)
	}
	first, second := <-accepted, <-accepted

	// the third is closed by the listener without being handed out
	clients[2].SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := clients[2].Read(make([]byte, 1)); err == nil {
		t.Error("third connection should be closed")
	}
	select {
	case <-accepted:
		t.Fatal("third connection was accepted")
	default:
	}

	// closing one, even twice, frees exactly one slot
	first.Close()
	first.Close()
	c, err := net.Dial("tcp", raw.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case conn := <-accepted:
		conn.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("a connection should be accepted after one closed")
	}
	second.Close()
}

func TestFailures(t *testing.T) {
	f := NewFailures(3, time.Minute)
	now := time.Unix(1000, 0)
	f.now = func() time.Time { return now }
	ip := netip.MustParseAddr("1.2.3.4")

	for i := 0; i < 3; i++ {
		if f.Blocked(ip) {
			t.Fatalf("blocked after %d failures", i)
		}
		f.Add(ip)
	}
	if !f.Blocked(ip) {
		t.Fatal("should be blocked after 3 failures")
	}
	if f.Blocked(netip.MustParseAddr("5.6.7.8")) {
		t.Error("another IP is not blocked")
	}

	now = now.Add(time.Minute)
	if f.Blocked(ip) {
		t.Error("block should end with the window")
	}
	f.Add(netip.MustParseAddr("9.9.9.9"))
	if _, ok := f.seen[ip]; ok {
		t.Error("finished window was not forgotten")
	}
}
