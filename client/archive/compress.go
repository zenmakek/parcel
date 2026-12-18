package archive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zenmakek/parcel/client/logx"
)

// Summary describes what went into or came out of an archive.
type Summary struct {
	Files   int
	Bytes   int64
	Skipped []string // links and special files, which are never archived
}

// CompressFolder writes sourcePath to w as a gzipped tar. Every entry sits
// under one top folder named after sourcePath. Only folders and regular
// files are included; symlinks and devices are skipped and listed in the
// summary. Owner names and IDs are left out.
func CompressFolder(sourcePath string, w io.Writer) (*Summary, error) {
	info, err := os.Stat(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat source: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", sourcePath)
	}

	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	root := RootName(sourcePath)
	sum := &Summary{}

	err = filepath.WalkDir(sourcePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(sourcePath, path)
		if err != nil {
			return fmt.Errorf("failed to compute relative path: %w", err)
		}
		name := root
		if rel != "." {
			name += "/" + filepath.ToSlash(rel)
		}

		if !d.IsDir() && !d.Type().IsRegular() {
			sum.Skipped = append(sum.Skipped, name)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}
		return addEntry(tw, path, name, info, sum)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to archive folder: %w", err)
	}

	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("failed to finish archive: %w", err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("failed to finish compression: %w", err)
	}

	if len(sum.Skipped) > 0 {
		logx.Printf("[archive] skipped %d links or special files in %s", len(sum.Skipped), sourcePath)
	}
	logx.Printf("[archive] compressed %s: %d files, %d bytes", sourcePath, sum.Files, sum.Bytes)
	return sum, nil
}

// addEntry writes one folder or file. The header is built by hand so no
// user or group names from this machine end up in the archive.
func addEntry(tw *tar.Writer, path, name string, info fs.FileInfo, sum *Summary) error {
	header := &tar.Header{
		Name:    name,
		Mode:    int64(info.Mode().Perm()),
		ModTime: info.ModTime(),
	}

	if info.IsDir() {
		header.Typeflag = tar.TypeDir
		header.Name += "/"
		if err := tw.WriteHeader(header); err != nil {
			return fmt.Errorf("failed to write tar header: %w", err)
		}
		return nil
	}

	header.Typeflag = tar.TypeReg
	header.Size = info.Size()
	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("failed to write tar header: %w", err)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open file %s: %w", path, err)
	}
	defer f.Close()

	// CopyN, so a file that grows while being read still fits its header
	if _, err := io.CopyN(tw, f, header.Size); err != nil {
		return fmt.Errorf("failed to archive %s (did it change while sending?): %w", path, err)
	}
	sum.Files++
	sum.Bytes += header.Size
	return nil
}

// RootName is the archive's top folder: the folder's own name, or a
// placeholder when sharing a drive root such as "/" or "C:\".
func RootName(path string) string {
	base := filepath.Base(filepath.Clean(path))
	if base == "." || base == ".." || strings.ContainsAny(base, `/\:`) {
		return "folder"
	}
	return base
}
