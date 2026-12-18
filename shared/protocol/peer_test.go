package protocol

import (
	"strings"
	"testing"

	"github.com/zenmakek/parcel/shared/hash"
)

func TestLookupIDHidesTheHash(t *testing.T) {
	fileHash := hash.HashBytes([]byte("a file"))
	id := LookupID(fileHash)

	if err := hash.Validate(id); err != nil {
		t.Fatalf("lookup ID is not a hash: %v", err)
	}
	if id == fileHash || strings.Contains(id, fileHash[:16]) {
		t.Error("lookup ID reveals the file hash")
	}
	if LookupID(strings.ToUpper(fileHash)) != id {
		t.Error("a code typed in capitals gives a different lookup ID")
	}
	if LookupID(hash.HashBytes([]byte("another file"))) == id {
		t.Error("two files share a lookup ID")
	}
}

func TestPreambleRoundTrip(t *testing.T) {
	id := LookupID(hash.HashBytes([]byte("x")))
	b, err := Preamble(id)
	if err != nil {
		t.Fatalf("Preamble failed: %v", err)
	}
	if len(b) != PreambleSize || !strings.HasPrefix(string(b), PeerMagic) {
		t.Fatalf("bad preamble %q", b)
	}
	got, err := ParsePreamble(b)
	if err != nil || got != id {
		t.Fatalf("ParsePreamble = %q, %v", got, err)
	}
}

func TestParsePreambleRejectsOtherProtocols(t *testing.T) {
	for _, in := range []string{
		"",
		"PCL2",
		`{"type":"HELLO","payload":{}}` + "\n",
		"GET / HTTP/1.1\r\nHost: x\r\n\r\n!!!!!",
		"PCL1" + strings.Repeat("a", 32),
	} {
		if _, err := ParsePreamble([]byte(in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if _, err := Preamble("not hex"); err == nil {
		t.Error("Preamble accepted a bad lookup ID")
	}
}

func FuzzParsePreamble(f *testing.F) {
	good, _ := Preamble(LookupID("ab"))
	f.Add(good)
	f.Add([]byte("PCL2"))
	f.Fuzz(func(t *testing.T, b []byte) {
		id, err := ParsePreamble(b)
		if err != nil {
			return
		}
		again, err := Preamble(id)
		if err != nil || string(again) != string(b) {
			t.Fatalf("round trip changed %x", b)
		}
	})
}
