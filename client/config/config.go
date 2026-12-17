// Package config holds the client's network addresses.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
)

const (
	defaultRelay   = "139.59.60.82:8080"
	trackerPort    = "9090"
	stunPort       = "3478"
	defaultP2PPort = "9000"
)

// Config holds every address the client dials or listens on.
type Config struct {
	RelayAddr   string
	TrackerAddr string
	STUNAddr    string
	P2PPort     string
}

// Load reads the PARCEL_* environment variables. The tracker and STUN
// servers default to the relay's host, since one binary runs all three.
func Load() (Config, error) {
	relay := getEnv("PARCEL_RELAY", defaultRelay)
	host, err := checkAddr("PARCEL_RELAY", relay)
	if err != nil {
		return Config{}, err
	}

	tracker := getEnv("PARCEL_TRACKER", net.JoinHostPort(host, trackerPort))
	if _, err := checkAddr("PARCEL_TRACKER", tracker); err != nil {
		return Config{}, err
	}

	stun := getEnv("PARCEL_STUN", net.JoinHostPort(host, stunPort))
	if _, err := checkAddr("PARCEL_STUN", stun); err != nil {
		return Config{}, err
	}

	p2pPort := getEnv("PARCEL_P2P_PORT", defaultP2PPort)
	if err := checkPort(p2pPort); err != nil {
		return Config{}, fmt.Errorf("invalid PARCEL_P2P_PORT: %w", err)
	}

	return Config{
		RelayAddr:   relay,
		TrackerAddr: tracker,
		STUNAddr:    stun,
		P2PPort:     p2pPort,
	}, nil
}

// checkAddr validates a host:port address and returns its host.
func checkAddr(name, addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid %s, expected host:port: %w", name, err)
	}
	if host == "" {
		return "", fmt.Errorf("invalid %s %q: missing host", name, addr)
	}
	if err := checkPort(port); err != nil {
		return "", fmt.Errorf("invalid %s %q: %w", name, addr, err)
	}
	return host, nil
}

func checkPort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q must be a number from 1 to 65535", port)
	}
	return nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
