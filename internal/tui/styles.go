package tui

import (
	"github.com/charmbracelet/lipgloss"
)

// Style definitions for the TUI.
var (
	// Colors
	ColorGreen  = lipgloss.Color("#00ff00")
	ColorRed    = lipgloss.Color("#ff0000")
	ColorYellow = lipgloss.Color("#ffff00")
	ColorCyan   = lipgloss.Color("#00ffff")
	ColorBlue   = lipgloss.Color("#0088ff")
	ColorOrange = lipgloss.Color("#ff8800")
	ColorGray   = lipgloss.Color("#888888")
	ColorWhite  = lipgloss.Color("#ffffff")

	// App styles
	// No MarginBottom — margins inside framed content can inflate measured width/height.
	TitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorCyan)

	// Tab styles — no MarginRight (margins break width math inside the frame)
	ActiveTabStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorWhite).
			Background(ColorBlue).
			Padding(0, 2)

	InactiveTabStyle = lipgloss.NewStyle().
				Foreground(ColorGray).
				Padding(0, 2)

	// Category header (no MarginTop — margins break JoinHorizontal alignment)
	CatLabelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorYellow)

	// Item states
	ItemOKStyle = lipgloss.NewStyle().
			Foreground(ColorGreen)

	ItemErrorStyle = lipgloss.NewStyle().
			Foreground(ColorRed).
			Bold(true)

	// Version formatting
	VerCurrentStyle = lipgloss.NewStyle().
			Foreground(ColorGray)

	VerArrowStyle = lipgloss.NewStyle().
			Foreground(ColorOrange)

	VerNewStyle = lipgloss.NewStyle().
			Foreground(ColorGreen).
			Bold(true)

	// Progress bars
	BarStyle = lipgloss.NewStyle().
			Height(1)

	// Footer / keybindings — no MarginTop (explicit newlines in view)
	FooterStyle = lipgloss.NewStyle().
			Foreground(ColorGray).
			Italic(true)

	// Spinner
	SpinnerStyle = lipgloss.NewStyle().
			Foreground(ColorCyan)

	// Log styles
	LogSuccessStyle = lipgloss.NewStyle().
			Foreground(ColorGreen)

	LogErrorStyle = lipgloss.NewStyle().
			Foreground(ColorRed)

	// Reclaimable amount style
	ReclaimStyle = lipgloss.NewStyle().
			Foreground(ColorOrange).
			Bold(true)

	// Selection indicator
	CheckboxStyle = lipgloss.NewStyle().
			Foreground(ColorCyan).
			Bold(true)

	// Button style
	ButtonStyle = lipgloss.NewStyle().
			Foreground(ColorWhite).
			Background(ColorBlue).
			Padding(0, 1).
			Bold(true)

	// Confirmation dialog. No margins: inside an exact-height frame every
	// margin line is a shift that can push the dialog footer off-screen.
	ConfirmStyle = lipgloss.NewStyle().
			Foreground(ColorYellow).
			Bold(true)
)
