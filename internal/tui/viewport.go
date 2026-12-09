package tui

import (
	"fmt"
	"strings"
)

// The frame is painted as:
//
//	╭─────────╮  top border
//	│         │  inner padding row
//	│ content │  body (exactly bodyHeight lines)
//	│         │  inner padding row
//	╰─────────╯  bottom border
//
// Every content producer must fit in bodyHeight lines; the viewport helpers
// below enforce that. Without them a scan that finds 30 sources painted a
// 100+ line frame and the terminal scrolled the title and the bottom border
// out of view — the "TUI explodes on open" bug.
const (
	frameChrome       = 4 // top border + inner pad + inner pad + bottom border
	frameBordersOnly  = 2 // borders without the inner pad rows (tiny terminals)
	defaultTermHeight = 30
)

// termHeight is the usable terminal height, with a sane fallback for the
// first render before Bubble Tea delivers tea.WindowSizeMsg.
func (s *State) termHeight() int {
	if s.Height <= 0 {
		return defaultTermHeight
	}
	return s.Height
}

// chromeHeight is how many painted lines are not body content. A very short
// terminal drops the inner padding rows before it gives up body lines.
func (s *State) chromeHeight() int {
	if s.termHeight() >= frameChrome+1 {
		return frameChrome
	}
	return frameBordersOnly
}

// bodyHeight is how many lines fit inside the frame.
func (s *State) bodyHeight() int {
	h := s.termHeight() - s.chromeHeight()
	if h < 1 {
		return 1
	}
	return h
}

// row is one painted line of a scrollable region. cursor marks the row the
// selection is on so the viewport can keep it visible.
type row struct {
	text   string
	cursor bool
}

func rowTexts(rows []row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.text
	}
	return out
}

func rowsString(rows []row) string {
	return strings.Join(rowTexts(rows), tuiNewline)
}

func cursorIndex(rows []row) int {
	for i := range rows {
		if rows[i].cursor {
			return i
		}
	}
	return -1
}

// windowRows returns at most height lines, scrolled so the cursor row stays
// visible. When content is cut, a "… N more" marker replaces the outermost
// visible line — never the cursor row.
func (s *State) windowRows(rows []row, height int) []string {
	if height <= 0 {
		return nil
	}
	if len(rows) <= height {
		return rowTexts(rows)
	}

	cur := cursorIndex(rows)
	top := 0
	if cur >= 0 {
		top = cur - height/2
	}
	top = clampInt(top, 0, len(rows)-height)

	lines := make([]string, 0, height)
	for i := top; i < top+height; i++ {
		lines = append(lines, rows[i].text)
	}

	// Replace an outer line with the scroll marker unless the cursor sits
	// there — losing the cursor indicator would be worse than losing the hint.
	if top > 0 && cur != top {
		lines[0] = s.scrollMarker(fmt.Sprintf("↑ %d more", top))
	}
	if below := len(rows) - (top + height); below > 0 && cur != top+height-1 {
		lines[len(lines)-1] = s.scrollMarker(fmt.Sprintf("↓ %d more", below))
	}
	return lines
}

// windowAt returns height lines starting at top (free scroll, no cursor).
// It reports the clamped top so key handlers can store the same value.
func (s *State) windowAt(lines []string, height, top int) ([]string, int) {
	if height <= 0 {
		return nil, 0
	}
	if len(lines) <= height {
		return lines, 0
	}
	top = clampInt(top, 0, len(lines)-height)
	out := make([]string, 0, height)
	for i := top; i < top+height; i++ {
		out = append(out, lines[i])
	}
	if top > 0 {
		out[0] = s.scrollMarker(fmt.Sprintf("↑ %d more", top))
	}
	if below := len(lines) - (top + height); below > 0 {
		out[len(out)-1] = s.scrollMarker(fmt.Sprintf("↓ %d more", below))
	}
	return out, top
}

func (s *State) scrollMarker(text string) string {
	return VerCurrentStyle.Render(truncatePlain(" "+text, s.contentWidth()))
}
