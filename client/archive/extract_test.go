package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractRejectsTruncatedArchive(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "big.txt", Mode: 0644, Size: 1000, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	tw.Write(make([]byte, 400)) // the other 600 bytes never arrive
	gz.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "cut.tar.gz")
	os.WriteFile(path, buf.Bytes(), 0644)

	dest := filepath.Join(dir, "out")
	if err := ExtractArchive(path, dest); err == nil {
		t.Fatal("expected an error for a truncated archive")
	}
	if _, err := os.Stat(filepath.Join(dest, "big.txt")); !os.IsNotExist(err) {
		t.Error("partial file was left behind")
	}
}
