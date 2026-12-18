package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type result struct {
	s   *Session
	err error
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

// pair runs both sides of a handshake over an in-memory connection.
func pair(t *testing.T, a, b ed25519.PrivateKey, pskA, pskB []byte) (result, result) {
	t.Helper()
	c1, c2 := net.Pipe()
	t.Cleanup(func() { c1.Close(); c2.Close() })
	c1.SetDeadline(time.Now().Add(5 * time.Second))
	c2.SetDeadline(time.Now().Add(5 * time.Second))

	prologue := []byte("PCL2 test")
	ch := make(chan result, 1)
	go func() {
		s, err := Handshake(c2, b, pskB, prologue, false)
		if err != nil {
			c2.Close() // lets the other side see the failure
		}
		ch <- result{s, err}
	}()
	s, err := Handshake(c1, a, pskA, prologue, true)
	if err != nil {
		c1.Close()
	}
	return result{s, err}, <-ch
}

func psk(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func TestHandshakeLearnsIdentities(t *testing.T) {
	a, b := newKey(t), newKey(t)
	ra, rb := pair(t, a, b, psk("file"), psk("file"))
	if ra.err != nil || rb.err != nil {
		t.Fatalf("handshake failed: %v / %v", ra.err, rb.err)
	}
	if !ra.s.PeerKey.Equal(b.Public()) || !rb.s.PeerKey.Equal(a.Public()) {
		t.Fatal("peers learned the wrong identities")
	}

	go ra.s.Write([]byte("hello"))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(rb.s, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("got %q, %v", buf, err)
	}
}

func TestWrongKeyIsRejected(t *testing.T) {
	ra, rb := pair(t, newKey(t), newKey(t), psk("guess"), psk("file"))
	if ra.err == nil || rb.err == nil {
		t.Fatal("a peer without the file hash completed the handshake")
	}
	// the responder learns nothing and gives nothing away
	if want := "message 1"; !bytes.Contains([]byte(rb.err.Error()), []byte(want)) {
		t.Errorf("responder should fail at the first message, got: %v", rb.err)
	}
}

func TestEveryConnectionUsesANewKey(t *testing.T) {
	a, b := newKey(t), newKey(t)
	first, _ := pair(t, a, b, psk("f"), psk("f"))
	second, _ := pair(t, a, b, psk("f"), psk("f"))
	if first.err != nil || second.err != nil {
		t.Fatal("handshake failed")
	}
	if first.s.recv.UnsafeKey() == second.s.recv.UnsafeKey() {
		t.Error("two connections share a key")
	}
}

func TestForgedProofIsRejected(t *testing.T) {
	priv := newKey(t)
	realNoiseKey, otherNoiseKey := make([]byte, 32), make([]byte, 32)
	rand.Read(realNoiseKey)
	rand.Read(otherNoiseKey)

	// a proof copied from another session signs a different Noise key
	proof := append([]byte{}, priv.Public().(ed25519.PublicKey)...)
	proof = append(proof, ed25519.Sign(priv, append([]byte(proofContext), otherNoiseKey...))...)

	if _, err := checkProof(proof, realNoiseKey); !errors.Is(err, ErrIdentity) {
		t.Errorf("expected ErrIdentity, got %v", err)
	}
	if _, err := checkProof(proof[:50], realNoiseKey); !errors.Is(err, ErrIdentity) {
		t.Errorf("expected ErrIdentity for a short proof, got %v", err)
	}
}

func TestLargeWritesAndSmallReads(t *testing.T) {
	ra, rb := pair(t, newKey(t), newKey(t), psk("f"), psk("f"))
	if ra.err != nil || rb.err != nil {
		t.Fatal("handshake failed")
	}

	msg := make([]byte, 5*1024*1024+17) // spans many frames
	rand.Read(msg)
	go ra.s.Write(msg)

	got := make([]byte, 0, len(msg))
	buf := make([]byte, 4096)
	for len(got) < len(msg) {
		n, err := rb.s.Read(buf)
		if err != nil {
			t.Fatalf("read failed after %d bytes: %v", len(got), err)
		}
		got = append(got, buf[:n]...)
	}
	if !bytes.Equal(got, msg) {
		t.Fatal("message changed in transit")
	}
}

func TestConcurrentWritesStayWhole(t *testing.T) {
	ra, rb := pair(t, newKey(t), newKey(t), psk("f"), psk("f"))
	if ra.err != nil || rb.err != nil {
		t.Fatal("handshake failed")
	}

	const writers, size = 8, 200000
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(b byte) {
			defer wg.Done()
			ra.s.Write(bytes.Repeat([]byte{b}, size))
		}(byte('a' + w))
	}

	got := make([]byte, writers*size)
	if _, err := io.ReadFull(rb.s, got); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for i := 0; i < len(got); i += size {
		if !bytes.Equal(got[i:i+size], bytes.Repeat(got[i:i+1], size)) {
			t.Fatal("writes were interleaved")
		}
	}
}

// flipper changes one byte of everything written after the handshake.
type flipper struct {
	net.Conn
	armed bool
}

func (f *flipper) Write(p []byte) (int, error) {
	if f.armed && len(p) > 10 {
		p = append([]byte{}, p...)
		p[10] ^= 1
	}
	return f.Conn.Write(p)
}

func TestTamperedDataIsRejected(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	evil := &flipper{Conn: c1}

	ch := make(chan result, 1)
	go func() {
		s, err := Handshake(c2, newKey(t), psk("f"), nil, false)
		ch <- result{s, err}
	}()
	sa, err := Handshake(evil, newKey(t), psk("f"), nil, true)
	rb := <-ch
	if err != nil || rb.err != nil {
		t.Fatalf("handshake failed: %v / %v", err, rb.err)
	}

	evil.armed = true
	go sa.Write([]byte("transfer 100 coins to alice"))
	if _, err := rb.s.Read(make([]byte, 64)); err == nil {
		t.Fatal("tampered data was accepted")
	}
}
