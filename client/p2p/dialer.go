package p2p

import (
	"fmt"
	"net"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/hash"
)

const dialTimeout = 10 * time.Second

// Dial connects directly to a peer at address and opens an encrypted
// connection for fileHash. If wantPeer is not empty the peer must have
// that PeerID.
func Dial(address string, id *identity.Identity, fileHash, wantPeer string) (*PeerConn, error) {
	conn, err := net.DialTimeout("tcp", address, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to peer at %s: %w", address, err)
	}

	pc, err := Open(conn, id, fileHash, wantPeer)
	if err != nil {
		return nil, fmt.Errorf("peer at %s: %w", address, err)
	}

	logx.Printf("[p2p] connected to peer %s at %s", hash.Short(pc.RemotePeerID), address)
	return pc, nil
}
