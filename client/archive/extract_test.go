package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

type entry struct {
	name string
	body string
	kind byte
}

// buildArchive writes entries as a gzipped tar, as a hostile sender could.
func buildArchive(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0644, Typeflag: e.kind}
		if e.kind == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if e.kind == tar.TypeSymlink {
			h.Linkname = e.body
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()

	path := filepath.Join(t.TempDir(), "in.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractNeverTouchesExistingFiles(t *testing.T) {
	downloads := t.TempDir()
	taxes := filepath.Join(downloads, "taxes.pdf")
	os.WriteFile(taxes, []byte("my real taxes"), 0644)

	// no single top folder, and a file named like one already there
	archivePath := buildArchive(t, []entry{
		{name: "taxes.pdf", body: "replaced!", kind: tar.TypeReg},
		{name: "notes.txt", body: "notes", kind: tar.TypeReg},
	})
	folder := filepath.Join(downloads, "shared")
	os.Mkdir(folder, 0755)
	if _, err := ExtractArchive(archivePath, folder); err != nil {
		t.Fatalf("ExtractArchive failed: %v", err)
	}

	if got, _ := os.ReadFile(taxes); string(got) != "my real taxes" {
		t.Errorf("existing file was overwritten: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "taxes.pdf")); string(got) != "replaced!" {
		t.Errorf("archive file not inside the new folder: %q", got)
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	for _, name := range []string{"../evil.txt", "top/../../evil.txt", "/evil.txt", `..\evil.txt`} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			folder := filepath.Join(parent, "out")
			os.Mkdir(folder, 0755)
			archivePath := buildArchive(t, []entry{{name: name, body: "x", kind: tar.TypeReg}})

			if _, err := ExtractArchive(archivePath, folder); err == nil {
				t.Fatal("expected the entry to be rejected")
			}
			if _, err := os.Stat(filepath.Join(parent, "evil.txt")); err == nil {
				t.Error("a file was written outside the folder")
			}
		})
	}
}

func TestExtractSkipsLinksAndFixesNames(t *testing.T) {
	folder := t.TempDir()
	archivePath := buildArchive(t, []entry{
		{name: "top/", kind: tar.TypeDir},
		{name: "top/link", body: "/etc/passwd", kind: tar.TypeSymlink},
		{name: "top/a:b?.txt", body: "odd name", kind: tar.TypeReg},
	})

	sum, err := ExtractArchive(archivePath, folder)
	if err != nil {
		t.Fatalf("ExtractArchive failed: %v", err)
	}
	if len(sum.Skipped) != 1 || sum.Files != 1 {
		t.Errorf("summary = %+v", sum)
	}
	if _, err := os.Lstat(filepath.Join(folder, "link")); err == nil {
		t.Error("the link was created")
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "a_b_.txt")); string(got) != "odd name" {
		t.Errorf("renamed file missing: %q", got)
	}
}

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
	os.Mkdir(dest, 0755)
	if _, err := ExtractArchive(path, dest); err == nil {
		t.Fatal("expected an error for a truncated archive")
	}
	if _, err := os.Stat(filepath.Join(dest, "big.txt")); !os.IsNotExist(err) {
		t.Error("partial file was left behind")
	}
}
