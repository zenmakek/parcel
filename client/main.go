package main

import (
	"errors"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/config"
	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/lock"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/node"
	"github.com/zenmakek/parcel/client/store"
	"github.com/zenmakek/parcel/client/tui"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("Parcel", version)
		return
	}
	if err := run(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("bad configuration: %w", err)
	}

	// logging is optional, so a failure here is only a warning
	logs, err := logx.Init(cfg.LogDir())
	if err != nil {
		fmt.Println("warning: logging disabled:", err)
	} else {
		defer logs.Close()
	}
	logx.Printf("[parcel] version %s, server %s", version, cfg.TrackerAddr)

	lk, err := lock.Acquire(cfg.LockPath())
	if errors.Is(err, lock.ErrLocked) {
		return errors.New("Parcel is already open in another window.\n" +
			"To run a second copy, set PARCEL_HOME to another folder.")
	}
	if err != nil {
		return err
	}
	defer lk.Release()

	id, err := identity.LoadFrom(cfg.IdentityDir())
	if err != nil {
		return fmt.Errorf("failed to load identity: %w", err)
	}
	s, err := store.NewAt(cfg.StoreDir())
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	n, err := node.Open(cfg, id, s)
	if err != nil {
		return err
	}
	defer n.Close()

	p := tea.NewProgram(tui.NewApp(n, id.PeerID), tea.WithAltScreen())
	_, err = p.Run()
	return err
}
