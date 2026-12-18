package transfer

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzSafeFilename checks that no name a peer sends can lead outside the
// download folder, including the name(1).ext forms CreateUnique tries.
func FuzzSafeFilename(f *testing.F) {
	for _, s := range []string{"photo.jpg", "../../etc/passwd", `..\..\x`, "NUL", "con.txt", "a.tar.gz", " . ", "C:x", "\x00", "dir/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		safe := SafeFilename(name)
		base, ext := splitExt(safe)
		for _, candidate := range []string{safe, base + "(1)" + ext} {
			if !filepath.IsLocal(candidate) || strings.ContainsAny(candidate, `/\`) || filepath.Base(candidate) != candidate {
				t.Fatalf("SafeFilename(%q) gave %q, which is not a plain local name", name, candidate)
			}
		}
	})
}
