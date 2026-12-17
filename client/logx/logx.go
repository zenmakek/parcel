// Package logx writes client logs to a file, because the TUI owns the terminal.
package logx

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
)

const (
	fileName   = "parcel.log"
	maxLogSize = 5 * 1024 * 1024 // 5MB
)

// discards output until Init is called
var logger = log.New(io.Discard, "", log.LstdFlags|log.Lmicroseconds)

type logFile struct {
	file *os.File
}

// Init sends log output to parcel.log in dir.
// Closing the result goes back to discarding output.
func Init(dir string) (io.Closer, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create log directory: %w", err)
	}

	path := filepath.Join(dir, fileName)
	rotate(path)

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open log file: %w", err)
	}

	logger.SetOutput(f)
	return &logFile{file: f}, nil
}

// DefaultDir returns ~/.parcel/logs.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(home, ".parcel", "logs"), nil
}

// Printf writes one timestamped line to the log.
func Printf(format string, args ...any) {
	logger.Printf(format, args...)
}

func (l *logFile) Close() error {
	logger.SetOutput(io.Discard)
	return l.file.Close()
}

// rotate moves an oversized log aside. Errors are ignored because
// another running client may have the file open.
func rotate(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= maxLogSize {
		return
	}
	os.Rename(path, path+".old")
}
