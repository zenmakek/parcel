// Command server runs the Parcel tracker, relay and STUN servers.
package main

import (
	"fmt"
	"net"
	"os"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/server/relay"
	"github.com/zenmakek/parcel/server/stun"
	"github.com/zenmakek/parcel/server/tracker"
)

// maxConnsPerIP is how many connections one IP may hold, across all servers.
const maxConnsPerIP = 128

func main() {
	host := env("PARCEL_HOST", "0.0.0.0")
	conns := limit.NewCounter(maxConnsPerIP)
	tr := tracker.New()

	servers := []struct {
		name  string
		port  string
		serve func(net.Listener) error
	}{
		{"tracker", env("PARCEL_TRACKER_PORT", "9090"), tr.Serve},
		{"relay", env("PARCEL_PORT", "8080"), relay.New(tr).Serve},
		{"stun", env("PARCEL_STUN_PORT", "3478"), stun.New().Serve},
	}

	// listen on every port before serving any, so a taken port stops it all
	listeners := make([]net.Listener, len(servers))
	for i, s := range servers {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, s.port))
		if err != nil {
			fmt.Printf("[parcel] fatal: %s: %v\n", s.name, err)
			os.Exit(1)
		}
		listeners[i] = limit.Listener(ln, conns)
	}

	stopped := make(chan error)
	for i, s := range servers {
		go func() {
			err := s.serve(listeners[i])
			stopped <- fmt.Errorf("%s stopped: %v", s.name, err)
		}()
	}
	fmt.Printf("[parcel] fatal: %v\n", <-stopped)
	os.Exit(1)
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
