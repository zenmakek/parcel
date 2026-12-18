package protocol

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadLine(t *testing.T) {
	long := strings.Repeat("x", 10000) // longer than bufio's buffer
	r := bufio.NewReader(strings.NewReader("short\n" + long + "\nrest"))

	if got, err := ReadLine(r, 100); err != nil || got != "short\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := ReadLine(r, 20000); err != nil || got != long+"\n" {
		t.Fatalf("long line: got %d bytes, %v", len(got), err)
	}
	if _, err := ReadLine(r, 100); err != io.EOF {
		t.Fatalf("expected EOF for an unfinished line, got %v", err)
	}
}

func TestReadLineLimit(t *testing.T) {
	r := bufio.NewReader(strings.NewReader(strings.Repeat("x", 50000)))
	if _, err := ReadLine(r, 8192); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
}
