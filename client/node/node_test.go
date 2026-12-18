package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/config"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/client/tracker"
	"github.com/zenmakek/parcel/server/servertest"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

func TestMain(m *testing.M) {
	retryDelay = 20 * time.Millisecond
	os.Exit(m.Run())
}

// testConfig gives a node its own home folder and the addresses of srv.
func testConfig(t *testing.T, srv *servertest.Server) config.Config {
	home := t.TempDir()
	return config.Config{
		RelayAddr:   srv.RelayAddr,
		TrackerAddr: srv.TrackerAddr,
		Home:        home,
		Downloads:   filepath.Join(home, "Downloads"),
	}
}

func newNode(t *testing.T, srv *servertest.Server, configure ...func(*config.Config)) *Node {
	t.Helper()
	cfg := testConfig(t, srv)
	for _, f := range configure {
		f(&cfg)
	}
	return openNode(t, cfg)
}

func openNode(t *testing.T, cfg config.Config) *Node {
	t.Helper()
	id, err := identity.LoadFrom(cfg.IdentityDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewAt(cfg.StoreDir())
	if err != nil {
		t.Fatal(err)
	}
	// loopback only, which needs no firewall permission
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := OpenOn(ln, cfg, id, s)
	t.Cleanup(n.Close)
	return n
}

// marker runs all through every test file, so the tests can check that
// no file content crosses the server in plain text.
const marker = "parcel-test-marker:"

func writeFile(t *testing.T, path string, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	rand.Read(data)
	for i := 0; i+len(marker) <= size; i += 1024 {
		copy(data[i:], marker)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return data
}

func checkFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s holds %d bytes that differ from the %d shared", path, len(got), len(want))
	}
}

func share(t *testing.T, n *Node, path string) *chunk.Manifest {
	t.Helper()
	m, err := n.Share(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// waitListed waits until the server lists want peers for fileHash.
func waitListed(t *testing.T, srv *servertest.Server, fileHash string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		peers, err := tracker.Lookup(context.Background(), srv.TrackerAddr, protocol.LookupID(fileHash))
		if err == nil && len(peers) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server lists %d peers (error %v), want %d", len(peers), err, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// checkServerSawNothing fails if the file hash or the marker crossed srv.
func checkServerSawNothing(t *testing.T, srv *servertest.Server, fileHash string) {
	t.Helper()
	if !srv.Saw([]byte(protocol.LookupID(fileHash))) {
		t.Fatal("the server didn't even see the lookup ID, so nothing was recorded")
	}
	raw, _ := hex.DecodeString(fileHash)
	for _, needle := range [][]byte{[]byte(marker), []byte(fileHash), []byte(strings.ToUpper(fileHash)), raw} {
		if srv.Saw(needle) {
			t.Errorf("the server saw %q", needle)
		}
	}
}

// progressLog keeps what a download reported.
type progressLog struct {
	stages         []Stage // each new stage, in order
	peers, relayed int     // the most at once
	last           Progress
}

func (l *progressLog) add(p Progress) {
	if len(l.stages) == 0 || l.stages[len(l.stages)-1] != p.Stage {
		l.stages = append(l.stages, p.Stage)
	}
	l.peers = max(l.peers, p.Peers)
	l.relayed = max(l.relayed, p.Relayed)
	l.last = p
}

func randomCode() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// closedAddr returns a local address nothing listens on.
func closedAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	return ln.Addr().String()
}

func TestShareAndFetchDirect(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "photo.jpg")
	data := writeFile(t, src, 3*chunk.DefaultChunkSize+100)

	m := share(t, a, src)
	if m.Filename != "photo.jpg" || m.IsArchive || m.TotalSize != int64(len(data)) {
		t.Fatalf("manifest = %+v", m)
	}
	waitListed(t, srv, m.FileHash, 1)

	var log progressLog
	path, err := b.Fetch(context.Background(), m.FileHash, log.add)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if filepath.Base(path) != "photo.jpg" {
		t.Errorf("saved as %s", path)
	}
	if want := []Stage{Finding, Connecting, Downloading, Saving}; !slices.Equal(log.stages, want) {
		t.Errorf("stages %v, want %v", log.stages, want)
	}
	if log.peers != 1 || log.relayed != 0 {
		t.Errorf("%d peers, %d relayed; want 1 direct", log.peers, log.relayed)
	}
	if log.last.Name != "photo.jpg" || log.last.TotalBytes != int64(len(data)) {
		t.Errorf("last progress %+v", log.last)
	}

	// b now shares the file too
	waitListed(t, srv, m.FileHash, 2)
	files := b.Files()
	if len(files) != 1 || !files[0].Complete || files[0].Name != "photo.jpg" || files[0].Code != m.FileHash {
		t.Errorf("b's files: %+v", files)
	}
	checkServerSawNothing(t, srv, m.FileHash)
}

func TestFetchSizes(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	for _, size := range []int{0, 1, chunk.DefaultChunkSize, chunk.DefaultChunkSize + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			src := filepath.Join(t.TempDir(), fmt.Sprintf("file-%d.bin", size))
			data := writeFile(t, src, size)
			m := share(t, a, src)
			waitListed(t, srv, m.FileHash, 1)

			path, err := b.Fetch(context.Background(), m.FileHash, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkFile(t, path, data)
		})
	}
}

// fetchAndInterrupt downloads fileHash with b, calling interrupt once the
// first bytes arrive, and checks the whole file still arrives.
func fetchAndInterrupt(t *testing.T, b *Node, fileHash string, want []byte, interrupt func()) progressLog {
	t.Helper()
	var once sync.Once
	var interrupted atomic.Bool
	var log progressLog
	path, err := b.Fetch(context.Background(), fileHash, func(p Progress) {
		log.add(p)
		if p.Stage == Downloading && p.Bytes > 0 {
			once.Do(func() { interrupt(); interrupted.Store(true) })
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !interrupted.Load() {
		t.Fatal("the download finished before it could be interrupted")
	}
	checkFile(t, path, want)
	return log
}

func TestFetchCarriesOnWhenASeederLeaves(t *testing.T) {
	srv := servertest.Start(t)
	a, c, b := newNode(t, srv), newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "film.mp4")
	data := writeFile(t, src, 40*chunk.DefaultChunkSize)
	m := share(t, a, src)
	share(t, c, src)
	waitListed(t, srv, m.FileHash, 2)

	// a quits partway through, and c serves the rest
	fetchAndInterrupt(t, b, m.FileHash, data, a.Close)
}

func TestDirectTransferSurvivesServerRestart(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "film.mp4")
	data := writeFile(t, src, 40*chunk.DefaultChunkSize)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	fetchAndInterrupt(t, b, m.FileHash, data, srv.Restart)

	// both come back to the new server, b now sharing too
	waitListed(t, srv, m.FileHash, 2)
}

func TestRelayedTransferResumesAfterServerRestart(t *testing.T) {
	// long enough between attempts for a to reconnect to the new server
	old := retryDelay
	retryDelay = time.Second
	t.Cleanup(func() { retryDelay = old })

	srv := servertest.Start(t)
	a := newNode(t, srv)
	b := newNode(t, srv, func(c *config.Config) { c.ForceRelay = true })
	src := filepath.Join(t.TempDir(), "film.mp4")
	data := writeFile(t, src, 40*chunk.DefaultChunkSize)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	// the restart cuts the relayed connection, so b looks a up again
	log := fetchAndInterrupt(t, b, m.FileHash, data, srv.Restart)
	if log.relayed != 1 {
		t.Errorf("%d relayed, want 1", log.relayed)
	}
}

func TestFetchThroughRelay(t *testing.T) {
	srv := servertest.Start(t)
	a := newNode(t, srv)
	b := newNode(t, srv, func(c *config.Config) { c.ForceRelay = true })
	src := filepath.Join(t.TempDir(), "notes.txt")
	data := writeFile(t, src, 2*chunk.DefaultChunkSize+1)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	var log progressLog
	path, err := b.Fetch(context.Background(), m.FileHash, log.add)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if log.peers != 1 || log.relayed != 1 {
		t.Errorf("%d peers, %d relayed; want 1 relayed", log.peers, log.relayed)
	}
	checkServerSawNothing(t, srv, m.FileHash)
}

func TestFetchFallsBackToRelay(t *testing.T) {
	old := directTimeout
	directTimeout = time.Nanosecond // every direct attempt fails
	t.Cleanup(func() { directTimeout = old })

	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "notes.txt")
	data := writeFile(t, src, 1000)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	var log progressLog
	path, err := b.Fetch(context.Background(), m.FileHash, log.add)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if log.relayed != 1 {
		t.Errorf("%d relayed, want 1", log.relayed)
	}
}

func TestShareAndFetchFolder(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	root := filepath.Join(t.TempDir(), "holiday")
	want := map[string][]byte{
		"notes.txt":        writeFile(t, filepath.Join(root, "notes.txt"), 100),
		"photos/beach.jpg": writeFile(t, filepath.Join(root, "photos", "beach.jpg"), 300*1024),
		"photos/empty.txt": writeFile(t, filepath.Join(root, "photos", "empty.txt"), 0),
	}
	if err := os.Mkdir(filepath.Join(root, "later"), 0755); err != nil {
		t.Fatal(err)
	}

	m := share(t, a, root)
	if m.Filename != "holiday.tar.gz" || !m.IsArchive {
		t.Fatalf("manifest = %+v", m)
	}
	waitListed(t, srv, m.FileHash, 1)

	var log progressLog
	path, err := b.Fetch(context.Background(), m.FileHash, log.add)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(b.cfg.Downloads, "holiday") {
		t.Fatalf("saved as %s", path)
	}
	for name, data := range want {
		checkFile(t, filepath.Join(path, filepath.FromSlash(name)), data)
	}
	if info, err := os.Stat(filepath.Join(path, "later")); err != nil || !info.IsDir() {
		t.Errorf("empty folder missing: %v", err)
	}
	if entries, _ := os.ReadDir(b.cfg.Downloads); len(entries) != 1 {
		t.Errorf("downloads holds %d entries, want only the folder", len(entries))
	}
	if log.last.Name != "holiday" || !log.last.Folder {
		t.Errorf("last progress %+v", log.last)
	}
	if files := b.Files(); len(files) != 1 || files[0].Name != "holiday" || !files[0].Folder {
		t.Errorf("b's files: %+v", files)
	}
}

func TestFetchResumesAfterCancel(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "film.mp4")
	data := writeFile(t, src, 40*chunk.DefaultChunkSize)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	ctx, cancel := context.WithCancel(context.Background())
	_, err := b.Fetch(ctx, m.FileHash, func(p Progress) {
		if p.Stage == Downloading && p.Bytes > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled fetch returned %v", err)
	}
	files := b.Files()
	if len(files) != 1 || files[0].Complete || files[0].Have == 0 || files[0].Have == files[0].Size {
		t.Fatalf("after cancelling, b's files: %+v", files)
	}

	var log progressLog
	path, err := b.Fetch(context.Background(), m.FileHash, log.add)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if log.stages[0] != Finding || log.last.Name != "film.mp4" {
		t.Errorf("resumed download reported %+v", log)
	}
}

func TestFetchReplacesFalseManifest(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "real.bin")
	data := writeFile(t, src, 2*chunk.DefaultChunkSize)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	// b holds a false manifest for the file, and all its chunks, as if a
	// lying peer had sent them
	other := make([]byte, 2*chunk.DefaultChunkSize)
	rand.Read(other)
	fake, err := chunk.Split(bytes.NewReader(other), chunk.DefaultChunkSize, b.store.WriteChunk)
	if err != nil {
		t.Fatal(err)
	}
	fake.FileHash, fake.Filename = m.FileHash, "fake.bin"
	if err := b.store.WriteManifest(fake); err != nil {
		t.Fatal(err)
	}

	path, err := b.Fetch(context.Background(), m.FileHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	for _, h := range fake.ChunkHashes {
		if b.store.HasChunk(h) {
			t.Errorf("chunk %s of the false manifest was kept", hash.Short(h))
		}
	}
	if entries, _ := os.ReadDir(b.cfg.Downloads); len(entries) != 1 {
		t.Errorf("downloads holds %d entries, want only the file", len(entries))
	}
}

func TestFetchReplacesUnusableManifest(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv), newNode(t, srv)
	src := filepath.Join(t.TempDir(), "real.bin")
	data := writeFile(t, src, 2*chunk.DefaultChunkSize)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)

	// b holds a false manifest without its chunks, so no chunk a sends
	// matches it
	other := make([]byte, 2*chunk.DefaultChunkSize)
	rand.Read(other)
	fake, err := chunk.Split(bytes.NewReader(other), chunk.DefaultChunkSize, func(*chunk.Chunk) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	fake.FileHash, fake.Filename = m.FileHash, "fake.bin"
	if err := b.store.WriteManifest(fake); err != nil {
		t.Fatal(err)
	}

	path, err := b.Fetch(context.Background(), m.FileHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if filepath.Base(path) != "real.bin" {
		t.Errorf("saved as %s", path)
	}
}

func TestFetchWithNoSources(t *testing.T) {
	srv := servertest.Start(t)
	b := newNode(t, srv)
	if _, err := b.Fetch(context.Background(), randomCode(), nil); !errors.Is(err, ErrNoSources) {
		t.Errorf("got %v, want ErrNoSources", err)
	}
	if _, err := b.Fetch(context.Background(), "not a code", nil); !errors.Is(err, ErrBadCode) {
		t.Errorf("got %v, want ErrBadCode", err)
	}
}

func TestFetchWithoutServer(t *testing.T) {
	cfg := config.Config{RelayAddr: closedAddr(t), TrackerAddr: closedAddr(t)}
	cfg.Home = t.TempDir()
	cfg.Downloads = filepath.Join(cfg.Home, "Downloads")
	n := openNode(t, cfg)

	// a file the store has is saved without the server
	src := filepath.Join(t.TempDir(), "notes.txt")
	data := writeFile(t, src, 5000)
	m := share(t, n, src)
	path, err := n.Fetch(context.Background(), m.FileHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)

	if _, err := n.Fetch(context.Background(), randomCode(), nil); !errors.Is(err, ErrServerUnreachable) {
		t.Errorf("got %v, want ErrServerUnreachable", err)
	}
	if st := n.Status(); st.Online || st.Err == nil {
		t.Errorf("status %+v, want offline", st)
	}
}

func TestShareCanBeCancelled(t *testing.T) {
	srv := servertest.Start(t)
	a := newNode(t, srv)
	root := filepath.Join(t.TempDir(), "big")
	writeFile(t, filepath.Join(root, "one.bin"), 300*1024)
	writeFile(t, filepath.Join(root, "two.bin"), 300*1024)

	ctx, cancel := context.WithCancel(context.Background())
	_, err := a.Share(ctx, root, func(Progress) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled share returned %v", err)
	}
	if files := a.Files(); len(files) != 0 {
		t.Errorf("files after cancelling: %+v", files)
	}
}

func TestFilesAndRemove(t *testing.T) {
	srv := servertest.Start(t)
	a := newNode(t, srv)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), 100)
	writeFile(t, filepath.Join(dir, "album", "cover.jpg"), 100)
	file := share(t, a, filepath.Join(dir, "notes.txt"))
	share(t, a, filepath.Join(dir, "album"))

	files := a.Files()
	if len(files) != 2 || files[0].Name != "album" || !files[0].Folder || files[1].Name != "notes.txt" || files[1].Folder {
		t.Fatalf("files: %+v", files)
	}
	waitListed(t, srv, file.FileHash, 1)

	if err := a.Remove(" " + strings.ToUpper(file.FileHash) + "\n"); err != nil {
		t.Fatal(err)
	}
	waitListed(t, srv, file.FileHash, 0)
	if files := a.Files(); len(files) != 1 || files[0].Name != "album" {
		t.Errorf("files after removing: %+v", files)
	}
	if a.store.HasChunk(file.ChunkHashes[0]) {
		t.Error("removed file's chunk is still stored")
	}
	if err := a.Remove(file.FileHash); err == nil {
		t.Error("removing it again worked")
	}
}

func TestOpenSharesStoredFiles(t *testing.T) {
	srv := servertest.Start(t)
	cfg := testConfig(t, srv)
	a := openNode(t, cfg)
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, 100)
	m := share(t, a, src)
	waitListed(t, srv, m.FileHash, 1)
	a.Close()
	waitListed(t, srv, m.FileHash, 0)

	// a chunk of no file, as a cancelled share leaves behind
	s, err := store.NewAt(cfg.StoreDir())
	if err != nil {
		t.Fatal(err)
	}
	orphan := []byte("left over")
	if err := s.WriteChunk(&chunk.Chunk{Hash: hash.HashBytes(orphan), Data: orphan, Size: len(orphan)}); err != nil {
		t.Fatal(err)
	}

	a = openNode(t, cfg)
	waitListed(t, srv, m.FileHash, 1)
	if a.store.HasChunk(hash.HashBytes(orphan)) {
		t.Error("orphan chunk was kept")
	}
	if !a.store.HasChunk(m.ChunkHashes[0]) {
		t.Error("shared file's chunk was deleted")
	}
}

func TestStatus(t *testing.T) {
	srv := servertest.Start(t)
	a := newNode(t, srv)
	deadline := time.Now().Add(5 * time.Second)
	for !a.Status().Online {
		if time.Now().After(deadline) {
			t.Fatalf("still offline: %+v", a.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := a.Status()
	if st.Port == 0 || st.Address == "" || st.Err != nil || st.Uploads != 0 {
		t.Errorf("status %+v", st)
	}
}

func TestParseCode(t *testing.T) {
	h := strings.Repeat("ab", 32)
	for _, text := range []string{h, strings.ToUpper(h), " " + h + "\n", h[:32] + "\r\n" + h[32:], h[:10] + " \t" + h[10:]} {
		if got, err := ParseCode(text); err != nil || got != h {
			t.Errorf("ParseCode(%q) = %q, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "hello", h[:63], h + "a", strings.Repeat("zz", 32)} {
		if _, err := ParseCode(text); !errors.Is(err, ErrBadCode) {
			t.Errorf("ParseCode(%q) = %v, want ErrBadCode", text, err)
		}
	}
}
