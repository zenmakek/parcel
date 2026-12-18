// Package crypto encrypts peer connections with Noise.
package crypto

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"

	"github.com/flynn/noise"
)

// proofContext separates identity signatures from any other use of the key.
const proofContext = "parcel-noise-static-v1:"

const proofSize = ed25519.PublicKeySize + ed25519.SignatureSize

var suite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

// ErrIdentity means the peer's identity proof did not match its Noise key.
var ErrIdentity = errors.New("peer identity does not match the encrypted session")

// Handshake runs Noise_XXpsk0_25519_ChaChaPoly_SHA256 over conn.
//
// psk is the 32-byte file hash, so a peer that does not know the hash fails
// at the first message. prologue must hold the bytes both sides exchanged in
// the clear before the handshake. Each call makes a new Noise key and signs
// it with priv; the signature travels inside the handshake, so each side
// learns the other's Ed25519 identity and nothing can be replayed.
//
// The caller sets a deadline on conn for the handshake.
func Handshake(conn net.Conn, priv ed25519.PrivateKey, psk, prologue []byte, initiator bool) (*Session, error) {
	if len(psk) != 32 {
		return nil, fmt.Errorf("pre-shared key must be 32 bytes, got %d", len(psk))
	}
	static, err := suite.GenerateKeypair(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate noise key: %w", err)
	}
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:           suite,
		Random:                rand.Reader,
		Pattern:               noise.HandshakeXX,
		Initiator:             initiator,
		Prologue:              prologue,
		StaticKeypair:         static,
		PresharedKey:          psk,
		PresharedKeyPlacement: 0,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create handshake state: %w", err)
	}

	pub := priv.Public().(ed25519.PublicKey)
	proof := make([]byte, 0, proofSize)
	proof = append(proof, pub...)
	proof = append(proof, ed25519.Sign(priv, append([]byte(proofContext), static.Public...))...)

	r := bufio.NewReaderSize(conn, frameBufferSize)
	var first, second *noise.CipherState
	var peerKey ed25519.PublicKey

	// XX: initiator writes messages 1 and 3, responder writes message 2.
	// Messages 2 and 3 carry the identity proofs.
	for i := 0; i < 3; i++ {
		if (i%2 == 0) == initiator {
			var payload, msg []byte
			if i > 0 {
				payload = proof
			}
			msg, first, second, err = hs.WriteMessage(nil, payload)
			if err == nil {
				err = writeFrame(conn, msg)
			}
		} else {
			var frame, payload []byte
			if frame, err = readFrame(r, nil); err == nil {
				payload, first, second, err = hs.ReadMessage(nil, frame)
			}
			if err == nil && i > 0 {
				peerKey, err = checkProof(payload, hs.PeerStatic())
			}
		}
		if err != nil {
			return nil, fmt.Errorf("noise handshake message %d: %w", i+1, err)
		}
	}

	// Split gives the initiator's sending state first
	send, recv := first, second
	if !initiator {
		send, recv = second, first
	}
	return newSession(conn, r, send, recv, peerKey), nil
}

// checkProof verifies that the peer's identity key signed its Noise key.
func checkProof(proof, noiseKey []byte) (ed25519.PublicKey, error) {
	if len(proof) != proofSize {
		return nil, fmt.Errorf("%w: proof is %d bytes", ErrIdentity, len(proof))
	}
	key := ed25519.PublicKey(proof[:ed25519.PublicKeySize])
	signed := append([]byte(proofContext), noiseKey...)
	if !ed25519.Verify(key, signed, proof[ed25519.PublicKeySize:]) {
		return nil, ErrIdentity
	}
	return key, nil
}
