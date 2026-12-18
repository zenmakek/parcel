package stun

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/zenmakek/parcel/shared/protocol"
)

// Server listens for STUN requests and responds with
// the caller's observed public IP and port.
type Server struct {
	listener net.Listener
}

func New() *Server {
	return &Server{}
}

// Serve handles connections from ln until it is closed.
func (s *Server) Serve(ln net.Listener) error {
	s.listener = ln
	fmt.Printf("[stun] listening on %s\n", ln.Addr())

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			fmt.Printf("[stun] accept error: %v\n", err)
			time.Sleep(500 * time.Millisecond)
			continue
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)

	line, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		return
	}

	packet, err := protocol.Decode(strings.TrimSpace(line))
	if err != nil || packet.Type != protocol.PacketSTUNRequest {
		return
	}

	// The observed address is what the OS reports as the remote address.
	// For a peer behind NAT this is their public IP:port.
	observedAddr := conn.RemoteAddr().String()

	resp, err := protocol.Encode(protocol.PacketSTUNResponse, protocol.STUNResponsePayload{
		ObservedAddress: observedAddr,
	})
	if err != nil {
		return
	}

	fmt.Fprint(conn, resp)
	fmt.Printf("[stun] %s observed as %s\n", conn.RemoteAddr(), observedAddr)
}
