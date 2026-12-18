// Package config holds the client's addresses and folders.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

const (
	defaultRelay   = "139.59.60.82:8080"
	trackerPort    = "9090"
	stunPort       = "3478"
	defaultP2PPort = "9000"
)

// Config holds every address the client dials or listens on, and the
// folders it uses.
type Config struct {
	RelayAddr   string
	TrackerAddr string
	STUNAddr    string
	P2PPort     string
	Home        string // keys, store and logs
	Downloads   string // where received files are saved
	ForceRelay  bool   // never connect to peers directly, to test the relay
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

	home, downloads := os.Getenv("PARCEL_HOME"), os.Getenv("PARCEL_DOWNLOADS")
	if home == "" || downloads == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("failed to find your home folder, set PARCEL_HOME and PARCEL_DOWNLOADS: %w", err)
		}
		if home == "" {
			home = filepath.Join(user, ".parcel")
		}
		if downloads == "" {
			downloads = filepath.Join(user, "Downloads")
		}
	}

	forceRelay := false
	if v := os.Getenv("PARCEL_FORCE_RELAY"); v != "" {
		if forceRelay, err = strconv.ParseBool(v); err != nil {
			return Config{}, fmt.Errorf("invalid PARCEL_FORCE_RELAY %q: use 1 or 0", v)
		}
	}

	return Config{
		RelayAddr:   relay,
		TrackerAddr: tracker,
		STUNAddr:    stun,
		P2PPort:     p2pPort,
		Home:        home,
		Downloads:   downloads,
		ForceRelay:  forceRelay,
	}, nil
}

// IdentityDir holds the client's keys.
func (c Config) IdentityDir() string { return filepath.Join(c.Home, "identity") }

// StoreDir holds chunks and the index of files.
func (c Config) StoreDir() string { return filepath.Join(c.Home, "store") }

// LogDir holds the log file.
func (c Config) LogDir() string { return filepath.Join(c.Home, "logs") }

// LockPath is held while Parcel runs, so only one runs per home folder.
func (c Config) LockPath() string { return filepath.Join(c.Home, "parcel.lock") }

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
