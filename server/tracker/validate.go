package tracker

import (
	"fmt"
	"net"
	"strconv"

	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	maxHostLen     = 255
	maxFilenameLen = 1024
)

func validateAnnounce(p protocol.AnnouncePayload) error {
	if err := hash.Validate(p.FileHash); err != nil {
		return fmt.Errorf("bad file hash: %w", err)
	}
	if err := hash.Validate(p.PeerID); err != nil {
		return fmt.Errorf("bad peer ID: %w", err)
	}
	if len(p.Filename) > maxFilenameLen {
		return fmt.Errorf("filename too long: %d bytes", len(p.Filename))
	}

	host, port, err := net.SplitHostPort(p.Address)
	if err != nil {
		return fmt.Errorf("bad address: %w", err)
	}
	if host == "" || len(host) > maxHostLen {
		return fmt.Errorf("bad address: invalid host")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("bad address: invalid port %q", port)
	}
	return nil
}
