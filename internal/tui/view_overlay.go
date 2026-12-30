package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// renderDialogHeader renders the title line followed by one blank line.
// It must not lead with a blank line: fitOverlay clips from the end, so a
// leading blank would survive while the real content got cut.
func renderDialogHeader(icon, title string) string {
	return ConfirmStyle.Render(fmt.Sprintf(" %s %s", icon, title)) + tuiBlankLine
}

// renderDialogFooter renders a one-line footer hint with the standard style.
func renderDialogFooter(hint string) string {
	return FooterStyle.Render(hint)
}

// elevationCopy describes what the password prompt is for on this platform.
// The old text hardcoded macOS/MAS advice, which is wrong on Linux and
// Windows. It reads the detected platform, not the build host, so tests and a
// cross-compiled binary agree.
func (s *State) elevationCopy() (title, detail string) {
	switch s.Platform.OS {
	case "darwin":
		return "Administrator password required",
			"Your Mac login password (for sudo). MAS uses the system sudo cache —\n" +
				"asked right before App Store updates, not during long brew downloads."
	case "windows":
		return "Administrator privileges required",
			"Windows elevation never types a password into updash: confirm the UAC\n" +
				"prompt. Press Enter to continue, Esc to cancel."
	default:
		return "sudo password required",
			"Your sudo password is used for apt/dnf/zypper/pacman/snap updates and\n" +
				"system-wide cleanups. It is kept in memory for this session only."
	}
}

// passwordBody is the explanatory part of the prompt (clip-able).
func (s *State) passwordBody() []string {
	title, detail := s.elevationCopy()
	body := splitBody(renderDialogHeader("🔐", title))
	for _, line := range strings.Split(detail, tuiNewline) {
		body = append(body, VerCurrentStyle.Render(" "+line))
	}
	return body
}

// passwordInput is the interactive part: the masked field and any error.
// It is pinned so a short terminal can clip the explanation but never the
// field the user has to type into.
func (s *State) passwordInput() []string {
	masked := strings.Repeat("•", len(s.PasswordInput))
	lines := []string{"", ButtonStyle.Render(tuiSpace) + masked + "_"}
	if s.PasswordError != "" {
		lines = append(lines, "", ItemErrorStyle.Render(" ✘ "+s.PasswordError))
	}
	return lines
}

// passwordOverlay keeps the input field, the error and the key hints on screen.
func (s *State) passwordOverlay() []string {
	return s.fitOverlay(s.passwordBody(), s.passwordInput(), s.renderPasswordFooter())
}

func (s *State) renderPasswordFooter() string {
	if s.Platform.OS == "windows" {
		return renderDialogFooter("[Enter] continue  [Esc] cancel")
	}
	return renderDialogFooter("[Enter] submit  [Esc] cancel")
}

// confirmParts splits the confirmation dialog into a clip-able body and the
// buttons that must always stay visible.
func (s *State) confirmParts() (body, buttons []string) {
	body = splitBody(renderDialogHeader("⚠", strings.SplitN(s.ConfirmMsg, "\n", 2)[0]))
	for i, line := range strings.Split(s.ConfirmMsg, "\n") {
		if i == 0 {
			continue // rendered in header
		}
		body = append(body, VerCurrentStyle.Render(truncatePlain(line, s.contentWidth()-4)))
	}
	for _, line := range planDialogLines(s.PendingCleanItems, s.contentWidth()-4) {
		body = append(body, VerCurrentStyle.Render(line))
	}
	buttons = []string{
		"",
		ButtonStyle.Render(" Y") + "  yes  " + ButtonStyle.Render(" N") + "  no",
	}
	return body, buttons
}

// confirmOverlay keeps the yes/no buttons and the key hints on screen even
// when the item list has to be clipped.
func (s *State) confirmOverlay() []string {
	body, buttons := s.confirmParts()
	window, _ := s.windowAt(body, s.confirmBudget(), s.ConfirmScroll)
	return s.fitOverlay(window, buttons, s.renderConfirmFooter())
}

// renderConfirmFooter shows key hints during confirmation.
func (s *State) renderConfirmFooter() string {
	return renderDialogFooter("[Y] yes  [N] no  [Esc] cancel")
}

// singleLine collapses multi-line log text into one paintable row so a
// multi-line item Log can never break the frame's line accounting.
func singleLine(text string) string {
	if !strings.ContainsAny(text, "\r\n") {
		return text
	}
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	return strings.Join(fields, " ")
}

// helpBinding is one keyboard shortcut shown on the help screen.
type helpBinding struct {
	keys string
	desc string
}

// helpSections returns the help content grouped by context.
func helpSections() [][]helpBinding {
	return [][]helpBinding{
		{
			{keys: "↑ / k, ↓ / j", desc: "Move cursor up/down"},
			{keys: "PgUp / PgDown", desc: "Jump one page"},
			{keys: "Home / End", desc: "Jump to first/last item"},
		},
		{
			{keys: "1 / 2 / 3", desc: "Switch tab (Updates / Cleanup / Logs)"},
			{keys: "← / →", desc: "Previous / next tab"},
			{keys: "Space", desc: "Toggle selection"},
			{keys: "* / -", desc: "Select all / none in current tab"},
			{keys: ".", desc: "Select all in current category"},
		},
		{
			{keys: "U", desc: "Update selected items"},
			{keys: "A", desc: "Update all (Updates tab) / Clean all (Cleanup tab)"},
			{keys: "C", desc: "Clean selected items"},
		},
		{
			{keys: "/", desc: "Filter items by name"},
			{keys: "Enter", desc: "Show item details / output"},
			{keys: "Esc", desc: "Cancel filter, dialog, or running operation"},
			{keys: "R", desc: "Refresh scan"},
			{keys: "F5", desc: "Retry failed or unverified source"},
		},
		{
			{keys: "Q / Ctrl+C", desc: "Quit updash"},
		},
	}
}

// helpLines lays shortcuts out in one or two columns. Two columns are only
// used when each one gets a readable description width.
func (s *State) helpLines() []string {
	bindings := make([]helpBinding, 0, 24)
	for _, section := range helpSections() {
		bindings = append(bindings, section...)
	}

	const keyW = 16
	cw := s.contentWidth()
	lines := []string{
		ConfirmStyle.Render(" ⌨ Keyboard shortcuts"),
		"",
	}
	twoColumns := cw >= 100 && len(bindings) > 10
	if twoColumns {
		colW := (cw - 2) / 2
		descW := colW - keyW - 2
		half := (len(bindings) + 1) / 2
		left, right := bindings[:half], bindings[half:]
		for i := 0; i < half; i++ {
			line := joinRow(s.helpRow(left[i], keyW, descW), lipgloss.NewStyle().Render(tuiIndent))
			if i < len(right) {
				line = joinRow(line, s.helpRow(right[i], keyW, descW))
			}
			lines = append(lines, line)
		}
	} else {
		descW := cw - keyW - 2
		for _, b := range bindings {
			lines = append(lines, s.helpRow(b, keyW, descW))
		}
	}
	return lines
}

func (s *State) helpRow(b helpBinding, keyW, descW int) string {
	keyLine := ButtonStyle.Render(padRight(b.keys, keyW))
	if descW < 8 {
		descW = 8
	}
	return joinRow(keyLine, lipgloss.NewStyle().Render(tuiIndent), VerCurrentStyle.Render(truncatePlain(b.desc, descW)))
}

// helpOverlay drops blank spacing before clipping so the shortcuts that
// matter survive a short terminal; the footer is always pinned.
func (s *State) helpOverlay() []string {
	lines := s.helpLines()
	if budget := s.bodyHeight() - 2; len(lines) > budget {
		compact := make([]string, 0, len(lines))
		for _, line := range lines {
			if line != "" {
				compact = append(compact, line)
			}
		}
		lines = compact
	}
	return s.fitOverlay(lines, nil, s.renderHelpFooter())
}

func (s *State) renderHelpFooter() string {
	return renderDialogFooter("[Esc] close help")
}

func (s *State) renderFilter() string {
	prompt := "/ " + s.FilterInput + "_"
	return ConfirmStyle.Render(truncatePlain(prompt, s.contentWidth()-2))
}

// detailContentLines is the full, unpaginated detail body.
func (s *State) detailContentLines() []string {
	if s.DetailItem == nil {
		return nil
	}
	it := s.DetailItem
	lines := []string{
		ConfirmStyle.Render(" 📋 " + truncatePlain(it.Name, s.contentWidth()-6)),
		"",
	}

	cw := s.contentWidth() - 4
	rows := []struct{ label, value string }{
		{"Category", string(it.Category)},
		{"Status", it.Status.String()},
		{"Current", it.CurrentVer},
		{"Available", it.AvailableVer},
	}
	if it.Reclaimable != "" {
		rows = append(rows, struct{ label, value string }{"Reclaimable", it.Reclaimable})
	}
	if it.KeepPolicy != "" {
		rows = append(rows, struct{ label, value string }{"Policy", it.KeepPolicy})
	}
	if it.HoldReason != "" {
		rows = append(rows, struct{ label, value string }{"Held by", it.HoldReason})
	}
	if it.PackageID != "" {
		rows = append(rows, struct{ label, value string }{"Package ID", it.PackageID})
	}
	for _, r := range rows {
		if r.value == "" {
			continue
		}
		lines = append(lines, VerCurrentStyle.Render(truncatePlain(fmt.Sprintf("  %s: %s", r.label, r.value), cw)))
	}

	if it.Log != "" {
		lines = append(lines, "", VerCurrentStyle.Render("  Last output:"))
		for _, line := range strings.Split(it.Log, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			lines = append(lines, VerCurrentStyle.Render(truncatePlain("    "+line, cw)))
		}
	}
	return lines
}

// detailViewportHeight is the number of scrollable lines in the overlay.
func (s *State) detailViewportHeight() int {
	if h := s.bodyHeight() - 1; h > 0 {
		return h
	}
	return 1
}

// detailMaxScroll is the last valid scroll offset for the detail overlay.
func (s *State) detailMaxScroll() int {
	return maxInt(0, len(s.detailContentLines())-s.detailViewportHeight())
}

// detailLines returns the scrollable, already-windowed detail body.
// Read-only: scrolling is clamped by the key handlers.
func (s *State) detailLines() []string {
	windowed, _ := s.windowAt(s.detailContentLines(), s.detailViewportHeight(), s.DetailScroll)
	return windowed
}

// detailOverlay pins the scroll hint below the detail body.
func (s *State) detailOverlay() []string {
	return s.fitOverlay(s.detailLines(), nil, renderDialogFooter("[↑↓] scroll  [Enter/Esc] close"))
}
