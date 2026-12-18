package protocol

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
)

// A sharing client keeps one tracker connection open. It sends REGISTER,
// signs the CHALLENGE in a PROOF and gets REGISTERED. It then sends
// ANNOUNCE, WITHDRAW and PING, each answered in order with ACK, ERROR or
// PONG, and may get INCOMING at any time. Its files are listed while the
// connection lasts. LOOKUP uses a short connection of its own.
//
// Files are named by lookup ID, never by file hash, so servers cannot
// fetch them.

const (
	// TrackerProofPrefix starts the message a client signs to prove its PeerID.
	TrackerProofPrefix = "parcel-tracker-v1:"
	// MaxLANIPs is how many LAN addresses a client may register.
	MaxLANIPs = 4
)

// RegisterPayload opens a tracker session.
type RegisterPayload struct {
	PublicKey string   `json:"public_key"` // hex Ed25519 key; its SHA-256 is the PeerID
	Port      int      `json:"port"`       // where the client accepts peers
	LANIPs    []string `json:"lan_ips,omitempty"`
}

// ChallengePayload carries a random nonce for the client to sign.
type ChallengePayload struct {
	Nonce string `json:"nonce"`
}

// ProofPayload is the hex signature of TrackerProofPrefix + nonce.
type ProofPayload struct {
	Signature string `json:"signature"`
}

// RegisteredPayload confirms a session and gives the address others are told.
type RegisteredPayload struct {
	PeerID  string `json:"peer_id"`
	Address string `json:"address"`
}

// AnnouncePayload lists the client as a source of a file.
type AnnouncePayload struct {
	LookupID string `json:"lookup_id"`
}

// WithdrawPayload stops listing the client for a file.
type WithdrawPayload struct {
	LookupID string `json:"lookup_id"`
}

// IncomingPayload asks the client to accept a relayed connection for a
// file, by sending Token to the relay.
type IncomingPayload struct {
	Token    string `json:"token"`
	LookupID string `json:"lookup_id"`
}

// LookupPayload asks which peers share a file.
type LookupPayload struct {
	LookupID string `json:"lookup_id"`
}

// PeerInfo describes one peer that shares a file.
type PeerInfo struct {
	PeerID   string   `json:"peer_id"`
	Address  string   `json:"address"`             // as the tracker sees it
	LANAddrs []string `json:"lan_addrs,omitempty"` // only for peers on the asker's network
}

// PeerListPayload answers a LOOKUP.
type PeerListPayload struct {
	LookupID string     `json:"lookup_id"`
	Peers    []PeerInfo `json:"peers"`
}

// ErrorPayload says why a request failed.
type ErrorPayload struct {
	Message string `json:"message"`
}

// For a relayed connection the downloader sends the relay HELLO with
// RoleDial, then RELAY_DIAL. The relay asks the peer, through the tracker,
// to connect with HELLO RoleAccept and RELAY_ACCEPT. Both sides then get
// RELAY_READY, or ERROR, and every byte after it is passed between them
// unchanged.

const (
	RoleDial   = "dial"
	RoleAccept = "accept"
)

// RelayDialPayload asks the relay for a connection to a peer.
type RelayDialPayload struct {
	PeerID   string `json:"peer_id"`
	LookupID string `json:"lookup_id"`
}

// RelayAcceptPayload answers an INCOMING.
type RelayAcceptPayload struct {
	Token string `json:"token"`
}

// RelayReadyPayload says the connection is joined.
type RelayReadyPayload struct{}

// TrackerProof returns the message a client signs for nonce.
func TrackerProof(nonce string) []byte {
	return []byte(TrackerProofPrefix + nonce)
}

// ParsePublicKey decodes a hex Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("bad public key")
	}
	return ed25519.PublicKey(b), nil
}

// ParseLANIPs checks the LAN addresses a client registers: at most
// MaxLANIPs, each private or IPv4 link-local. IPv6 link-local addresses
// only work with the dialer's own zone, so they are refused.
func ParseLANIPs(ips []string) ([]netip.Addr, error) {
	if len(ips) > MaxLANIPs {
		return nil, fmt.Errorf("too many LAN addresses: %d", len(ips))
	}
	addrs := make([]netip.Addr, 0, len(ips))
	for _, s := range ips {
		ip, err := netip.ParseAddr(s)
		if err != nil || ip.Zone() != "" {
			return nil, fmt.Errorf("bad LAN address %q", s)
		}
		ip = ip.Unmap()
		if !ip.IsPrivate() && !(ip.Is4() && ip.IsLinkLocalUnicast()) {
			return nil, fmt.Errorf("not a LAN address: %s", ip)
		}
		addrs = append(addrs, ip)
	}
	return addrs, nil
}
