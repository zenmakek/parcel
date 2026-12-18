package p2p

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/protocol"
)

// fakeRelay reads a client's HELLO and request, then writes reply in a
// single write.
func fakeRelay(t *testing.T, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		for range 2 {
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
		}
		io.WriteString(conn, reply)
		io.Copy(io.Discard, r) // until the client hangs up
	}()
	return ln.Addr().String()
}

func encode(t *testing.T, packetType string, payload any) string {
	t.Helper()
	line, err := protocol.Encode(packetType, payload)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func TestRelayKeepsBytesBehindReady(t *testing.T) {
	ready := encode(t, protocol.PacketRelayReady, protocol.RelayReadyPayload{})
	addr := fakeRelay(t, ready+"PCL2 from the peer")

	conn, err := AcceptRelay(context.Background(), addr, "token")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len("PCL2 from the peer"))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "PCL2 from the peer" {
		t.Errorf("read %q, %v", got, err)
	}
}

func TestRelayReportsErrors(t *testing.T) {
	refusal := encode(t, protocol.PacketError, protocol.ErrorPayload{Message: "peer is offline"})
	addr := fakeRelay(t, refusal)

	_, err := DialRelay(context.Background(), addr, strings.Repeat("a", 64), strings.Repeat("b", 64))
	if err == nil || err.Error() != "relay: peer is offline" {
		t.Errorf("got %v, want the relay's message", err)
	}
}
