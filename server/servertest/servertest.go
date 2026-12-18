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

	mu   sync.Mutex
	seen bytes.Buffer
}

// Start runs a Server until the test ends.
func Start(t testing.TB) *Server {
	t.Helper()
	s := &Server{}
	tr := tracker.New()
	s.TrackerAddr = s.listen(t, tr.Serve)
	s.RelayAddr = s.listen(t, relay.New(tr).Serve)
	return s
}

// Saw reports whether needle crossed the server.
func (s *Server) Saw(needle []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Contains(s.seen.Bytes(), needle)
}

func (s *Server) listen(t testing.TB, serve func(net.Listener) error) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go serve(&recorder{Listener: ln, s: s})
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String()
}

func (s *Server) record(p []byte) {
	s.mu.Lock()
	s.seen.Write(p)
	s.mu.Unlock()
}

type recorder struct {
	net.Listener
	s *Server
}

func (r *recorder) Accept() (net.Conn, error) {
	conn, err := r.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &recordedConn{Conn: conn, s: r.s}, nil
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
