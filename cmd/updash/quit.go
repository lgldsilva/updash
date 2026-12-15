package main

import tea "github.com/charmbracelet/bubbletea"

// onQuit exits at once unless a cleanup is running. During a cleanup the first
// q or Ctrl+C cancels it and the program exits after its CleanAllDoneMsg; a
// second q or Ctrl+C forces the exit.
func (m *bubbleModel) onQuit() (tea.Model, tea.Cmd) {
	if m.state.Cleaning && !m.state.QuitPending {
		m.state.RequestQuitAfterCleanup()
		return m, nil
	}
	m.state.Cancel()
	m.state.ClearElevation()
	return m, tea.Quit
}

// quitIfRequested exits once the cleanup that a q press was waiting for has
// reported. It is a no-op otherwise.
func (m *bubbleModel) quitIfRequested() (tea.Model, tea.Cmd) {
	if !m.state.QuitPending {
		return m, nil
	}
	m.state.Cancel()
	m.state.ClearElevation()
	return m, tea.Quit
}
