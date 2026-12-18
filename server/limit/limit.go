// Package limit stops one address from using up the servers, by holding
// too many connections or guessing too often.
package limit

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

// IP returns the IP of a connection's remote end, or the zero Addr if it
// has none, as with in-memory pipes.
func IP(addr net.Addr) netip.Addr {
	if tcp, ok := addr.(*net.TCPAddr); ok {
		return tcp.AddrPort().Addr().Unmap()
	}
	return netip.Addr{}
}

// Counter allows each IP at most max of something at once.
type Counter struct {
	max   int
	mu    sync.Mutex
	count map[netip.Addr]int
}

func NewCounter(max int) *Counter {
	return &Counter{max: max, count: make(map[netip.Addr]int)}
}

// Acquire takes one for ip, or returns false if it has max already.
func (c *Counter) Acquire(ip netip.Addr) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.count[ip] >= c.max {
		return false
	}
	c.count[ip]++
	return true
}

// Release gives back one taken by Acquire.
func (c *Counter) Release(ip netip.Addr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.count[ip] <= 1 {
		delete(c.count, ip)
		return
	}
	c.count[ip]--
}

// Listener closes connections from an IP that already has the most c
// allows, as soon as they arrive. Each accepted connection is counted
// until it is closed.
func Listener(ln net.Listener, c *Counter) net.Listener {
	return &listener{Listener: ln, counter: c}
}

type listener struct {
	net.Listener
	counter *Counter
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip := IP(conn.RemoteAddr())
		if !l.counter.Acquire(ip) {
			conn.Close()
			continue
		}
		return &countedConn{Conn: conn, release: sync.OnceFunc(func() { l.counter.Release(ip) })}, nil
	}
}

type countedConn struct {
	net.Conn
	release func()
}

func (c *countedConn) Close() error {
	c.release()
	return c.Conn.Close()
}

// Failures blocks an IP that fails max times within one window, until
// that window ends.
type Failures struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu        sync.Mutex
	seen      map[netip.Addr]*failures
	lastSweep time.Time
}

type failures struct {
	since time.Time
	count int
}

func NewFailures(max int, window time.Duration) *Failures {
	return &Failures{max: max, window: window, now: time.Now, seen: make(map[netip.Addr]*failures)}
}

// Blocked reports whether ip has failed too often lately.
func (f *Failures) Blocked(ip netip.Addr) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.current(ip)
	return e != nil && e.count >= f.max
}

// Add records a failure for ip.
func (f *Failures) Add(ip netip.Addr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e := f.current(ip); e != nil {
		e.count++
	} else {
		f.seen[ip] = &failures{since: f.now(), count: 1}
	}
	f.sweep()
}

// current returns ip's failures in the window still running, if any.
func (f *Failures) current(ip netip.Addr) *failures {
	e := f.seen[ip]
	if e == nil || f.now().Sub(e.since) >= f.window {
		return nil
	}
	return e
}

// sweep forgets finished windows, at most once per window.
func (f *Failures) sweep() {
	now := f.now()
	if now.Sub(f.lastSweep) < f.window {
		return
	}
	f.lastSweep = now
	for ip, e := range f.seen {
		if now.Sub(e.since) >= f.window {
			delete(f.seen, ip)
		}
	}
}
