// Package node runs a Parcel client in the background: it shares files
// with peers, keeps them listed with the server, and downloads files. It
// is the only package the TUI talks to.
package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/zenmakek/parcel/client/config"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/p2p"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/client/tracker"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

var (
	// ErrBadCode means text is not a Parcel code.
	ErrBadCode = errors.New("that isn't a Parcel code")
	// ErrNoSources means no one shares the file right now.
	ErrNoSources = errors.New("no one is sharing this file right now")
	// ErrPeersFailed means peers share the file, but none could be
	// connected to or all of them were lost.
	ErrPeersFailed = errors.New("couldn't download from anyone sharing this file")
	// ErrServerUnreachable means the Parcel server can't be reached.
	ErrServerUnreachable = tracker.ErrUnreachable
)

// Node is a running Parcel client. It is safe for concurrent use.
type Node struct {
	cfg     config.Config
	id      *identity.Identity
	store   *store.Store
	seeder  *p2p.Seeder
	tracker *tracker.Client
	ctx     context.Context // ends when the node is closed
	cancel  context.CancelFunc
}

// Stage is what a share or download is doing.
type Stage int

const (
	Reading     Stage = iota // copying a file into the store to share it
	Finding                  // asking the server who shares a file
	Connecting               // connecting to peers
	Downloading              // fetching chunks
	Saving                   // checking the file and saving it to the downloads folder
)

// Progress describes a share or a download.
type Progress struct {
	Stage             Stage
	Name              string // empty until known
	Folder            bool   // Name is a shared folder's
	Bytes, TotalBytes int64
	Peers, Relayed    int // peers downloading from, and how many of them go through the relay
}

// File is a file in the store: one being shared, or an unfinished download.
type File struct {
	Code     string // the file hash, which downloads it
	Name     string
	Folder   bool
	Size     int64
	Have     int64 // bytes in the store
	Complete bool  // every chunk is here, and the file is shared
}

// Status describes the node's connections.
type Status struct {
	Online  bool   // the server lists this client's files
	Address string // this client's address, as the server sees it
	Err     error  // why it is offline
	Port    int    // where peers connect directly
	Uploads int    // peers downloading from this client now
}

// Open starts a node. It serves the complete files in s to peers on
// cfg.P2PPort, or on any free port if that is taken, and keeps them listed
// with the server, reconnecting whenever the server can't be reached.
// Chunks that belong to no file are deleted first. Call Close when done.
func Open(cfg config.Config, id *identity.Identity, s *store.Store) (*Node, error) {
	ln, err := p2p.Listen(cfg.P2PPort)
	if err != nil {
		return nil, err
	}
	return OpenOn(ln, cfg, id, s), nil
}

// OpenOn is Open with the listener for peers given. The node closes it.
func OpenOn(ln net.Listener, cfg config.Config, id *identity.Identity, s *store.Store) *Node {
	if removed, err := s.RemoveOrphans(); err != nil {
		logx.Printf("[node] failed to clean the store: %v", err)
	} else if removed > 0 {
		logx.Printf("[node] deleted %d chunks that belong to no file", removed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		cfg:    cfg,
		id:     id,
		store:  s,
		seeder: p2p.NewSeeder(ln, s, id),
		ctx:    ctx,
		cancel: cancel,
	}
	n.seeder.Start()
	n.tracker = tracker.Start(cfg.TrackerAddr, id, n.seeder.Port(), n.serveRelayed)
	for _, m := range s.ListComplete() {
		n.tracker.Announce(protocol.LookupID(m.FileHash))
	}
	return n
}

// Close stops the node: the server stops listing its files and every peer
// is disconnected. Shares and downloads still running fail. Calling it
// again does nothing.
func (n *Node) Close() {
	n.cancel()
	n.tracker.Close()
	n.seeder.Stop()
}

// Status reports the node's connections.
func (n *Node) Status() Status {
	s := n.tracker.State()
	return Status{
		Online:  s.Online,
		Address: s.Address,
		Err:     s.Err,
		Port:    n.seeder.Port(),
		Uploads: n.seeder.ActivePeers(),
	}
}

// Files lists the shared files, then the unfinished downloads, each
// sorted by name.
func (n *Node) Files() []File {
	var files []File
	for _, m := range n.store.ListComplete() {
		files = append(files, fileOf(m, m.TotalSize, true))
	}
	for _, m := range n.store.ListIncomplete() {
		var have int64
		for i := range n.store.HaveChunks(m) {
			have += int64(m.ChunkLen(i))
		}
		files = append(files, fileOf(m, have, false))
	}
	return files
}

// Remove stops sharing a file, or abandons an unfinished download, and
// deletes its chunks from the store. Copies saved in the downloads folder
// are not touched.
func (n *Node) Remove(code string) error {
	fileHash, err := ParseCode(code)
	if err != nil {
		return err
	}
	m, ok := n.store.GetManifest(fileHash)
	if !ok {
		return fmt.Errorf("file %s is not in the store", hash.Short(fileHash))
	}
	n.tracker.Withdraw(protocol.LookupID(fileHash))
	return n.store.DeleteChunks(m)
}

// ParseCode turns pasted text into a file hash, ignoring spaces, line
// breaks and capitals.
func ParseCode(text string) (string, error) {
	code := strings.ToLower(strings.Join(strings.Fields(text), ""))
	if hash.Validate(code) != nil {
		return "", ErrBadCode
	}
	return code, nil
}

// serveRelayed answers a downloader that asked the relay to connect it to
// this client.
func (n *Node) serveRelayed(token, lookupID string) {
	if _, ok := n.store.FindComplete(lookupID); !ok {
		return // the relay tells the downloader that nobody answered
	}
	conn, err := p2p.AcceptRelay(n.ctx, n.cfg.RelayAddr, token)
	if err != nil {
		logx.Printf("[node] relayed connection failed: %v", err)
		return
	}
	n.seeder.Serve(conn)
}

// bind returns a context that also ends when the node is closed.
func (n *Node) bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(n.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func fileOf(m *chunk.Manifest, have int64, complete bool) File {
	return File{
		Code:     m.FileHash,
		Name:     DisplayName(m),
		Folder:   m.IsArchive,
		Size:     m.TotalSize,
		Have:     have,
		Complete: complete,
	}
}

// DisplayName is a shared file's name, or for a folder the folder's.
func DisplayName(m *chunk.Manifest) string {
	if m.IsArchive {
		return strings.TrimSuffix(m.Filename, ".tar.gz")
	}
	return m.Filename
}
