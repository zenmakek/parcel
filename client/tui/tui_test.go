package tui

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/config"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/node"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/client/tracker"
	"github.com/zenmakek/parcel/server/servertest"
	"github.com/zenmakek/parcel/shared/chunk"
	"github.com/zenmakek/parcel/shared/protocol"
)

// driver runs an App as a real program with no terminal. It keeps the
// newest App, and its screen, after every message.
type driver struct {
	t    *testing.T
	p    *tea.Program
	mu   sync.Mutex
	app  App
	view string
}

// watched passes messages to the App and gives the result to the driver.
type watched struct {
	App
	d *driver
}

func (w watched) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := w.App.Update(msg)
	w.App = m.(App)
	view := w.App.View()
	w.d.mu.Lock()
	w.d.app, w.d.view = w.App, view
	w.d.mu.Unlock()
	return w, cmd
}

func startApp(t *testing.T, n *node.Node) *driver {
	t.Helper()
	d := &driver{t: t, app: NewApp(n, "test")}
	d.p = tea.NewProgram(watched{App: d.app, d: d},
		tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	done := make(chan struct{})
	go func() {
		d.p.Run()
		close(done)
	}()
	t.Cleanup(func() {
		d.p.Kill()
		<-done
	})
	d.p.Send(tea.WindowSizeMsg{Width: 120, Height: 50})
	return d
}

var keyTypes = map[string]tea.KeyType{
	"enter":  tea.KeyEnter,
	"esc":    tea.KeyEsc,
	"up":     tea.KeyUp,
	"down":   tea.KeyDown,
	"ctrl+c": tea.KeyCtrlC,
}

// press sends keys: names such as "enter" and "down", or letters.
func (d *driver) press(keys ...string) {
	for _, k := range keys {
		if kt, ok := keyTypes[k]; ok {
			d.p.Send(tea.KeyMsg{Type: kt})
		} else {
			d.p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		}
	}
}

// paste sends text the way a terminal sends a paste.
func (d *driver) paste(text string) {
	d.p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
}

// waitFor waits until cond holds for the newest App, and returns that App.
func (d *driver) waitFor(what string, cond func(App) bool) App {
	d.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		d.mu.Lock()
		app, view := d.app, d.view
		d.mu.Unlock()
		if cond(app) {
			return app
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("timed out waiting for %s; the screen shows:\n%s", what, view)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (d *driver) screen() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.view
}

func onScreen(s screen) func(App) bool {
	return func(a App) bool { return a.current == s }
}

func finished(a App) bool {
	return a.current == screenReceive && (a.receive.state == receiveSaved || a.receive.state == receiveFailed)
}

func newNode(t *testing.T, srv *servertest.Server, forceRelay bool) *node.Node {
	t.Helper()
	home := t.TempDir()
	cfg := config.Config{
		RelayAddr:   srv.RelayAddr,
		TrackerAddr: srv.TrackerAddr,
		Home:        home,
		Downloads:   filepath.Join(home, "Downloads"),
		ForceRelay:  forceRelay,
	}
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
	n := node.OpenOn(ln, cfg, id, s)
	t.Cleanup(n.Close)
	return n
}

func writeFile(t *testing.T, path string, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	rand.Read(data)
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

// waitListed waits until the server lists someone sharing fileHash.
func waitListed(t *testing.T, srv *servertest.Server, fileHash string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		peers, err := tracker.Lookup(context.Background(), srv.TrackerAddr, protocol.LookupID(fileHash))
		if err == nil && len(peers) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server doesn't list the file (error %v)", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSendAndReceive(t *testing.T) {
	for _, tc := range []struct {
		name       string
		forceRelay bool
	}{{"direct", false}, {"relay only", true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := servertest.Start(t)
			sender := startApp(t, newNode(t, srv, false))
			receiver := startApp(t, newNode(t, srv, tc.forceRelay))
			src := filepath.Join(t.TempDir(), "Holiday photos", "plage d'été.jpg")
			data := writeFile(t, src, 3*chunk.DefaultChunkSize+7)

			// dropped into the window, which quotes a path with spaces
			sender.press("enter")
			sender.waitFor("the Send screen", onScreen(screenSend))
			sender.paste(`"` + src + `"`)
			sender.press("enter")
			app := sender.waitFor("the code", func(a App) bool { return a.send.state != sendInput && a.send.state != sendReading })
			if app.send.state != sendShared {
				t.Fatalf("share failed: %s", app.send.err)
			}
			code := app.send.manifest.FileHash
			if !strings.Contains(sender.screen(), code) {
				t.Errorf("the code isn't on one line:\n%s", sender.screen())
			}
			waitListed(t, srv, code)

			// copied over two lines, with capitals
			receiver.press("down", "enter")
			receiver.waitFor("the Receive screen", onScreen(screenReceive))
			receiver.paste(strings.ToUpper(code[:32]) + "\n" + code[32:] + " ")
			receiver.press("enter")
			app = receiver.waitFor("the download", finished)
			if app.receive.state != receiveSaved {
				t.Fatalf("download failed: %s", app.receive.err)
			}
			checkFile(t, app.receive.path, data)
			if filepath.Base(app.receive.path) != "plage d'été.jpg" {
				t.Errorf("saved as %s", app.receive.path)
			}
			if !strings.Contains(receiver.screen(), "Saved plage d'été.jpg") {
				t.Errorf("the screen doesn't say it was saved:\n%s", receiver.screen())
			}
		})
	}
}

func TestReceiveRejectsBadCode(t *testing.T) {
	srv := servertest.Start(t)
	d := startApp(t, newNode(t, srv, false))
	d.press("down", "enter")
	d.waitFor("the Receive screen", onScreen(screenReceive))
	d.paste("not a code")
	d.press("enter")
	d.waitFor("the explanation", func(a App) bool { return strings.Contains(a.receive.note, "isn't a Parcel code") })

	d.press("esc")
	d.waitFor("home", onScreen(screenHome))
}

func TestSeedsCopyAndRemove(t *testing.T) {
	var mu sync.Mutex
	var clip string
	old := writeClipboard
	writeClipboard = func(text string) error {
		mu.Lock()
		clip = text
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { writeClipboard = old })

	srv := servertest.Start(t)
	n := newNode(t, srv, false)
	src := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, src, 100)
	m, err := n.Share(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}

	d := startApp(t, n)
	d.press("down", "down", "enter")
	d.waitFor("the list", func(a App) bool { return a.current == screenSeeds && len(a.seeds.files) == 1 })
	d.press("c")
	d.waitFor("the copy", func(a App) bool { return a.seeds.note == "Copied." })
	mu.Lock()
	if clip != m.FileHash {
		t.Errorf("copied %q, want the code", clip)
	}
	mu.Unlock()

	d.press("x")
	d.waitFor("the question", func(a App) bool { return a.seeds.asking })
	d.press("y")
	d.waitFor("the empty list", func(a App) bool { return len(a.seeds.files) == 0 })
	if files := n.Files(); len(files) != 0 {
		t.Errorf("files after removing: %+v", files)
	}
}

func TestSeedsResumeDownload(t *testing.T) {
	srv := servertest.Start(t)
	a, b := newNode(t, srv, false), newNode(t, srv, false)
	src := filepath.Join(t.TempDir(), "film.mp4")
	data := writeFile(t, src, 40*chunk.DefaultChunkSize)
	m, err := a.Share(context.Background(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitListed(t, srv, m.FileHash)

	// b gets part of it before the download stops
	ctx, cancel := context.WithCancel(context.Background())
	b.Fetch(ctx, m.FileHash, func(p node.Progress) {
		if p.Stage == node.Downloading && p.Bytes > 0 {
			cancel()
		}
	})

	d := startApp(t, b)
	d.press("down", "down", "enter")
	d.waitFor("the unfinished file", func(app App) bool {
		return app.current == screenSeeds && len(app.seeds.files) == 1 && !app.seeds.files[0].Complete
	})
	d.press("r")
	app := d.waitFor("the download", finished)
	if app.receive.state != receiveSaved {
		t.Fatalf("download failed: %s", app.receive.err)
	}
	checkFile(t, app.receive.path, data)
}

func update(a App, msg tea.Msg) (App, tea.Cmd) {
	m, cmd := a.Update(msg)
	return m.(App), cmd
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestQuitAsksWhileSomeoneDownloads(t *testing.T) {
	a := App{status: node.Status{Uploads: 2}}
	a, cmd := update(a, tea.KeyMsg{Type: tea.KeyCtrlC})
	if !a.asking || cmd != nil {
		t.Fatal("quit without asking")
	}
	if v := a.View(); !strings.Contains(v, "2 people are downloading from you") {
		t.Errorf("question:\n%s", v)
	}
	if a, cmd = update(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")}); a.asking || cmd != nil {
		t.Fatal("n didn't keep Parcel open")
	}
	a, _ = update(a, quitMsg{})
	if _, cmd = update(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}); !isQuit(cmd) {
		t.Error("y didn't quit")
	}

	// nobody downloading: no question
	if _, cmd = update(App{}, tea.KeyMsg{Type: tea.KeyCtrlC}); !isQuit(cmd) {
		t.Error("ctrl+c didn't quit")
	}
}
