package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zenmakek/parcel/client/node"
)

func TestDescribe(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{node.ErrNoSources, "No one is sharing this file right now"},
		{fmt.Errorf("%w: peer gone", node.ErrPeersFailed), "Couldn't download from anyone"},
		{fmt.Errorf("%w: dial tcp", node.ErrServerUnreachable), "Can't reach the Parcel server"},
		{node.ErrBadCode, "That isn't a Parcel code"},
		{fmt.Errorf("can't open x: %w", os.ErrNotExist), "There's no file or folder there."},
		{errors.New("disk full"), "Disk full."},
	} {
		if got := describe(tc.err); !strings.HasPrefix(got, tc.want) {
			t.Errorf("describe(%v) = %q, want %q...", tc.err, got, tc.want)
		}
	}
	if got := sentence(""); got != "Something went wrong." {
		t.Errorf("sentence(\"\") = %q", got)
	}
	if got := sentence("élan."); got != "Élan." {
		t.Errorf("sentence(élan.) = %q", got)
	}
}

func TestFormats(t *testing.T) {
	for b, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KB", 1536: "1.5 KB", 1 << 20: "1.0 MB", 5 << 30: "5.0 GB"} {
		if got := humanBytes(b); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", b, got, want)
		}
	}
	for d, want := range map[time.Duration]string{0: "0s", 59 * time.Second: "59s", 65 * time.Second: "1m 05s", 3*time.Hour + 4*time.Minute: "3h 04m"} {
		if got := humanDuration(d); got != want {
			t.Errorf("humanDuration(%v) = %q, want %q", d, got, want)
		}
	}
	if count(1, "file", "files") != "1 file" || count(2, "person", "people") != "2 people" {
		t.Error("count")
	}
	if percent(1, 3) != 33 || percent(5, 0) != 100 || percent(9, 4) != 100 {
		t.Error("percent")
	}
	if got := fit("holiday photos.zip", 8); got != "holiday…" {
		t.Errorf("fit = %q", got)
	}
}

func TestCleanPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	spaced := filepath.Join(dir, "My Files", "a.txt")
	for in, want := range map[string]string{
		spaced:                   spaced,
		`"` + spaced + `"`:       spaced,
		"  '" + spaced + "'  \n": spaced,
		"~":                      home,
		"~/notes.txt":            filepath.Join(home, "notes.txt"),
		`"`:                      `"`,
	} {
		if got := cleanPath(in); got != want {
			t.Errorf("cleanPath(%q) = %q, want %q", in, got, want)
		}
	}

	if runtime.GOOS == "windows" {
		return
	}
	// a path a shell escaped, as macOS Terminal writes a dropped file
	if got := cleanPath(`/no/such/My\ Files/a\(1\).txt`); got != "/no/such/My Files/a(1).txt" {
		t.Errorf("escaped path became %q", got)
	}
	// a real name with a backslash stays as it is
	odd := filepath.Join(dir, `back\slash.txt`)
	if err := os.WriteFile(odd, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got := cleanPath(odd); got != odd {
		t.Errorf("existing path became %q", got)
	}
}

func TestSpeed(t *testing.T) {
	start := time.Now()
	var s speed
	if s.add(start, 0).perSecond() != 0 {
		t.Error("speed from one sample")
	}
	s = s.add(start, 0).add(start.Add(2*time.Second), 20<<20)
	if got := s.perSecond(); got != 10<<20 {
		t.Errorf("speed = %v, want 10 MB/s", got)
	}
	// old samples drop out of the window
	s = s.add(start.Add(10*time.Second), 20<<20).add(start.Add(11*time.Second), 20<<20)
	if got := s.perSecond(); got != 0 {
		t.Errorf("speed after stalling = %v, want 0", got)
	}
}

func TestReceiveShowsProgress(t *testing.T) {
	m := NewReceiveModel(nil)
	m.state = receiveFetching
	m.progress = node.Progress{Stage: node.Downloading, Name: "film.mp4", Bytes: 50 << 20, TotalBytes: 100 << 20, Peers: 2, Relayed: 1}
	start := time.Now()
	m.speed = m.speed.add(start, 0).add(start.Add(5*time.Second), 50<<20)

	view := m.View()
	for _, want := range []string{"film.mp4", "100.0 MB", "50%", "10.0 MB/s", "5s left", "From 2 peers, 1 through the Parcel relay", "esc pause"} {
		if !strings.Contains(view, want) {
			t.Errorf("screen lacks %q:\n%s", want, view)
		}
	}

	for _, tc := range []struct {
		peers, relayed int
		want           string
	}{{0, 0, "Waiting"}, {1, 0, "From 1 peer, direct"}, {2, 2, "From 2 peers, through the Parcel relay"}} {
		if got := peersText(tc.peers, tc.relayed); !strings.HasPrefix(got, tc.want) {
			t.Errorf("peersText(%d, %d) = %q", tc.peers, tc.relayed, got)
		}
	}
}

func TestHomeShowsStatus(t *testing.T) {
	for _, tc := range []struct {
		status node.Status
		files  []node.File
		want   string
	}{
		{node.Status{Online: true}, nil, "● online"},
		{node.Status{}, nil, "connecting"},
		{node.Status{Err: fmt.Errorf("%w: refused", node.ErrServerUnreachable)}, nil, "can't reach the Parcel server"},
		{node.Status{Online: true, Uploads: 1}, nil, "1 person downloading from you"},
		{node.Status{}, []node.File{{Size: 2048, Complete: true}, {Size: 1 << 20}}, "1 file, 2.0 KB"},
	} {
		m := NewHomeModel("abc")
		m.status, m.files = tc.status, tc.files
		if v := m.View(); !strings.Contains(v, tc.want) {
			t.Errorf("home lacks %q:\n%s", tc.want, v)
		}
	}
}
