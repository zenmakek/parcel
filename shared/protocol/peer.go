package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PeerMagic opens every peer connection. The 32-byte lookup ID follows,
// in the clear, so the seeder knows which file's key to use.
const (
	PeerMagic    = "PCL2"
	PreambleSize = len(PeerMagic) + 32
)

// MaxRequestLine bounds a request from a downloader to a seeder.
const MaxRequestLine = 1024

var errPreamble = errors.New("not a Parcel peer connection")

// LookupID is what the tracker, the relay and anyone watching see instead
// of a file hash. It cannot be turned back into the hash, which is also
// the key needed to download the file.
func LookupID(fileHash string) string {
	sum := sha256.Sum256([]byte("parcel-lookup-v1:" + strings.ToLower(fileHash)))
	return hex.EncodeToString(sum[:])
}

// Preamble returns the opening bytes of a connection for lookupID.
func Preamble(lookupID string) ([]byte, error) {
	id, err := hex.DecodeString(lookupID)
	if err != nil || len(id) != 32 {
		return nil, fmt.Errorf("invalid lookup ID %q", lookupID)
	}
	return append([]byte(PeerMagic), id...), nil
}

// ParsePreamble returns the lookup ID from a connection's opening bytes.
func ParsePreamble(b []byte) (string, error) {
	if len(b) != PreambleSize || string(b[:len(PeerMagic)]) != PeerMagic {
		return "", errPreamble
	}
	return hex.EncodeToString(b[len(PeerMagic):]), nil
}
