package retention

import (
	"context"
	"path/filepath"
	"strings"
)

// gitCache holds what one CollectProjectBuildReport run learned about git
// repositories, keyed by the nearest ancestor that holds a .git entry. A
// repository costs at most three git calls (toplevel, tracked listing,
// untracked listing) however many build dirs it contains. It lives on the
// collector, never in a global, so separate runs share no answers.
type gitCache struct {
	repos map[string]*repoGit
}

// repoGit is one repository's probe. reason is set when the repository cannot
// be trusted at all; listReason when its listings failed. Either one keeps
// every candidate beneath the repository.
type repoGit struct {
	toplevel   string
	reason     string
	listed     bool
	listReason string
	tracked    map[string]bool // lowercased paths plus their ancestor dirs
	untracked  map[string]bool // untracked, not ignored; same shape
}

func newGitCache() *gitCache {
	return &gitCache{repos: make(map[string]*repoGit)}
}

// gitRepoPreserveReason applies the git rules to a build dir whose nearest .git
// ancestor is key: toplevel, then nested .git (per candidate), then the cached
// listings. An empty result means nothing under the build dir is in git.
func gitRepoPreserveReason(ctx context.Context, g *gitCache, root, key, path string) string {
	repo := g.repo(ctx, root, key)
	if repo.reason != "" {
		return repo.reason
	}
	if hasNestedGit(path) {
		return "nested .git inside build dir"
	}
	repo.loadListings(ctx)
	if repo.listReason != "" {
		return repo.listReason
	}
	rel, ok := repoRel(repo.toplevel, path)
	if !ok {
		return "cannot map build dir to git toplevel"
	}
	if repo.tracked[rel] {
		return "contains tracked files"
	}
	if repo.untracked[rel] {
		return "contains untracked files not ignored by git"
	}
	return ""
}

// repo returns the probe for key, running the toplevel check on first use.
func (g *gitCache) repo(ctx context.Context, root, key string) *repoGit {
	if r, ok := g.repos[key]; ok {
		return r
	}
	r := &repoGit{}
	g.repos[key] = r
	r.probeToplevel(ctx, root, key)
	return r
}

// probeToplevel resolves the repository toplevel. It must sit under root; a
// toplevel elsewhere, or one that cannot be verified, lists nothing.
func (r *repoGit) probeToplevel(ctx context.Context, root, dir string) {
	top, err := GitCommand(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		r.reason = "git repository could not be verified: " + err.Error()
		return
	}
	toplevel, err := canonicalRoot(strings.TrimSpace(string(top)))
	if err != nil {
		r.reason = "git repository could not be verified: " + err.Error()
		return
	}
	if !within(toplevel, root) {
		r.reason = "repository toplevel is outside projects root"
		return
	}
	r.toplevel = toplevel
}

// loadListings runs the two repository-wide listings once, from the toplevel.
func (r *repoGit) loadListings(ctx context.Context) {
	if r.listed {
		return
	}
	r.listed = true
	cached, err := GitCommand(ctx, r.toplevel, "ls-files", "-z", "--cached")
	if err != nil {
		r.listReason = "git listing failed: " + err.Error()
		return
	}
	others, err := GitCommand(ctx, r.toplevel, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		r.listReason = "git listing failed: " + err.Error()
		return
	}
	r.tracked = pathSet(cached)
	r.untracked = pathSet(others)
}

// pathSet turns a NUL-separated ls-files output into a set holding every path
// and each of its ancestor directories, lowercased. A build dir is then in git
// exactly when its relative path is in the set. Case folding can only match
// more paths, which keeps more dirs, never fewer.
func pathSet(out []byte) map[string]bool {
	set := make(map[string]bool)
	for _, entry := range strings.Split(string(out), "\x00") {
		if entry == "" {
			continue
		}
		p := strings.ToLower(entry)
		for p != "" {
			set[p] = true
			i := strings.LastIndexByte(p, '/')
			if i < 0 {
				break
			}
			p = p[:i]
		}
	}
	return set
}

// repoRel is path relative to the toplevel in slash form, lowercased. It fails
// for the toplevel itself and for anything that escapes it.
func repoRel(toplevel, path string) (string, bool) {
	rel, err := filepath.Rel(toplevel, path)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return strings.ToLower(rel), true
}
