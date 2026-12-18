package transfer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxNameTries = 10000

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

// CreateUnique creates a new file in dir, named after filename or, if that
// is taken, name(1).ext, name(2).ext and so on. It never opens a file that
// already exists. The name is passed through SafeFilename first.
func CreateUnique(dir, filename string) (*os.File, error) {
	var f *os.File
	base, ext := splitExt(SafeFilename(filename))
	_, err := firstFree(dir, base, ext, func(path string) error {
		var err error
		f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
		return err
	})
	return f, err
}

// MkdirUnique creates a new folder in dir the same way, and returns its path.
func MkdirUnique(dir, name string) (string, error) {
	return firstFree(dir, SafeFilename(name), "", func(path string) error {
		return os.Mkdir(path, 0755)
	})
}

// firstFree calls create with each candidate name until one does not exist.
func firstFree(dir, base, ext string, create func(path string) error) (string, error) {
	for i := 0; i < maxNameTries; i++ {
		name := base + ext
		if i > 0 {
			name = fmt.Sprintf("%s(%d)%s", base, i, ext)
		}
		path := filepath.Join(dir, name)
		err := create(path)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("failed to create %s: %w", path, err)
		}
	}
	return "", fmt.Errorf("no free name for %s%s in %s", base, ext, dir)
}

// splitExt splits "a.tar.gz" into "a" and ".tar.gz", and "a.txt" into "a" and ".txt".
func splitExt(name string) (string, string) {
	if strings.HasSuffix(name, ".tar.gz") && len(name) > len(".tar.gz") {
		return strings.TrimSuffix(name, ".tar.gz"), ".tar.gz"
	}
	ext := filepath.Ext(name)
	if ext == name {
		return name, "" // ".bashrc" has no extension
	}
	return strings.TrimSuffix(name, ext), ext
}
