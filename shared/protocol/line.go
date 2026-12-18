package protocol

import (
	"bufio"
	"errors"
)

const (
	MaxServerLine = 64 * 1024        // packets sent to or from a server
	MaxPeerLine   = 16 * 1024 * 1024 // manifests and chunks between peers
)

// ErrLineTooLong is returned when a packet exceeds its size limit.
var ErrLineTooLong = errors.New("packet too long")

// ReadLine reads up to and including the next newline, like ReadString,
// but fails once the line exceeds max bytes.
func ReadLine(r *bufio.Reader, max int) (string, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > max {
			return "", ErrLineTooLong
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return "", err
		}
		return string(line), nil
	}
}
