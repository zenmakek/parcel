package transfer

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/shared/protocol"
)

// receiveFrom runs ReceiveFile against a fake relay that sends the
// transfer header and body in a single write.
func receiveFrom(t *testing.T, filename string, size int64, body string) (string, string, error) {
	t.Helper()
	client, relay := net.Pipe()
	client.SetDeadline(time.Now().Add(3 * time.Second))

	go func() {
		defer relay.Close()
		r := bufio.NewReader(relay)
		r.ReadString('\n') // hello
		r.ReadString('\n') // join
		header, _ := protocol.Encode(protocol.PacketTransferInit, protocol.TransferInitPayload{Filename: filename, Size: size})
		relay.Write([]byte(header + body))
	}()

	dir := t.TempDir()
	path, _, err := ReceiveFile(client, "123456", dir)
	client.Close()
	return dir, path, err
}

func TestReceiveKeepsBytesSentWithHeader(t *testing.T) {
	_, path, err := receiveFrom(t, "a.txt", 5, "hello")
	if err != nil {
		t.Fatalf("ReceiveFile failed: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "hello" {
		t.Errorf("got %q", got)
	}
}

func TestReceiveStaysInDownloadDir(t *testing.T) {
	dir, path, err := receiveFrom(t, "../../evil.txt", 1, "x")
	if err != nil {
		t.Fatalf("ReceiveFile failed: %v", err)
	}
	if filepath.Dir(path) != dir {
		t.Errorf("file was written outside the download folder: %s", path)
	}
}

func TestReceiveRejectsBadTransfers(t *testing.T) {
	for _, tt := range []struct {
		name string
		size int64
		body string
	}{
		{"truncated", 100, strings.Repeat("x", 40)},
		{"negative size", -1, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, _, err := receiveFrom(t, "a.txt", tt.size, tt.body)
			if err == nil {
				t.Fatal("expected an error")
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Error("partial file was left behind")
			}
		})
	}
}
