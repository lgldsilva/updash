package scanner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// AgentNpmDirWritable checks the actual installation. A launcher outside the
// prefix may leave bin absent, in which case npm creates it under the prefix.
func AgentNpmDirWritable(dir string) bool {
	if filepath.Base(dir) == "bin" {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			dir = filepath.Dir(dir)
		}
	}
	return dirWritable(dir)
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
