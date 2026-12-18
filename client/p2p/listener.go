package p2p

import (
	"fmt"
	"net"

	"github.com/zenmakek/parcel/client/logx"
)

// Listen opens the port peers connect to. If it is taken, for example by
// a second Parcel on this computer, any free port is used instead.
func Listen(port string) (net.Listener, error) {
	ln, err := net.Listen("tcp", ":"+port)
	if err == nil {
		return ln, nil
	}

	logx.Printf("[p2p] port %s unavailable (%v), using any free port", port, err)
	ln, anyErr := net.Listen("tcp", ":0")
	if anyErr != nil {
		return nil, fmt.Errorf("failed to listen for peers: %w", err)
	}
	return ln, nil
}

// portOf returns the port a listener is bound to.
func portOf(ln net.Listener) int {
	if addr, ok := ln.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	return 0
}
