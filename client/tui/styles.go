package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorPrimary = lipgloss.Color("#00D4FF")
	colorSuccess = lipgloss.Color("#00FF88")
	colorError   = lipgloss.Color("#FF4444")
	colorMuted   = lipgloss.Color("#555555")
	colorText    = lipgloss.Color("#EEEEEE")
	colorCode    = lipgloss.Color("#FFD700")

	styleTitle = lipgloss.NewStyle().
			Foreground(colorPrimary).
			Bold(true).
			MarginBottom(1)

	styleSubtitle = lipgloss.NewStyle().
			Foreground(colorMuted).
			Italic(true)

	styleSelected = lipgloss.NewStyle().
			Foreground(colorPrimary).
			Bold(true)

	styleNormal = lipgloss.NewStyle().
			Foreground(colorText)

	styleMuted = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleSuccess = lipgloss.NewStyle().
			Foreground(colorSuccess).
			Bold(true)

	styleError = lipgloss.NewStyle().
			Foreground(colorError).
			Bold(true)

	// styleCode keeps a code on one line, so it copies in one piece.
	styleCode = lipgloss.NewStyle().
			Foreground(colorCode).
			Bold(true)

	stylePrompt = lipgloss.NewStyle().
			Foreground(colorPrimary).
			Bold(true)

	styleProgressDone = lipgloss.NewStyle().
				Foreground(colorSuccess)
)
