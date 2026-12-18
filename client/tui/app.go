// Package tui is Parcel's terminal interface. It drives a node.Node.
package tui

import (
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
)

// statusEvery is how often the node's status is read.
const statusEvery = time.Second

type screen int

const (
	screenHome screen = iota
	screenSend
	screenReceive
	screenSeeds
)

// App is the whole interface: the home screen, and the Send, Receive and
// Seeds screens.
type App struct {
	node    *node.Node
	current screen
	home    HomeModel
	send    SendModel
	receive ReceiveModel
	seeds   SeedsModel
	status  node.Status
	asking  bool // whether to quit while someone downloads from this client
}

type (
	navigateMsg struct{ to screen }
	resumeMsg   struct{ code string } // continue an unfinished download
	quitMsg     struct{}
	statusMsg   node.Status
	filesMsg    []node.File
)

func NewApp(n *node.Node, peerID string) App {
	return App{
		node:    n,
		home:    NewHomeModel(peerID),
		send:    NewSendModel(n),
		receive: NewReceiveModel(n),
		seeds:   NewSeedsModel(n),
	}
}

func (a App) Init() tea.Cmd {
	return tea.Batch(readStatus(a.node, 0), loadFiles(a.node))
}

func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if a.asking {
			return a.answerQuit(msg)
		}
		if msg.Type == tea.KeyCtrlC {
			return a.quit()
		}
	case quitMsg:
		return a.quit()
	case statusMsg:
		a.status = node.Status(msg)
		a.home.status = a.status
		a.send.online = a.status.Online
		return a, readStatus(a.node, statusEvery)
	case filesMsg:
		a.home.files = msg
		a.seeds = a.seeds.setFiles(msg)
		return a, nil
	case navigateMsg:
		return a.navigate(msg.to)
	case resumeMsg:
		a.current = screenReceive
		var cmd tea.Cmd
		a.receive, cmd = NewReceiveModel(a.node).start(msg.code)
		return a, cmd
	}

	var cmd tea.Cmd
	switch a.current {
	case screenHome:
		a.home, cmd = a.home.Update(msg)
	case screenSend:
		a.send, cmd = a.send.Update(msg)
	case screenReceive:
		a.receive, cmd = a.receive.Update(msg)
	case screenSeeds:
		a.seeds, cmd = a.seeds.Update(msg)
	}
	return a, cmd
}

func (a App) View() string {
	if a.asking {
		return quitView(a.status.Uploads)
	}
	switch a.current {
	case screenSend:
		return a.send.View()
	case screenReceive:
		return a.receive.View()
	case screenSeeds:
		return a.seeds.View()
	default:
		return a.home.View()
	}
}

func (a App) navigate(to screen) (App, tea.Cmd) {
	a.current = to
	switch to {
	case screenHome:
		a.send.stop()
		a.receive.stop()
		online := a.send.online
		a.send, a.receive = NewSendModel(a.node), NewReceiveModel(a.node)
		a.send.online = online
		return a, loadFiles(a.node)
	case screenSend, screenReceive:
		return a, textinput.Blink
	case screenSeeds:
		a.seeds = a.seeds.reset()
		return a, loadFiles(a.node)
	}
	return a, nil
}

// quit ends the program, asking first if someone is downloading from this
// client.
func (a App) quit() (App, tea.Cmd) {
	if a.status.Uploads > 0 {
		a.asking = true
		return a, nil
	}
	return a, tea.Quit
}

func (a App) answerQuit(k tea.KeyMsg) (App, tea.Cmd) {
	switch k.String() {
	case "y", "Y", "ctrl+c":
		return a, tea.Quit
	case "n", "N", "esc":
		a.asking = false
	}
	return a, nil
}

func quitView(uploads int) string {
	who := "Someone is"
	if uploads > 1 {
		who = count(uploads, "person", "people") + " are"
	}
	return title("Quit") +
		styleNormal.Render("  "+who+" downloading from you.") + "\n\n" +
		styleMuted.Render("  If you quit now, their download pauses until you open Parcel again.") + "\n\n" +
		stylePrompt.Render("  Quit anyway?") +
		help("y quit", "n stay")
}

func navigateTo(s screen) tea.Cmd {
	return func() tea.Msg { return navigateMsg{to: s} }
}

func requestQuit() tea.Msg { return quitMsg{} }

func resume(code string) tea.Cmd {
	return func() tea.Msg { return resumeMsg{code: code} }
}

// readStatus reads the node's status after d.
func readStatus(n *node.Node, d time.Duration) tea.Cmd {
	if d == 0 {
		return func() tea.Msg { return statusMsg(n.Status()) }
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return statusMsg(n.Status()) })
}

// loadFiles lists the node's files in the background, since checking
// unfinished downloads reads the disk.
func loadFiles(n *node.Node) tea.Cmd {
	return func() tea.Msg { return filesMsg(n.Files()) }
}
