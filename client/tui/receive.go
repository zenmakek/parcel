package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
)

type receiveState int

const (
	receiveInput receiveState = iota
	receiveFetching
	receiveSaved
	receiveFailed
)

// ReceiveModel downloads a file by its code.
type ReceiveModel struct {
	node     *node.Node
	state    receiveState
	input    textinput.Model
	note     string // under the input, such as how to resume
	code     string
	job      *job
	progress node.Progress
	speed    speed
	path     string // where the file was saved
	err      string
}

func NewReceiveModel(n *node.Node) ReceiveModel {
	ti := textinput.New()
	ti.Placeholder = "paste the code here"
	ti.Focus()
	ti.Width = 66
	ti.CharLimit = 256 // room for pasted line breaks and spaces
	return ReceiveModel{node: n, input: ti}
}

func (m ReceiveModel) Update(msg tea.Msg) (ReceiveModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)
	case progressMsg:
		if msg.job != m.job {
			return m, nil
		}
		if msg.p.Stage == node.Downloading {
			m.speed = m.speed.add(msg.at, msg.p.Bytes)
		}
		m.progress = msg.p
		return m, m.job.next()
	case doneMsg:
		if msg.job != m.job {
			return m, nil
		}
		m.job = nil
		if msg.err != nil {
			m.state, m.err = receiveFailed, describe(msg.err)
		} else {
			m.state, m.path = receiveSaved, msg.result.(string)
		}
		return m, nil
	}
	if m.state == receiveInput {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m ReceiveModel) handleKey(k tea.KeyMsg) (ReceiveModel, tea.Cmd) {
	switch m.state {
	case receiveInput:
		switch k.Type {
		case tea.KeyEsc:
			return m, navigateTo(screenHome)
		case tea.KeyEnter:
			code, err := node.ParseCode(m.input.Value())
			if err != nil {
				m.note = describe(err)
				return m, nil
			}
			return m.start(code)
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd

	case receiveFetching:
		if k.Type == tea.KeyEsc {
			m.stop()
			m.state = receiveInput
			m.input.SetValue(m.code)
			m.note = "Paused. What arrived is kept: press enter to carry on."
		}

	case receiveSaved:
		if k.Type == tea.KeyEnter || k.Type == tea.KeyEsc {
			return m, navigateTo(screenHome)
		}

	case receiveFailed:
		switch k.Type {
		case tea.KeyEnter:
			return m.start(m.code)
		case tea.KeyEsc:
			m.state, m.note = receiveInput, ""
			m.input.SetValue(m.code)
		}
	}
	return m, nil
}

// start downloads the file with the given code.
func (m ReceiveModel) start(code string) (ReceiveModel, tea.Cmd) {
	m.state, m.code, m.note = receiveFetching, code, ""
	m.progress, m.speed = node.Progress{}, speed{}
	var cmd tea.Cmd
	m.job, cmd = startJob(func(ctx context.Context, report func(node.Progress)) (any, error) {
		return m.node.Fetch(ctx, code, report)
	})
	return m, cmd
}

// stop cancels a download in progress. Its chunks stay in the store.
func (m *ReceiveModel) stop() {
	if m.job != nil {
		m.job.cancel()
		m.job = nil
	}
}

func (m ReceiveModel) View() string {
	s := title("Receive")
	switch m.state {
	case receiveInput:
		s += stylePrompt.Render("  Code:") + "\n"
		s += "  " + m.input.View() + "\n"
		if m.note != "" {
			s += "\n  " + styleMuted.Render(m.note) + "\n"
		}
		return s + help("enter download", "esc back")

	case receiveFetching:
		return s + m.progressView() + help("esc pause")

	case receiveSaved:
		s += styleSuccess.Render("  ✓ Saved "+filepath.Base(m.path)) + "\n"
		s += styleNormal.Render("    "+m.path) + "\n\n"
		s += styleMuted.Render("  You're sharing it too while Parcel is open.") + "\n"
		return s + help("enter done")

	case receiveFailed:
		s += styleError.Render("  ✗ "+m.err) + "\n"
		return s + help("enter try again", "esc back")
	}
	return s
}

func (m ReceiveModel) progressView() string {
	p := m.progress
	s := ""
	if p.Name != "" {
		kind := humanBytes(p.TotalBytes)
		if p.Folder {
			kind = "folder, " + kind
		}
		s += styleNormal.Render("  "+p.Name) + styleMuted.Render("  ("+kind+")") + "\n\n"
	}

	switch p.Stage {
	case node.Finding:
		return s + styleMuted.Render("  Looking for people sharing this file…") + "\n"
	case node.Connecting:
		return s + styleMuted.Render("  Connecting…") + "\n"
	case node.Saving:
		return s + styleMuted.Render("  Checking the file and saving it…") + "\n"
	}

	s += "  " + bar(p.Bytes, p.TotalBytes) + "\n"
	line := humanBytes(p.Bytes) + " of " + humanBytes(p.TotalBytes)
	if rate := m.speed.perSecond(); rate > 0 {
		line += "  ·  " + humanBytes(int64(rate)) + "/s"
		left := time.Duration(float64(p.TotalBytes-p.Bytes) / rate * float64(time.Second))
		line += "  ·  " + humanDuration(left) + " left"
	}
	s += styleMuted.Render("  "+line) + "\n"
	return s + styleMuted.Render("  "+peersText(p.Peers, p.Relayed)) + "\n"
}

// peersText says how many peers a download comes from, and how.
func peersText(peers, relayed int) string {
	switch {
	case peers == 0:
		return "Waiting for a peer…"
	case relayed == 0:
		return fmt.Sprintf("From %s, direct", count(peers, "peer", "peers"))
	case relayed == peers:
		return fmt.Sprintf("From %s, through the Parcel relay", count(peers, "peer", "peers"))
	default:
		return fmt.Sprintf("From %s, %d through the Parcel relay", count(peers, "peer", "peers"), relayed)
	}
}
