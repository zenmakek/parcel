package main

import (
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/config"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/client/tui"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("Parcel", version)
		os.Exit(0)
	}

	// logging is optional, so a failure here is only a warning
	logs, err := openLog()
	if err != nil {
		fmt.Println("warning: logging disabled:", err)
	} else {
		defer logs.Close()
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Println("bad configuration:", err)
		os.Exit(1)
	}
	logx.Printf("[parcel] version %s, relay %s", version, cfg.RelayAddr)

	id, err := identity.New()
	if err != nil {
		fmt.Println("failed to load identity:", err)
		os.Exit(1)
	}

	s, err := store.New()
	if err != nil {
		fmt.Println("failed to open store:", err)
		os.Exit(1)
	}

	storeSize, _ := s.StoreSize()

	app := tui.NewApp(id.PeerID, storeSize, cfg.RelayAddr)
	p := tea.NewProgram(app, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}

func openLog() (io.Closer, error) {
	dir, err := logx.DefaultDir()
	if err != nil {
		return nil, err
	}
	return logx.Init(dir)
}
