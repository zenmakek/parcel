package transfer

import (
	"path/filepath"
	"strings"
	"unicode"
)

// SafeFilename turns a name sent by a peer into one that is safe to create
// inside the download folder on any platform.
func SafeFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)

	name = strings.TrimRight(name, " .") // Windows drops these silently
	if name == "" {
		return "parcel_file"
	}
	// IsLocal also rejects reserved names such as NUL on Windows
	if !filepath.IsLocal(name) {
		return "parcel_" + name
	}
	return name
}
