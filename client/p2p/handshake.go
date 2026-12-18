package p2p

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/zenmakek/parcel/client/crypto"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	handshakeTimeout = 10 * time.Second
	// a peer that sends nothing for this long is treated as gone
	idleTimeout = 30 * time.Second
	readPiece   = 64 * 1024
)

var (
	// errNotShared means a peer asked for a file this client does not share.
	errNotShared = errors.New("file not shared here")
	// errRefused means the peer answered but could not serve the request.
	errRefused = errors.New("peer refused request")
)

// PeerConn is an encrypted connection to an authenticated peer, tied to
// one file.
type PeerConn struct {
	session      *crypto.Session
	reader       *bufio.Reader
	FileHash     string
	RemotePeerID string
	Relayed      bool // set by whoever made a relayed connection
}

// Open starts the downloader's side of a peer connection over conn, which
// may be direct or relayed. If wantPeer is not empty the peer must have
// that PeerID. conn is closed if anything fails.
func Open(conn net.Conn, id *identity.Identity, fileHash, wantPeer string) (*PeerConn, error) {
	pc, err := open(conn, id, fileHash, wantPeer)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return pc, nil
}

func open(conn net.Conn, id *identity.Identity, fileHash, wantPeer string) (*PeerConn, error) {
	key, err := fileKey(fileHash)
	if err != nil {
		return nil, err
	}
	preamble, err := protocol.Preamble(protocol.LookupID(fileHash))
	if err != nil {
		return nil, err
	}

	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	if _, err := conn.Write(preamble); err != nil {
		return nil, fmt.Errorf("failed to open connection: %w", err)
	}
	session, err := crypto.Handshake(conn, id.Private, key, preamble, true)
	if err != nil {
		return nil, fmt.Errorf("handshake failed (the peer may not share this file): %w", err)
	}

	pc := newPeerConn(session, fileHash)
	if wantPeer != "" && pc.RemotePeerID != wantPeer {
		return nil, fmt.Errorf("peer is %s, expected %s", hash.Short(pc.RemotePeerID), hash.Short(wantPeer))
	}
	conn.SetDeadline(time.Time{})
	return pc, nil
}

// accept runs the seeder's side. It reads the opening bytes and finds the
// file they name before any cryptography runs, then uses that file's hash
// as the handshake key. The caller closes conn on error.
func accept(conn net.Conn, id *identity.Identity, find func(lookupID string) (string, bool)) (*PeerConn, error) {
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	preamble := make([]byte, protocol.PreambleSize)
	if _, err := io.ReadFull(conn, preamble); err != nil {
		return nil, fmt.Errorf("failed to read connection opening: %w", err)
	}
	lookupID, err := protocol.ParsePreamble(preamble)
	if err != nil {
		return nil, err
	}
	fileHash, ok := find(lookupID)
	if !ok {
		return nil, errNotShared
	}
	key, err := fileKey(fileHash)
	if err != nil {
		return nil, err
	}

	session, err := crypto.Handshake(conn, id.Private, key, preamble, false)
	if err != nil {
		return nil, fmt.Errorf("handshake failed: %w", err)
	}
	conn.SetDeadline(time.Time{})
	return newPeerConn(session, fileHash), nil
}

func newPeerConn(s *crypto.Session, fileHash string) *PeerConn {
	return &PeerConn{
		session:      s,
		reader:       bufio.NewReaderSize(s, 64*1024),
		FileHash:     fileHash,
		RemotePeerID: hash.HashBytes(s.PeerKey),
	}
}

// fileKey decodes a file hash into the 32-byte key both peers must know.
func fileKey(fileHash string) ([]byte, error) {
	if err := hash.Validate(fileHash); err != nil {
		return nil, err
	}
	return hex.DecodeString(fileHash)
}

// Send encodes and sends one packet.
func (pc *PeerConn) Send(packetType string, payload any) error {
	encoded, err := protocol.Encode(packetType, payload)
	if err != nil {
		return fmt.Errorf("failed to encode packet: %w", err)
	}
	if _, err := pc.session.Write([]byte(encoded)); err != nil {
		return fmt.Errorf("failed to send packet: %w", err)
	}
	return nil
}

// Receive reads the next packet, which may be at most max bytes long.
func (pc *PeerConn) Receive(max int) (*protocol.Packet, error) {
	line, err := protocol.ReadLine(pc.reader, max)
	if err != nil {
		return nil, fmt.Errorf("failed to read packet: %w", err)
	}
	return protocol.Decode(line)
}

// RequestChunk asks for one chunk. Replies come back in request order.
func (pc *PeerConn) RequestChunk(index int) error {
	pc.session.SetWriteDeadline(time.Now().Add(idleTimeout))
	return pc.Send(protocol.PacketChunkRequest, protocol.ChunkRequestPayload{ChunkIndex: index})
}

// ReadChunk reads the reply to the oldest outstanding chunk request, which
// must be for chunk index and hold exactly size bytes. It fails only if the
// peer goes quiet for idleTimeout, so a slow link is not cut off. The bytes
// are not checked against the manifest here.
func (pc *PeerConn) ReadChunk(index, size int) ([]byte, error) {
	pc.session.SetReadDeadline(time.Now().Add(idleTimeout))
	packet, err := pc.Receive(protocol.MaxRequestLine)
	if err != nil {
		return nil, err
	}
	if packet.Type != protocol.PacketChunkResponse {
		return nil, fmt.Errorf("expected CHUNK_RESPONSE got %q", packet.Type)
	}
	var header protocol.ChunkResponsePayload
	if err := protocol.DecodePayload(packet.Payload, &header); err != nil {
		return nil, err
	}
	if header.Error != "" {
		return nil, fmt.Errorf("%w: %s", errRefused, header.Error)
	}
	if header.ChunkIndex != index || header.Size != size {
		return nil, fmt.Errorf("expected chunk %d of %d bytes, got chunk %d of %d bytes",
			index, size, header.ChunkIndex, header.Size)
	}

	data := make([]byte, size)
	for got := 0; got < size; {
		pc.session.SetReadDeadline(time.Now().Add(idleTimeout))
		n, err := pc.reader.Read(data[got:min(size, got+readPiece)])
		got += n
		if err != nil && got < size {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("failed to read chunk %d: %w", index, err)
		}
	}
	return data, nil
}

// SetDeadline sets the read and write deadline of the connection.
func (pc *PeerConn) SetDeadline(t time.Time) error {
	return pc.session.SetDeadline(t)
}

// Close closes the connection.
func (pc *PeerConn) Close() {
	pc.session.Close()
}
