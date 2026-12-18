package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
)

// SeedsModel lists the files in the store: the ones shared, and
// unfinished downloads.
type SeedsModel struct {
	node   *node.Node
	files  []node.File
	loaded bool
	cursor int
	asking bool   // whether to remove the selected file
	note   string // what the last action did
}

// removedMsg says how removing a file went.
type removedMsg struct{ note string }

func NewSeedsModel(n *node.Node) SeedsModel {
	return SeedsModel{node: n}
}

// reset clears what was shown the last time the screen was open.
func (m SeedsModel) reset() SeedsModel {
	m.asking, m.note = false, ""
	return m
}

func (m SeedsModel) setFiles(files []node.File) SeedsModel {
	m.files, m.loaded = files, true
	m.cursor = max(0, min(m.cursor, len(files)-1))
	return m
}

func (m SeedsModel) Update(msg tea.Msg) (SeedsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case removedMsg:
		m.note = msg.note
		return m, loadFiles(m.node)
	case tea.KeyMsg:
		if m.asking {
			return m.answer(msg)
		}
		return m.handleKey(msg)
	}
	return m, nil
}

func (m SeedsModel) handleKey(k tea.KeyMsg) (SeedsModel, tea.Cmd) {
	f, selected := m.selected()
	switch k.String() {
	case "esc", "q":
		return m, navigateTo(screenHome)
	case "up", "k":
		m.cursor, m.note = max(m.cursor-1, 0), ""
	case "down", "j":
		m.cursor, m.note = max(0, min(m.cursor+1, len(m.files)-1)), ""
	case "c":
		if selected {
			m.note = copyCode(f.Code)
		}
	case "r":
		if selected && !f.Complete {
			return m, resume(f.Code)
		}
	case "x", "delete":
		if selected {
			m.asking, m.note = true, ""
		}
	}
	return m, nil
}

func (m SeedsModel) answer(k tea.KeyMsg) (SeedsModel, tea.Cmd) {
	switch k.String() {
	case "y", "Y":
		m.asking = false
		if f, ok := m.selected(); ok {
			return m, removeFile(m.node, f)
		}
	case "n", "N", "esc":
		m.asking = false
	}
	return m, nil
}

func (m SeedsModel) selected() (node.File, bool) {
	if m.cursor < len(m.files) {
		return m.files[m.cursor], true
	}
	return node.File{}, false
}

func removeFile(n *node.Node, f node.File) tea.Cmd {
	return func() tea.Msg {
		if err := n.Remove(f.Code); err != nil {
			return removedMsg{note: describe(err)}
		}
		return removedMsg{note: "Removed " + f.Name + "."}
	}
}

func (m SeedsModel) View() string {
	s := title("Seeds")
	switch {
	case !m.loaded:
		return s + styleMuted.Render("  Loading…") + "\n" + help("esc back")
	case len(m.files) == 0:
		s += styleMuted.Render("  Nothing here yet.") + "\n"
		s += styleMuted.Render("  Files you send or receive are listed here, and shared while Parcel is open.") + "\n"
		if m.note != "" {
			s += "\n  " + styleNormal.Render(m.note) + "\n"
		}
		return s + help("esc back")
	}

	for i, f := range m.files {
		name := f.Name
		if f.Folder {
			name += "/"
		}
		state := "sharing"
		if !f.Complete {
			state = fmt.Sprintf("%d%% downloaded", percent(f.Have, f.Size))
		}
		line := fmt.Sprintf("%-32s %10s  %s", fit(name, 32), humanBytes(f.Size), state)
		if i == m.cursor {
			s += styleSelected.Render("  ▶ "+line) + "\n"
		} else {
			s += styleNormal.Render("    "+line) + "\n"
		}
	}

	f := m.files[m.cursor]
	s += "\n" + styleMuted.Render("  Code  ") + styleNormal.Render(f.Code) + "\n"
	switch {
	case m.asking:
		s += "\n" + stylePrompt.Render("  Remove "+f.Name+"?") + "\n"
		s += styleMuted.Render("  It stops being shared, and Parcel's copy is deleted. Files you saved stay.") + "\n"
		return s + help("y remove", "n keep")
	case m.note != "":
		s += "\n  " + styleNormal.Render(m.note) + "\n"
	}

	keys := []string{"↑/↓ move", "c copy code"}
	if !f.Complete {
		keys = append(keys, "r resume")
	}
	return s + help(append(keys, "x remove", "esc back")...)
}
