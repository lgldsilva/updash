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

// LogCleanupCancelled reports a cancelled cleanup: what was freed and how many
// items were never started. Per-item results were already logged as they ran.
func (s *State) LogCleanupCancelled(msg CleanAllDoneMsg) {
	freed := cleaner.FormatBytes(msg.BytesFreed)
	s.LastSummary = fmt.Sprintf("⚠ Cleanup cancelled — %s freed, %d item(s) not started", freed, msg.Skipped)
	s.AddLog(fmt.Sprintf("Cleanup cancelled — %s freed, %d item(s) not started", freed, msg.Skipped), false)
}
