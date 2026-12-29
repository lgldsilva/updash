package tui

import (
	"context"
	"fmt"

	"github.com/lgldsilva/updash/internal/cleaner"
)

// Cleanup cancellation keeps the running worker "current": its generation is
// not advanced, so its messages (including the final CleanAllDoneMsg) are
// still applied. The context is recreated only once the worker has reported.

// cancelCleanup asks the running cleanup to stop at the next step boundary.
// The command or removal in progress finishes; nothing new starts and no rescan
// runs, so the current item may be left partly cleaned.
func (s *State) cancelCleanup() {
	if s.cleanCancelRequested {
		return
	}
	s.cleanCancelRequested = true
	if s.Cancel != nil {
		s.Cancel()
	}
	s.LastSummary = s.cancelNotice()
	s.AddLog("Cleanup cancel requested: the running step finishes, nothing new starts; the current item may be left partly cleaned", false)
}

// cancelNotice is what the status line shows while a cancelled cleanup waits
// for its running step.
func (s *State) cancelNotice() string {
	if s.QuitPending {
		return "Cancelling… press q again to force quit"
	}
	return "Cancelling… waiting for the running step"
}

// RequestQuitAfterCleanup is the first q / Ctrl+C during a cleanup: it cancels
// the cleanup and the program exits once CleanAllDoneMsg arrives. A second
// press (see QuitPending) forces the exit.
func (s *State) RequestQuitAfterCleanup() {
	s.QuitPending = true
	s.cancelCleanup()
	s.LastSummary = s.cancelNotice()
}

// FinishCleanup runs on the event loop when the worker reports completion.
// It clears the busy flags and gives the next operation a live context.
func (s *State) FinishCleanup() {
	s.Cleaning = false
	s.OperationLabel = ""
	s.cleanCancelRequested = false
	if s.Ctx == nil || s.Ctx.Err() != nil {
		if s.Cancel != nil {
			s.Cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.Ctx = ctx
		s.Cancel = cancel
	}
}

// Progress includes confirmed work even if cleanup failed or was cancelled.
func (msg CleanAllDoneMsg) Progress() string {
	if msg.RemovedContainers > 0 {
		removed := cleaner.ContainerRemovalSummary(msg.RemovedContainers)
		if msg.BytesFreed > 0 {
			removed += ", " + cleaner.FormatBytes(msg.BytesFreed) + " freed"
		}
		return removed
	}
	if msg.BytesFreed > 0 || msg.Cancelled {
		return cleaner.FormatBytes(msg.BytesFreed) + " freed"
	}
	return ""
}

// LogCleanupCancelled reports a cancelled cleanup and the items never started.
func (s *State) LogCleanupCancelled(msg CleanAllDoneMsg) {
	summary := fmt.Sprintf("Cleanup cancelled — %s, %d item(s) not started", msg.Progress(), msg.Skipped)
	s.LastSummary = "⚠ " + summary
	s.AddLog(summary, false)
}
