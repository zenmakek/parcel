package p2p

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/crypto"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

func makeIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.LoadFrom(t.TempDir())
	if err != nil {
		t.Fatalf("failed to load identity: %v", err)
	}
	return id
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.NewAt(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	return s
}

// share stores data in chunks of chunkSize and marks it complete.
func share(t *testing.T, s *store.Store, data []byte, chunkSize int) *chunk.Manifest {
	t.Helper()
	m, err := chunk.Split(bytes.NewReader(data), chunkSize, s.WriteChunk)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	m.Filename = "test.bin"
	if err := s.WriteManifest(m); err != nil {
		t.Fatalf("WriteManifest failed: %v", err)
	}
	if err := s.MarkComplete(m.FileHash); err != nil {
		t.Fatalf("MarkComplete failed: %v", err)
	}
	return m
}

// startSeeder shares data in 10-byte chunks and returns the seeder, its
// store, the file's manifest and the address to dial.
func startSeeder(t *testing.T, data []byte) (*Seeder, *store.Store, *chunk.Manifest, string) {
	t.Helper()
	s := newStore(t)
	m := share(t, s, data, 10)
	sd, addr := seederFor(t, s)
	return sd, s, m, addr
}

// seederFor serves a store on a free local port.
func seederFor(t *testing.T, s *store.Store) (*Seeder, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sd := NewSeeder(ln, s, makeIdentity(t))
	sd.Start()
	t.Cleanup(sd.Stop)
	return sd, ln.Addr().String()
}

func dial(t *testing.T, addr, fileHash string) *PeerConn {
	t.Helper()
	pc, err := Dial(addr, makeIdentity(t), fileHash, "")
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	t.Cleanup(pc.Close)
	pc.SetDeadline(time.Now().Add(5 * time.Second))
	return pc
}

func TestConnectionAuthenticatesBothSides(t *testing.T) {
	seederID, downloaderID := makeIdentity(t), makeIdentity(t)
	fileHash := hash.HashBytes([]byte("file"))

	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	accepted := make(chan *PeerConn, 1)
	go func() {
		pc, err := accept(b, seederID, func(id string) (string, bool) {
			return fileHash, id == protocol.LookupID(fileHash)
		})
		if err != nil {
			t.Error(err)
		}
		accepted <- pc
	}()

	pc, err := Open(a, downloaderID, fileHash, seederID.PeerID)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	seen := <-accepted
	if pc.RemotePeerID != seederID.PeerID || seen == nil || seen.RemotePeerID != downloaderID.PeerID {
		t.Fatal("peers did not learn each other's identity")
	}
	if seen.FileHash != fileHash {
		t.Errorf("seeder picked file %s", seen.FileHash)
	}
}

func TestUnsharedFileIsRefused(t *testing.T) {
	_, _, _, addr := startSeeder(t, []byte("shared"))
	_, err := Dial(addr, makeIdentity(t), hash.HashBytes([]byte("not shared")), "")
	if err == nil {
		t.Fatal("connected for a file the seeder does not have")
	}
}

func TestIncompleteFileIsNotServed(t *testing.T) {
	_, s, _, addr := startSeeder(t, []byte("shared"))
	partial, _ := chunk.Split(strings.NewReader("half downloaded"), 10, func(*chunk.Chunk) error { return nil })
	s.WriteManifest(partial)

	if _, err := Dial(addr, makeIdentity(t), partial.FileHash, ""); err == nil {
		t.Fatal("connected for a file the seeder has not finished")
	}
}

func TestWrongKeyIsRefused(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("shared"))

	// right lookup ID, wrong key: someone who saw the lookup ID but not the hash
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	preamble, _ := protocol.Preamble(protocol.LookupID(m.FileHash))
	conn.Write(preamble)
	guess := sha256.Sum256([]byte("guess"))
	if _, err := crypto.Handshake(conn, makeIdentity(t).Private, guess[:], preamble, true); err == nil {
		t.Fatal("handshake succeeded without the file hash")
	}
}

func TestWrongPeerIsRejected(t *testing.T) {
	_, _, m, addr := startSeeder(t, []byte("shared"))
	impostor := makeIdentity(t).PeerID
	if _, err := Dial(addr, makeIdentity(t), m.FileHash, impostor); err == nil {
		t.Fatal("accepted a peer with a different identity than expected")
	}
}

func TestOtherProtocolsAreRejectedQuickly(t *testing.T) {
	_, _, _, addr := startSeeder(t, []byte("shared"))
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	// longer than the preamble, so the seeder can judge it at once
	conn.Write([]byte("GET / HTTP/1.1\r\nHost: parcel.example\r\nAccept: */*\r\n\r\n"))
	_, err = conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("seeder answered an HTTP request")
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("seeder kept the connection open instead of closing it")
	}
}
