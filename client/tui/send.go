package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
	"github.com/zenmakek/parcel/shared/chunk"
)

type sendState int

const (
	sendInput sendState = iota
	sendReading
	sendShared
	sendFailed
)

// SendModel shares a file or folder and shows its code.
type SendModel struct {
	node     *node.Node
	state    sendState
	input    textinput.Model
	note     string // under the input, such as why nothing was shared
	job      *job
	progress node.Progress
	manifest *chunk.Manifest
	copied   string // what happened when c was pressed
	err      string
	online   bool // whether others can find shared files now
}

// writeClipboard copies text. Tests replace it.
var writeClipboard = clipboard.WriteAll

func NewSendModel(n *node.Node) SendModel {
	ti := textinput.New()
	ti.Placeholder = "drag a file or folder here, or type its path"
	ti.Focus()
	ti.Width = 60
	ti.CharLimit = 4096
	return SendModel{node: n, input: ti}
}

func (m SendModel) Update(msg tea.Msg) (SendModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)
	case progressMsg:
		if msg.job == m.job {
			m.progress = msg.p
			return m, m.job.next()
		}
		return m, nil
	case doneMsg:
		if msg.job != m.job {
			return m, nil
		}
		m.job = nil
		if msg.err != nil {
			m.state, m.err = sendFailed, describe(msg.err)
		} else {
			m.state, m.manifest = sendShared, msg.result.(*chunk.Manifest)
		}
		return m, nil
	}
	if m.state == sendInput {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m SendModel) handleKey(k tea.KeyMsg) (SendModel, tea.Cmd) {
	switch m.state {
	case sendInput:
		switch k.Type {
		case tea.KeyEsc:
			return m, navigateTo(screenHome)
		case tea.KeyEnter:
			return m.share(cleanPath(m.input.Value()))
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd

	case sendReading:
		if k.Type == tea.KeyEsc {
			m.stop()
			m.state, m.note = sendInput, "Stopped. Nothing was shared."
		}

	case sendShared:
		switch {
		case k.Type == tea.KeyEnter, k.Type == tea.KeyEsc:
			return m, navigateTo(screenHome)
		case k.String() == "c":
			m.copied = copyCode(m.manifest.FileHash)
		}

	case sendFailed:
		switch k.Type {
		case tea.KeyEnter:
			m.state, m.note = sendInput, ""
		case tea.KeyEsc:
			return m, navigateTo(screenHome)
		}
	}
	return m, nil
}

func (m SendModel) share(path string) (SendModel, tea.Cmd) {
	if path == "" {
		m.note = "Type the path of a file or folder, or drag one into this window."
		return m, nil
	}
	m.state, m.note, m.copied = sendReading, "", ""
	m.progress = node.Progress{Name: filepath.Base(path)}
	var cmd tea.Cmd
	m.job, cmd = startJob(func(ctx context.Context, report func(node.Progress)) (any, error) {
		return m.node.Share(ctx, path, report)
	})
	return m, cmd
}

// stop cancels a share in progress.
func (m *SendModel) stop() {
	if m.job != nil {
		m.job.cancel()
		m.job = nil
	}
}

func (m SendModel) View() string {
	s := title("Send")
	switch m.state {
	case sendInput:
		s += stylePrompt.Render("  File or folder to share:") + "\n"
		s += "  " + m.input.View() + "\n"
		if m.note != "" {
			s += "\n  " + styleMuted.Render(m.note) + "\n"
		}
		return s + help("enter share", "esc back")

	case sendReading:
		p := m.progress
		total := humanBytes(p.TotalBytes)
		if p.Folder {
			total = "about " + total // the archive's size is known only at the end
		}
		s += styleNormal.Render("  Preparing "+p.Name+"…") + "\n\n"
		if p.TotalBytes > 0 {
			s += "  " + bar(p.Bytes, p.TotalBytes) + "\n"
			s += styleMuted.Render("  "+humanBytes(p.Bytes)+" of "+total) + "\n"
		}
		return s + help("esc stop")

	case sendShared:
		size := humanBytes(m.manifest.TotalSize)
		if m.manifest.IsArchive {
			size = "folder, " + size
		}
		s += styleSuccess.Render("  ✓ Sharing "+node.DisplayName(m.manifest)) + styleMuted.Render(" ("+size+")") + "\n\n"
		s += styleNormal.Render("  Give your friend this code:") + "\n\n"
		s += "  " + styleCode.Render(m.manifest.FileHash) + "\n\n"
		if m.copied != "" {
			s += styleNormal.Render("  "+m.copied) + "\n\n"
		}
		if !m.online {
			s += styleError.Render("  Parcel can't reach its server right now, so no one can find this file yet.") + "\n" +
				styleMuted.Render("  It keeps trying while Parcel is open.") + "\n\n"
		}
		s += styleMuted.Render("  They can download it while Parcel is open here.") + "\n"
		s += styleMuted.Render("  Stop sharing it any time in Seeds.") + "\n"
		return s + help("c copy code", "enter done")

	case sendFailed:
		s += styleError.Render("  ✗ "+m.err) + "\n"
		return s + help("enter try another", "esc back")
	}
	return s
}

// copyCode puts a code on the clipboard and says how it went.
func copyCode(code string) string {
	if err := writeClipboard(code); err != nil {
		return "Couldn't copy it here: select the code with your mouse instead."
	}
	return "Copied."
}

// cleanPath turns typed or dropped text into a path. It removes the
// quotes terminals put around paths with spaces, expands ~, and on Linux
// and macOS undoes the backslashes a shell puts before spaces.
func cleanPath(text string) string {
	p := strings.TrimSpace(text)
	if len(p) >= 2 && (p[0] == '"' || p[0] == '\'') && p[len(p)-1] == p[0] {
		p = p[1 : len(p)-1]
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	if runtime.GOOS != "windows" && strings.Contains(p, `\`) {
		if _, err := os.Stat(p); err != nil {
			p = unescape(p)
		}
	}
	return p
}

// unescape drops each backslash and keeps the character after it.
func unescape(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	return b.String()
}
