package config

import "testing"

// TestGrokSessionsCleanEnabled is the D6 regression: ~/.grok/sessions is
// conversation history and must never be a default cleanup target.
func TestGrokSessionsCleanEnabled(t *testing.T) {
	cases := map[string]bool{
		"":      false,
		"0":     false,
		"false": false,
		"off":   false,
		"1":     true,
		"true":  true,
		"TRUE":  true,
		"on":    true,
		"yes":   true,
		" 1 ":   true,
	}
	for env, want := range cases {
		t.Run("env="+env, func(t *testing.T) {
			t.Setenv("UPDASH_GROK_SESSIONS_CLEAN", env)
			if got := GrokSessionsCleanEnabled(); got != want {
				t.Fatalf("GrokSessionsCleanEnabled(%q)=%v want %v", env, got, want)
			}
		})
	}
}
