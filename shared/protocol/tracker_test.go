package protocol

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
)

func TestParseLANIPs(t *testing.T) {
	good := []string{"192.168.1.5", "10.0.0.2", "172.16.4.4", "169.254.1.1", "fd00::1", "::ffff:192.168.1.9"}
	addrs, err := ParseLANIPs(good[:4])
	if err != nil || len(addrs) != 4 {
		t.Fatalf("ParseLANIPs(%v) = %v, %v", good[:4], addrs, err)
	}
	for _, ip := range good {
		if _, err := ParseLANIPs([]string{ip}); err != nil {
			t.Errorf("%s should be accepted: %v", ip, err)
		}
	}
	if addrs, _ := ParseLANIPs([]string{"::ffff:192.168.1.9"}); addrs[0].String() != "192.168.1.9" {
		t.Errorf("mapped address kept as %s", addrs[0])
	}

	for _, bad := range []string{"8.8.8.8", "127.0.0.1", "::1", "fe80::1", "fe80::1%eth0", "0.0.0.0", "", "host", "192.168.1.5:9000"} {
		if _, err := ParseLANIPs([]string{bad}); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	if _, err := ParseLANIPs(strings.Fields("10.0.0.1 10.0.0.2 10.0.0.3 10.0.0.4 10.0.0.5")); err == nil {
		t.Error("five addresses should be refused")
	}
}

func TestTrackerProof(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	sig := ed25519.Sign(priv, TrackerProof("abc"))
	key, err := ParsePublicKey(hex.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(key, TrackerProof("abc"), sig) {
		t.Error("proof does not verify")
	}
	if ed25519.Verify(key, TrackerProof("abd"), sig) {
		t.Error("proof verifies for another nonce")
	}
	for _, bad := range []string{"", "zz", hex.EncodeToString(pub[:31])} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Errorf("ParsePublicKey(%q) should fail", bad)
		}
	}
}

func TestPeerListLeavesOutEmptyLANAddrs(t *testing.T) {
	encoded, err := Encode(PacketPeerList, PeerListPayload{
		LookupID: "id",
		Peers:    []PeerInfo{{PeerID: "p", Address: "1.2.3.4:9000"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded, "lan_addrs") {
		t.Errorf("empty LAN addresses were sent: %s", encoded)
	}
}

func FuzzParseLANIPs(f *testing.F) {
	for _, s := range []string{"192.168.1.5", "fd00::1", "8.8.8.8", "::ffff:10.0.0.1", "fe80::1%1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		addrs, err := ParseLANIPs([]string{s})
		if err != nil {
			return
		}
		ip := addrs[0]
		if ip.IsLoopback() || ip.IsUnspecified() || ip.Zone() != "" || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			t.Errorf("accepted %q as %s", s, ip)
		}
	})
}
