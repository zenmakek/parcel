package crypto

import (
	"bufio"
	"crypto/ed25519"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/flynn/noise"
)

const (
	tagSize         = 16
	maxPlaintext    = noise.MaxMsgLen - tagSize // per frame
	frameBufferSize = noise.MaxMsgLen + 2
)

// Session is an encrypted connection. Writes may come from several
// goroutines; reads from one at a time. Deadlines and Close come from
// the embedded net.Conn.
type Session struct {
	net.Conn
	r       *bufio.Reader
	send    *noise.CipherState
	recv    *noise.CipherState
	wmu     sync.Mutex
	wbuf    []byte
	rbuf    []byte
	left    []byte // decrypted bytes not yet read
	PeerKey ed25519.PublicKey
}

func newSession(conn net.Conn, r *bufio.Reader, send, recv *noise.CipherState, peerKey ed25519.PublicKey) *Session {
	return &Session{
		Conn:    conn,
		r:       r,
		send:    send,
		recv:    recv,
		rbuf:    make([]byte, noise.MaxMsgLen),
		PeerKey: peerKey,
	}
}

// Write encrypts p as one or more frames of at most 64 KB.
func (s *Session) Write(p []byte) (int, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()

	written := 0
	for len(p) > 0 {
		n := min(len(p), maxPlaintext)
		frame, err := s.send.Encrypt(append(s.wbuf[:0], 0, 0), nil, p[:n])
		if err != nil {
			return written, fmt.Errorf("encrypt failed: %w", err)
		}
		binary.BigEndian.PutUint16(frame, uint16(len(frame)-2))
		s.wbuf = frame
		if _, err := s.Conn.Write(frame); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// Read returns decrypted bytes, keeping any that do not fit in p.
func (s *Session) Read(p []byte) (int, error) {
	for len(s.left) == 0 {
		frame, err := readFrame(s.r, s.rbuf)
		if err != nil {
			return 0, err
		}
		if s.left, err = s.recv.Decrypt(frame[:0], nil, frame); err != nil {
			return 0, fmt.Errorf("decrypt failed: %w", err)
		}
	}
	n := copy(p, s.left)
	s.left = s.left[n:]
	return n, nil
}

// writeFrame writes a length-prefixed frame in a single write.
func writeFrame(w io.Writer, data []byte) error {
	frame := binary.BigEndian.AppendUint16(make([]byte, 0, len(data)+2), uint16(len(data)))
	if _, err := w.Write(append(frame, data...)); err != nil {
		return fmt.Errorf("failed to write frame: %w", err)
	}
	return nil
}

// readFrame reads one length-prefixed frame into buf, or a new slice if buf is nil.
func readFrame(r io.Reader, buf []byte) ([]byte, error) {
	var length [2]byte
	if _, err := io.ReadFull(r, length[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(length[:]))
	if buf == nil {
		buf = make([]byte, n)
	}
	frame := buf[:n]
	if _, err := io.ReadFull(r, frame); err != nil {
		return nil, fmt.Errorf("failed to read frame: %w", err)
	}
	return frame, nil
}
