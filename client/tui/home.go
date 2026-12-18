package tui

import (
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
)

type HomeModel struct {
	cursor int
	peerID string
	status node.Status
	files  []node.File
}

type menuItem struct {
	label       string
	description string
}

var menuItems = []menuItem{
	{"Send", "Share a file or folder"},
	{"Receive", "Download with a code"},
	{"Seeds", "Files you share, and unfinished downloads"},
	{"Quit", "Exit Parcel"},
}

func NewHomeModel(peerID string) HomeModel {
	return HomeModel{peerID: peerID}
}

func (m HomeModel) Update(msg tea.Msg) (HomeModel, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(menuItems)-1)
	case "enter", " ":
		switch m.cursor {
		case 0:
			return m, navigateTo(screenSend)
		case 1:
			return m, navigateTo(screenReceive)
		case 2:
			return m, navigateTo(screenSeeds)
		case 3:
			return m, requestQuit
		}
	case "q":
		return m, requestQuit
	}
	return m, nil
}

func (m HomeModel) View() string {
	banner := styleTitle.Render(`
  ██████╗  █████╗ ██████╗  ██████╗███████╗██╗
  ██╔══██╗██╔══██╗██╔══██╗██╔════╝██╔════╝██║
  ██████╔╝███████║██████╔╝██║     █████╗  ██║
  ██╔═══╝ ██╔══██║██╔══██╗██║     ██╔══╝  ██║
  ██║     ██║  ██║██║  ██║╚██████╗███████╗███████╗
  ╚═╝     ╚═╝  ╚═╝╚═╝  ╚═╝ ╚═════╝╚══════╝╚══════╝`)

	subtitle := styleSubtitle.Render("  No accounts. No links. Just a code.") + "\n"

	info := infoLine("Server", serverText(m.status)) +
		infoLine("Sharing", sharingText(m.files, m.status.Uploads)) +
		infoLine("Peer ID", styleMuted.Render(shortID(m.peerID))) + "\n"

	menu := ""
	for i, item := range menuItems {
		cursor := "  "
		label := styleNormal.Render(item.label)
		desc := styleMuted.Render("  " + item.description)
		if i == m.cursor {
			cursor = styleSelected.Render("▶ ")
			label = styleSelected.Render(item.label)
		}
		menu += fmt.Sprintf("%s%s\n%s\n\n", cursor, label, desc)
	}

	return banner + "\n" + subtitle + "\n" + info + menu + help("↑/↓ move", "enter select", "q quit")
}

func infoLine(name, value string) string {
	return styleMuted.Render(fmt.Sprintf("  %-9s", name)) + value + "\n"
}

// serverText says whether others can find this client's files.
func serverText(s node.Status) string {
	switch {
	case s.Online:
		return styleSuccess.Render("● online")
	case s.Err == nil:
		return styleMuted.Render("● connecting…")
	case errors.Is(s.Err, node.ErrServerUnreachable):
		return styleError.Render("● can't reach the Parcel server") + styleMuted.Render(", retrying")
	default:
		return styleError.Render("● " + s.Err.Error())
	}
}

func sharingText(files []node.File, uploads int) string {
	n, size := 0, int64(0)
	for _, f := range files {
		if f.Complete {
			n++
			size += f.Size
		}
	}
	text := "nothing yet"
	if n > 0 {
		text = fmt.Sprintf("%s, %s", count(n, "file", "files"), humanBytes(size))
	}
	if uploads > 0 {
		text += "  ·  " + count(uploads, "person", "people") + " downloading from you"
	}
	return styleNormal.Render(text)
}
