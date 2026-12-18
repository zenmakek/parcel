package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func compressToFile(t *testing.T, src string) (string, *Summary) {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "out.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := CompressFolder(src, f)
	if err != nil {
		t.Fatalf("CompressFolder failed: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return archivePath, sum
}

func TestCompressAndExtract(t *testing.T) {
	src := filepath.Join(t.TempDir(), "photos")
	files := map[string]string{
		"hello.txt":         "hello parcel",
		"world.txt":         "world parcel",
		"subdir/nested.txt": "nested file",
		"ünïcødé/日本.txt":    "names in other scripts",
	}
	writeTree(t, src, files)
	os.MkdirAll(filepath.Join(src, "empty"), 0755)

	archivePath, sum := compressToFile(t, src)
	if sum.Files != len(files) || len(sum.Skipped) != 0 {
		t.Errorf("summary = %+v", sum)
	}

	dest := filepath.Join(t.TempDir(), "photos")
	os.Mkdir(dest, 0755)
	if _, err := ExtractArchive(archivePath, dest); err != nil {
		t.Fatalf("ExtractArchive failed: %v", err)
	}

	// the top folder's contents land directly in dest
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	if info, err := os.Stat(filepath.Join(dest, "empty")); err != nil || !info.IsDir() {
		t.Error("empty folder was not recreated")
	}
}

func TestArchiveLeavesOutOwner(t *testing.T) {
	src := filepath.Join(t.TempDir(), "docs")
	writeTree(t, src, map[string]string{"a.txt": "a"})
	archivePath, _ := compressToFile(t, src)

	for _, h := range readHeaders(t, archivePath) {
		if h.Uname != "" || h.Gname != "" || h.Uid != 0 || h.Gid != 0 {
			t.Errorf("%s carries owner details: %q %q %d %d", h.Name, h.Uname, h.Gname, h.Uid, h.Gid)
		}
	}
}

func TestSymlinksAreSkipped(t *testing.T) {
	src := filepath.Join(t.TempDir(), "linked")
	writeTree(t, src, map[string]string{"real.txt": "real"})
	if err := os.Symlink(filepath.Join(src, "real.txt"), filepath.Join(src, "link.txt")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}

	archivePath, sum := compressToFile(t, src)
	if sum.Files != 1 || len(sum.Skipped) != 1 || sum.Skipped[0] != "linked/link.txt" {
		t.Errorf("summary = %+v", sum)
	}
	for _, h := range readHeaders(t, archivePath) {
		if h.Name == "linked/link.txt" {
			t.Error("the symlink was archived")
		}
	}
}

type failingWriter struct{ left int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, errors.New("disk full")
	}
	w.left -= len(p)
	return len(p), nil
}

func TestCompressReportsWriteErrors(t *testing.T) {
	src := filepath.Join(t.TempDir(), "big")
	writeTree(t, src, map[string]string{"a.bin": string(bytes.Repeat([]byte{1, 2, 3}, 100000))})

	// fails on the final flush, which an ignored Close used to hide
	if _, err := CompressFolder(src, &failingWriter{left: 10}); err == nil {
		t.Fatal("expected an error from the failing writer")
	}
}

func readHeaders(t *testing.T, archivePath string) []*tar.Header {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var headers []*tar.Header
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return headers
		}
		if err != nil {
			t.Fatal(err)
		}
		headers = append(headers, h)
	}
}

func TestValidateTarPath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"parent traversal", "../etc/passwd", true},
		{"nested traversal", "subdir/../../etc/passwd", true},
		{"traversal that stays inside", "subdir/../file", true},
		{"backslash traversal", `subdir\..\..\evil`, true},
		{"slash-rooted", "/etc/passwd", true},
		{"backslash-rooted", `\Windows\System32\evil.dll`, true},
		{"empty", "", true},
		{"safe nested path", "subdir/file.txt", false},
		{"directory entry", "subdir/", false},
		{"dots in filename", "notes..v2.txt", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTarPath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateTarPath(%q) error = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
		})
	}
}
