package cleaner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeReplyEnv names a JSON file that scripts what the fake commands print, per
// argv prefix. The longest matching key wins. Probes need it because the same
// binary answers differently on the listing and on the simulation.
const fakeReplyEnv = "UPDASH_CLEANER_FAKE_REPLIES"

type fakeReply struct {
	Out  string `json:"out"`
	Exit int    `json:"exit"`
}

// fakeReplyFor returns the scripted reply whose key is the longest prefix of argv.
func fakeReplyFor(argv []string) (fakeReply, bool) {
	path := os.Getenv(fakeReplyEnv)
	if path == "" {
		return fakeReply{}, false
	}
	raw, err := os.ReadFile(path) //nolint:gosec // test-owned fixture path
	if err != nil {
		return fakeReply{}, false
	}
	var replies map[string]fakeReply
	if json.Unmarshal(raw, &replies) != nil {
		return fakeReply{}, false
	}
	joined := strings.Join(argv, " ")
	best := ""
	var found fakeReply
	matched := false
	for key, reply := range replies {
		if strings.HasPrefix(joined, key) && len(key) > len(best) {
			best, found, matched = key, reply, true
		}
	}
	return found, matched
}

// setFakeReplies scripts the fake exec for the current test only.
func setFakeReplies(t *testing.T, replies map[string]fakeReply) {
	t.Helper()
	raw, err := json.Marshal(replies)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "replies.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeReplyEnv, path)
}
