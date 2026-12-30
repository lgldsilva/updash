package scanner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lgldsilva/updash/internal/model"
)

func foreignAgentPath(path string) bool {
	p := strings.ToLower(filepath.ToSlash(path))
	for _, part := range []string{"/.bun/", "/bun/install/global/", "/pnpm/", "/.pnpm/", "/.pnpm-global/", "/volta/", "/.volta/", "/node_modules/.bin/"} {
		if strings.Contains(p, part) {
			return true
		}
	}
	return false
}

func hasNodeModules(path string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/node_modules/")
}

// A launcher under a configured global home does not prove ownership.
// Only a different, known home is positive evidence of an inactive copy.
func launcherMethod(path string, foreign bool) model.AgentInstallMethod {
	dir, home := filepath.Dir(path), os.Getenv("PNPM_HOME")
	if filepath.IsAbs(home) {
		if sameDir(dir, home) || sameDir(dir, filepath.Join(home, "bin")) {
			return model.AgentInstallBatchOnly
		}
		if foreign && slices.ContainsFunc(PnpmGlobalDirs(), func(other string) bool { return sameDir(dir, other) }) {
			return model.AgentInstallOther
		}
	}
	if foreign || strings.EqualFold(filepath.Ext(path), ".cmd") {
		return model.AgentInstallBatchOnly
	}
	return model.AgentInstallOwnUpdater
}

// A package in a known global store can be selected with --item only
// when that store is active. A local .bin or project manifest rules out
// the batch fallback too. Other layouts need no manager-specific parser.
func nodeAgentMethod(path, pkg string) model.AgentInstallMethod {
	root, tail, _ := strings.Cut(filepath.ToSlash(path), "/node_modules/")
	if strings.HasPrefix(tail, ".bin/") {
		return model.AgentInstallOther
	}
	root = filepath.FromSlash(root)
	dir, err := filepath.EvalSymlinks(filepath.Join(root, "node_modules", pkg))
	if pkg != "" && err == nil && strings.HasPrefix(path, dir+string(filepath.Separator)) &&
		!hasNodeModules(path[len(dir):]) && confirmedPackage(dir, pkg) {
		if method := globalStoreMethod(root); method != model.AgentInstallBatchOnly {
			return method
		}
	}
	if _, err := os.Stat(filepath.Join(root, "package.json")); err == nil {
		return model.AgentInstallOther
	}
	return model.AgentInstallBatchOnly
}

func globalStoreMethod(root string) model.AgentInstallMethod {
	home, _ := os.UserHomeDir()
	bun := os.Getenv("BUN_INSTALL")
	if bun == "" {
		bun = joinIfSet(home, ".bun")
	}
	if filepath.IsAbs(bun) && sameDir(root, filepath.Join(bun, "install", "global")) {
		return model.AgentInstallBun
	}
	if strings.HasSuffix(filepath.ToSlash(root), "/.bun/install/global") {
		return model.AgentInstallOther
	}
	if _, err := strconv.ParseUint(filepath.Base(root), 10, 32); err == nil && filepath.Base(filepath.Dir(root)) == "global" {
		pnpm := activePnpmHome(home)
		if filepath.IsAbs(pnpm) && sameDir(filepath.Dir(root), filepath.Join(pnpm, "global")) {
			return model.AgentInstallPnpm
		}
		store := filepath.Dir(filepath.Dir(root))
		if filepath.Base(store) == "pnpm" || sameDir(store, filepath.Join(pnpm, "bin")) {
			return model.AgentInstallOther
		}
	}
	return model.AgentInstallBatchOnly
}

// PATH candidates can include other installations and their bin directories.
func activePnpmHome(home string) string {
	if dir := os.Getenv("PNPM_HOME"); dir != "" {
		return dir
	}
	if runtimeGOOS == "windows" {
		return joinIfSet(os.Getenv("LOCALAPPDATA"), "pnpm")
	}
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "pnpm")
	}
	if runtimeGOOS == "darwin" {
		return joinIfSet(home, "Library", "pnpm")
	}
	return joinIfSet(home, ".local", "share", "pnpm")
}

// ProbeAgentNpmDir checks the actual installation. A launcher outside the
// prefix may leave bin absent, in which case npm creates it under the prefix.
func ProbeAgentNpmDir(dir string) error {
	if filepath.Base(dir) == "bin" {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			dir = filepath.Dir(dir)
		}
	}
	return probeDirWrite(dir)
}

func agentNpmPrefix(path, pkg string) (string, string) {
	if pkg == "" {
		return "", ""
	}
	if runtimeGOOS == "windows" {
		return windowsNpmPrefix(path, pkg)
	}
	before, after, ok := strings.Cut(filepath.ToSlash(path), "/lib/node_modules/")
	if !ok || before == "" || !strings.HasPrefix(after, pkg+"/") || hasNodeModules(before+"/") || hasNodeModules(after) {
		return "", ""
	}
	prefix := filepath.FromSlash(before)
	if !confirmedPackage(filepath.Join(prefix, "lib", "node_modules", pkg), pkg) {
		return "", ""
	}
	return prefix, ""
}

func readAgentFile(dir, name string) []byte {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil
	}
	return data
}

func confirmedPackage(dir, pkg string) bool {
	raw := readAgentFile(dir, "package.json")
	var manifest struct{ Name string }
	return json.Unmarshal(raw, &manifest) == nil && manifest.Name == pkg
}

// A Windows npm shim is a command file, not a symlink. Require its actual
// relative package target, as well as the adjacent global package.
func windowsNpmPrefix(path, pkg string) (string, string) {
	if !strings.EqualFold(filepath.Ext(path), ".cmd") || hasNodeModules(path) {
		return "", ""
	}
	prefix := filepath.Dir(path)
	dir := filepath.Join(prefix, "node_modules", pkg)
	if !confirmedPackage(dir, pkg) {
		return "", ""
	}
	data := readAgentFile(prefix, filepath.Base(path))
	if len(data) == 0 {
		return "", ""
	}
	body := strings.ReplaceAll(string(data), "\\", "/")
	matches := npmShimCommand.FindAllStringSubmatch(body, -1)
	if len(matches) != 1 || strings.Count(body, "%*") != 1 {
		return "", ""
	}
	target, ok := strings.CutPrefix(matches[0][1], pkg+"/")
	if !ok || !filepath.IsLocal(target) || hasNodeModules("/"+target) {
		return "", ""
	}
	file := filepath.Join(dir, target)
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil || resolved != file || !strings.HasPrefix(file, dir+string(filepath.Separator)) {
		return "", ""
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	return prefix, resolved
}

// Match the command line emitted by npm's cmd-shim, including its
// endLocal trampoline. Quoted paths in comments are not launch targets.
var npmShimCommand = regexp.MustCompile(`(?im)^[ \t]*@?(?:endlocal & goto #_undefined_# 2>nul \|\| title %comspec% & )?"(?:%_prog%|%dp0%/node.exe|%~dp0/?node.exe)"[ \t]+"(?:%dp0%/|%~dp0/?)node_modules/([^"\r\n]+)"[ \t]+%\*[ \t]*\r?$`)
