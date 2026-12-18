package tui

import (
	"context"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zenmakek/parcel/client/node"
)

// progressTick is how often a running job's progress is shown.
const progressTick = 100 * time.Millisecond

// job runs a share or a download in the background. Its progress and its
// result reach the screen that started it as messages.
type job struct {
	cancel   context.CancelFunc
	progress chan node.Progress // holds only the newest
	done     chan doneMsg
}

// progressMsg is a running job's newest progress.
type progressMsg struct {
	job *job
	p   node.Progress
	at  time.Time
}

// doneMsg is a job's result.
type doneMsg struct {
	job    *job
	result any // the share's manifest, or where the download was saved
	err    error
}

// startJob runs work on its own goroutine. It returns the job and the
// command that waits for its first message.
func startJob(work func(ctx context.Context, report func(node.Progress)) (any, error)) (*job, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{
		cancel:   cancel,
		progress: make(chan node.Progress, 1),
		done:     make(chan doneMsg, 1),
	}
	go func() {
		result, err := work(ctx, j.report)
		cancel()
		j.done <- doneMsg{job: j, result: result, err: err}
	}()
	return j, j.next()
}

// report keeps only the newest progress, so the work never waits for the
// screen. Work reports from one goroutine at a time.
func (j *job) report(p node.Progress) {
	select {
	case <-j.progress:
	default:
	}
	select {
	case j.progress <- p:
	default:
	}
}

// next waits for the job's next message: its result, or its progress at
// most once every progressTick.
func (j *job) next() tea.Cmd {
	return func() tea.Msg {
		t := time.NewTimer(progressTick)
		defer t.Stop()
		select {
		case msg := <-j.done:
			return msg
		case <-t.C:
		}
		select {
		case p := <-j.progress:
			return progressMsg{job: j, p: p, at: time.Now()}
		case msg := <-j.done:
			return msg
		}
	}
}

// speedWindow is how far back speed looks.
const speedWindow = 5 * time.Second

// speed estimates a transfer rate from recent progress.
type speed struct {
	samples []sample
}

type sample struct {
	at    time.Time
	bytes int64
}

// add returns s with a new sample, keeping those within speedWindow.
func (s speed) add(at time.Time, bytes int64) speed {
	samples := append(slices.Clip(s.samples), sample{at, bytes})
	for len(samples) > 2 && at.Sub(samples[0].at) > speedWindow {
		samples = samples[1:]
	}
	return speed{samples: samples}
}

// perSecond returns bytes per second, or 0 while it is too soon to tell.
func (s speed) perSecond() float64 {
	if len(s.samples) < 2 {
		return 0
	}
	first, last := s.samples[0], s.samples[len(s.samples)-1]
	secs := last.at.Sub(first.at).Seconds()
	if secs < 0.5 {
		return 0
	}
	return float64(last.bytes-first.bytes) / secs
}
