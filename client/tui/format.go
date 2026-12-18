package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zenmakek/parcel/client/node"
)

// describe turns an error into a sentence for the screen.
func describe(err error) string {
	switch {
	case errors.Is(err, node.ErrNoSources):
		return "No one is sharing this file right now. Ask the sender to open Parcel, then try again."
	case errors.Is(err, node.ErrPeersFailed):
		return "Couldn't download from anyone sharing this file. Try again in a minute."
	case errors.Is(err, node.ErrServerUnreachable):
		return "Can't reach the Parcel server. Check your internet connection, then try again."
	case errors.Is(err, node.ErrBadCode):
		return "That isn't a Parcel code. A code is 64 letters and digits."
	case errors.Is(err, fs.ErrNotExist):
		return "There's no file or folder there."
	case errors.Is(err, fs.ErrPermission):
		return "Parcel isn't allowed to open that."
	}
	return sentence(err.Error())
}

// sentence starts msg with a capital and ends it with a full stop.
func sentence(msg string) string {
	if msg == "" {
		return "Something went wrong."
	}
	r, n := utf8.DecodeRuneInString(msg)
	msg = string(unicode.ToUpper(r)) + msg[n:]
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg
}

// humanBytes formats a size, such as 1.5 MB.
func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTP"[exp])
}

// humanDuration formats a time left, such as 3m 05s.
func humanDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// count formats a number of things, such as 1 file or 3 files.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func percent(done, total int64) int {
	if total <= 0 {
		return 100
	}
	return int(min(done, total) * 100 / total)
}

// bar draws a progress bar.
func bar(done, total int64) string {
	const width = 30
	filled := percent(done, total) * width / 100
	return styleProgressDone.Render(strings.Repeat("█", filled)) +
		styleMuted.Render(strings.Repeat("░", width-filled)) +
		styleNormal.Render(fmt.Sprintf("  %d%%", percent(done, total)))
}

// fit shortens name to at most width characters.
func fit(name string, width int) string {
	runes := []rune(name)
	if len(runes) <= width {
		return name
	}
	return string(runes[:width-1]) + "…"
}

func title(name string) string {
	return styleTitle.Render("  [ "+name+" ]") + "\n\n"
}

// help lists keys at the bottom of a screen.
func help(keys ...string) string {
	return "\n" + styleMuted.Render("  "+strings.Join(keys, "  •  "))
}

func shortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12] + "…"
}
