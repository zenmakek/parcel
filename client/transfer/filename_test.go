package transfer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeFilename(t *testing.T) {
	tests := []struct{ in, want string }{
		{"movie.mp4", "movie.mp4"},
		{"notes..v2.txt", "notes..v2.txt"},
		{"../../etc/passwd", ".._.._etc_passwd"},
		{`C:\Windows\evil.dll`, "C__Windows_evil.dll"},
		{"a:stream", "a_stream"},
		{"bad\x1b[2Jname", "bad_[2Jname"},
		{"trailing. ", "trailing"},
		{"..", "parcel_file"},
		{"", "parcel_file"},
	}
	for _, tt := range tests {
		if got := SafeFilename(tt.in); got != tt.want {
			t.Errorf("SafeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}

	// reserved only on Windows, so just check the result is usable
	if got := SafeFilename("NUL"); !filepath.IsLocal(got) {
		t.Errorf("SafeFilename(NUL) = %q is not usable", got)
	}
}

func TestCreateUniqueNeverOpensExistingFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "report.pdf"), []byte("keep me"), 0644)
	os.WriteFile(filepath.Join(dir, "photos.tar.gz"), []byte("keep me"), 0644)

	tests := []struct{ in, want string }{
		{"report.pdf", "report(1).pdf"},
		{"report.pdf", "report(2).pdf"},
		{"photos.tar.gz", "photos(1).tar.gz"},
		{"new.txt", "new.txt"},
		{".bashrc", ".bashrc"},
		{"../escape.txt", ".._escape.txt"},
	}
	for _, tt := range tests {
		f, err := CreateUnique(dir, tt.in)
		if err != nil {
			t.Fatalf("CreateUnique(%q) failed: %v", tt.in, err)
		}
		f.Close()
		if got := filepath.Base(f.Name()); got != tt.want || filepath.Dir(f.Name()) != dir {
			t.Errorf("CreateUnique(%q) = %s, want %s in %s", tt.in, f.Name(), tt.want, dir)
		}
	}

	if got, _ := os.ReadFile(filepath.Join(dir, "report.pdf")); string(got) != "keep me" {
		t.Error("an existing file was changed")
	}
}

func TestMkdirUnique(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "photos"), 0755)
	os.WriteFile(filepath.Join(dir, "photos(1)"), nil, 0644) // a file with the next name

	got, err := MkdirUnique(dir, "photos")
	if err != nil {
		t.Fatalf("MkdirUnique failed: %v", err)
	}
	if filepath.Base(got) != "photos(2)" {
		t.Errorf("got %s, want photos(2)", got)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Error("folder was not created")
	}
}
