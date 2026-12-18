// Package servertest runs a Parcel server on local ports, for tests.
package servertest

import (
	"bytes"
	"net"
	"sync"
	"testing"

	"github.com/zenmakek/parcel/server/relay"
	"github.com/zenmakek/parcel/server/tracker"
)

// Server is a tracker and a relay on local ports, without the real
// server's connection limits. It keeps a copy of every byte they receive
// or send.
type Server struct {
	TrackerAddr string
	RelayAddr   string

	t     testing.TB
	mu    sync.Mutex
	seen  bytes.Buffer
	lns   []net.Listener
	conns map[net.Conn]struct{}
}

// Start runs a Server until the test ends.
func Start(t testing.TB) *Server {
	t.Helper()
	s := &Server{t: t, TrackerAddr: "127.0.0.1:0", RelayAddr: "127.0.0.1:0"}
	s.TrackerAddr, s.RelayAddr = s.start()
	t.Cleanup(s.Stop)
	return s
}

// Stop closes the listeners and every open connection, as if the server
// had gone down.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ln := range s.lns {
		ln.Close()
	}
	for conn := range s.conns {
		conn.Close()
	}
	s.lns, s.conns = nil, nil
}

// Restart stops the server and starts a new one on the same ports, which
// knows nothing of the old one's clients.
func (s *Server) Restart() {
	s.t.Helper()
	s.Stop()
	s.start()
}

// Saw reports whether needle crossed the server.
func (s *Server) Saw(needle []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Contains(s.seen.Bytes(), needle)
}

// start listens on the server's addresses and returns them, so the first
// start picks free ports and a restart reuses them.
func (s *Server) start() (trackerAddr, relayAddr string) {
	s.t.Helper()
	s.mu.Lock()
	s.conns = make(map[net.Conn]struct{})
	s.mu.Unlock()
	tr := tracker.New()
	return s.listen(s.TrackerAddr, tr.Serve), s.listen(s.RelayAddr, relay.New(tr).Serve)
}

func (s *Server) listen(addr string, serve func(net.Listener) error) string {
	s.t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mu.Lock()
	s.lns = append(s.lns, ln)
	s.mu.Unlock()
	go serve(&recorder{Listener: ln, s: s})
	return ln.Addr().String()
}

func (s *Server) record(p []byte) {
	s.mu.Lock()
	s.seen.Write(p)
	s.mu.Unlock()
}

// track keeps conn so Stop can close it. It reports false, and closes
// conn, if the server has already stopped.
func (s *Server) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns == nil {
		conn.Close()
		return false
	}
	s.conns[conn] = struct{}{}
	return true
}

func (s *Server) untrack(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

type recorder struct {
	net.Listener
	s *Server
}

func (r *recorder) Accept() (net.Conn, error) {
	for {
		conn, err := r.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if r.s.track(conn) {
			return &recordedConn{Conn: conn, s: r.s}, nil
		}
	}
}

type recordedConn struct {
	net.Conn
	s *Server
}

func (c *recordedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.s.record(p[:n])
	return n, err
}

func (c *recordedConn) Write(p []byte) (int, error) {
	c.s.record(p)
	return c.Conn.Write(p)
}

func (c *recordedConn) Close() error {
	c.s.untrack(c.Conn)
	return c.Conn.Close()
}
