package node

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zenmakek/parcel/client/archive"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// Share copies the file or folder at path into the store and starts
// sharing it. A folder is shared as a .tar.gz archive, built while it is
// read. It returns the manifest, whose FileHash is the code to give out.
// report, if not nil, is called after each chunk.
func (n *Node) Share(ctx context.Context, path string, report func(Progress)) (*chunk.Manifest, error) {
	ctx, cancel := n.bind(ctx)
	defer cancel()

	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("can't open %s: %w", path, err)
	}

	var src io.Reader
	var size int64 // for a folder, an estimate
	display, folder := filepath.Base(path), info.IsDir()
	name := display
	switch {
	case folder:
		if size, err = folderSize(path); err != nil {
			return nil, err
		}
		r, stop := archiveFolder(path)
		defer stop()
		display = archive.RootName(path)
		src, name = r, display+".tar.gz"
	case info.Mode().IsRegular():
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("can't open %s: %w", path, err)
		}
		defer f.Close()
		src, size = f, info.Size()
	default:
		return nil, fmt.Errorf("%s is not a file or folder", path)
	}

	var done int64
	m, err := chunk.Split(src, chunk.SizeFor(size), func(c *chunk.Chunk) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := n.store.WriteChunk(c); err != nil {
			return err
		}
		done += int64(c.Size)
		if report != nil {
			report(Progress{Stage: Reading, Name: display, Folder: folder, Bytes: done, TotalBytes: max(size, done)})
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil, ctx.Err() // the chunks are deleted at the next start
	}
	if err != nil {
		return nil, err
	}

	m.Filename, m.IsArchive = name, folder
	if err := n.store.WriteManifest(m); err != nil {
		return nil, err
	}
	if err := n.store.MarkComplete(m.FileHash); err != nil {
		return nil, err
	}
	n.tracker.Announce(protocol.LookupID(m.FileHash))
	logx.Printf("[node] sharing %s as %s", name, hash.Short(m.FileHash))
	return m, nil
}

// archiveFolder streams the folder at path as a .tar.gz. Call stop once
// done reading: it stops the archiver and waits for it.
func archiveFolder(path string) (io.Reader, func()) {
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sum, err := archive.CompressFolder(path, pw)
		if err == nil && len(sum.Skipped) > 0 {
			logx.Printf("[node] left %d links and special files out of %s", len(sum.Skipped), path)
		}
		pw.CloseWithError(err)
	}()
	return pr, func() {
		pr.Close() // the archiver's next write fails
		<-done
	}
}

// folderSize estimates the size of a folder's archive: its files, plus
// 1 KB each for tar headers. Compression usually makes it smaller.
func folderSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		total += 1024
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("failed to read folder: %w", err)
	}
	return total, nil
}
