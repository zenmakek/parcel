package config

import (
	"strings"
	"testing"
)

// setEnv clears every PARCEL_* variable, then applies env.
func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, key := range []string{"PARCEL_RELAY", "PARCEL_TRACKER", "PARCEL_STUN", "PARCEL_P2P_PORT"} {
		t.Setenv(key, env[key])
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Config
	}{
		{
			"defaults",
			nil,
			Config{"139.59.60.82:8080", "139.59.60.82:9090", "139.59.60.82:3478", "9000"},
		},
		{
			"tracker and stun follow the relay host",
			map[string]string{"PARCEL_RELAY": "localhost:8080"},
			Config{"localhost:8080", "localhost:9090", "localhost:3478", "9000"},
		},
		{
			"ipv6 relay",
			map[string]string{"PARCEL_RELAY": "[::1]:8080"},
			Config{"[::1]:8080", "[::1]:9090", "[::1]:3478", "9000"},
		},
		{
			"overrides",
			map[string]string{
				"PARCEL_RELAY":    "relay.test:1",
				"PARCEL_TRACKER":  "tracker.test:2",
				"PARCEL_STUN":     "stun.test:3",
				"PARCEL_P2P_PORT": "9001",
			},
			Config{"relay.test:1", "tracker.test:2", "stun.test:3", "9001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, tt.env)
			got, err := Load()
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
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
