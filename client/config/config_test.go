package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setEnv clears every PARCEL_* variable, then applies env.
func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, key := range []string{
		"PARCEL_RELAY", "PARCEL_TRACKER", "PARCEL_STUN", "PARCEL_P2P_PORT",
		"PARCEL_HOME", "PARCEL_DOWNLOADS", "PARCEL_FORCE_RELAY",
	} {
		t.Setenv(key, env[key])
	}
}

type addrs struct{ relay, tracker, stun, port string }

func TestLoadAddresses(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want addrs
	}{
		{
			"defaults",
			nil,
			addrs{"139.59.60.82:8080", "139.59.60.82:9090", "139.59.60.82:3478", "9000"},
		},
		{
			"tracker and stun follow the relay host",
			map[string]string{"PARCEL_RELAY": "localhost:8080"},
			addrs{"localhost:8080", "localhost:9090", "localhost:3478", "9000"},
		},
		{
			"ipv6 relay",
			map[string]string{"PARCEL_RELAY": "[::1]:8080"},
			addrs{"[::1]:8080", "[::1]:9090", "[::1]:3478", "9000"},
		},
		{
			"overrides",
			map[string]string{
				"PARCEL_RELAY":    "relay.test:1",
				"PARCEL_TRACKER":  "tracker.test:2",
				"PARCEL_STUN":     "stun.test:3",
				"PARCEL_P2P_PORT": "9001",
			},
			addrs{"relay.test:1", "tracker.test:2", "stun.test:3", "9001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, tt.env)
			c, err := Load()
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if got := (addrs{c.RelayAddr, c.TrackerAddr, c.STUNAddr, c.P2PPort}); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadFolders(t *testing.T) {
	setEnv(t, nil)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	user, _ := os.UserHomeDir()
	if c.Home != filepath.Join(user, ".parcel") || c.Downloads != filepath.Join(user, "Downloads") || c.ForceRelay {
		t.Errorf("defaults: %+v", c)
	}
	if c.StoreDir() != filepath.Join(user, ".parcel", "store") || c.IdentityDir() != filepath.Join(user, ".parcel", "identity") {
		t.Errorf("store %s, identity %s", c.StoreDir(), c.IdentityDir())
	}

	home, downloads := t.TempDir(), t.TempDir()
	setEnv(t, map[string]string{"PARCEL_HOME": home, "PARCEL_DOWNLOADS": downloads, "PARCEL_FORCE_RELAY": "1"})
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Home != home || c.Downloads != downloads || !c.ForceRelay {
		t.Errorf("overrides: %+v", c)
	}
	if c.LockPath() != filepath.Join(home, "parcel.lock") || c.LogDir() != filepath.Join(home, "logs") {
		t.Errorf("lock %s, logs %s", c.LockPath(), c.LogDir())
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	tests := []struct {
		name, key, val string
	}{
		{"no port", "PARCEL_RELAY", "nonsense"},
		{"no host", "PARCEL_RELAY", ":8080"},
		{"port out of range", "PARCEL_RELAY", "localhost:70000"},
		{"bad tracker", "PARCEL_TRACKER", "localhost"},
		{"bad stun", "PARCEL_STUN", "localhost:abc"},
		{"p2p port not a number", "PARCEL_P2P_PORT", "abc"},
		{"p2p port zero", "PARCEL_P2P_PORT", "0"},
		{"force relay not yes or no", "PARCEL_FORCE_RELAY", "maybe"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, map[string]string{tt.key: tt.val})
			_, err := Load()
			if err == nil {
				t.Fatalf("expected an error for %s=%q", tt.key, tt.val)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("error should name %s: %v", tt.key, err)
			}
		})
	}
}
