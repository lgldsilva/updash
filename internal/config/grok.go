package config

import (
	"os"
	"strings"
)

// GrokSessionsCleanEnabled gates ~/.grok/sessions in the ai-output cleanup.
// Sessions are conversation history, so the cleanup is an explicit opt-in
// (default off): set UPDASH_GROK_SESSIONS_CLEAN=1 (or true/on/yes).
func GrokSessionsCleanEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("UPDASH_GROK_SESSIONS_CLEAN"))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}
