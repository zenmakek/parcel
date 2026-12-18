package archive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/transfer"
)

// ExtractArchive unpacks a gzipped tar into folder, which the caller has
// just created, so nothing that already existed can be overwritten. If
// the archive starts with a single top folder, as CompressFolder writes
// it, that folder's contents go straight into folder. Names that are not
// valid on this system are made safe, and links and special files are
// skipped. A path that tries to leave folder fails the whole extraction.
func ExtractArchive(archivePath string, folder string) (*Summary, error) {
	in, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open archive: %w", err)
	}
	defer in.Close()

	gz, err := gzip.NewReader(in)
	if err != nil {
		return nil, fmt.Errorf("failed to read archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	sum := &Summary{}
	root, seen := "", false

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read tar entry: %w", err)
		}
		if err := validateTarPath(header.Name); err != nil {
			return nil, fmt.Errorf("unsafe tar entry rejected: %w", err)
		}

		name := path.Clean(strings.ReplaceAll(header.Name, `\`, "/"))
		if name == "." {
			continue // "./", written by tar -C dir .
		}
		if !seen {
			seen = true
			if header.Typeflag == tar.TypeDir && !strings.Contains(name, "/") {
				root = name
			}
		}
		if root != "" {
			if name == root {
				continue
			}
			name = strings.TrimPrefix(name, root+"/")
		}
		dest := filepath.Join(folder, localPath(name))

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0755); err != nil {
				return nil, fmt.Errorf("failed to create directory %s: %w", dest, err)
			}

		case tar.TypeReg:
			if err := writeFile(dest, tr, header.Size); err != nil {
				return nil, err
			}
			sum.Files++
			sum.Bytes += header.Size

		default:
			sum.Skipped = append(sum.Skipped, header.Name)
		}
	}

	if len(sum.Skipped) > 0 {
		logx.Printf("[archive] skipped %d links or special files", len(sum.Skipped))
	}
	logx.Printf("[archive] extracted %d files, %d bytes into %s", sum.Files, sum.Bytes, folder)
	return sum, nil
}

func writeFile(dest string, r io.Reader, size int64) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return fmt.Errorf("failed to create parent dir for %s: %w", dest, err)
	}
	out, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", dest, err)
	}

	_, err = io.CopyN(out, r, size)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(dest)
		return fmt.Errorf("failed to write file %s: %w", dest, err)
	}
	return nil
}

// localPath turns a checked, slash-separated entry name into a path that
// is valid here, renaming parts Windows would reject, such as "a:b".
func localPath(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = transfer.SafeFilename(p)
	}
	return filepath.Join(parts...)
}

// validateTarPath rejects names that could point outside the destination.
func validateTarPath(name string) error {
	// filepath.IsAbs misses rooted paths like "/etc/passwd" on Windows
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.VolumeName(name) != "" {
		return fmt.Errorf("absolute path rejected: %s", name)
	}
	if name == "" {
		return fmt.Errorf("empty name rejected")
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fmt.Errorf("path escapes destination: %s", name)
		}
	}
	return nil
}
