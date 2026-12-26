// Package sandbox builds least-privilege OS wrappers for upstream MCP
// servers: Seatbelt on macOS, bubblewrap on Linux.
package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Policy describes what an upstream server may touch.
type Policy struct {
	Enabled     bool
	Workspace   string
	DenyNetwork bool
	Home        string
}

// DefaultDenyPaths are credential locations no MCP server needs.
func DefaultDenyPaths(home string) []string {
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, ".config", "gcloud"),
	}
}

// Backend reports which OS sandbox backend is available on this host
// ("seatbelt" or "bubblewrap"), or an error explaining why sandboxing cannot
// run here.
func Backend() (string, error) {
	mode, _, err := lookupBackend()
	return mode, err
}

func lookupBackend() (mode, exe string, err error) {
	switch runtime.GOOS {
	case "darwin":
		exe = "/usr/bin/sandbox-exec"
		if _, err := os.Stat(exe); err != nil {
			return "", "", fmt.Errorf("sandbox requires Seatbelt executable %s: %w", exe, err)
		}
		return "seatbelt", exe, nil
	case "linux":
		exe, err := exec.LookPath("bwrap")
		if err != nil {
			return "", "", fmt.Errorf("sandbox on Linux requires bubblewrap (bwrap) on PATH: %w", err)
		}
		return "bubblewrap", exe, nil
	default:
		return "", "", fmt.Errorf("sandboxing is unavailable on %s", runtime.GOOS)
	}
}

// Wrap returns the command and its isolation mode. When isolation is enabled,
// a missing backend is a startup error.
func Wrap(argv []string, p Policy) ([]string, string, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, "", errors.New("no upstream command")
	}
	if !p.Enabled {
		if p.DenyNetwork {
			return nil, "", errors.New("network restriction requires an enabled sandbox")
		}
		return argv, "disabled", nil
	}
	workspace, err := filepath.Abs(p.Workspace)
	if err != nil {
		return nil, "", fmt.Errorf("resolve sandbox workspace: %w", err)
	}
	p.Workspace = resolve(workspace)
	if p.Home == "" {
		p.Home, err = os.UserHomeDir()
		if err != nil {
			return nil, "", fmt.Errorf("resolve home directory for sandbox: %w", err)
		}
	}
	mode, exe, err := lookupBackend()
	if err != nil {
		return nil, "", err
	}
	switch mode {
	case "seatbelt":
		out := []string{exe, "-p", Profile(p)}
		return append(out, argv...), "seatbelt", nil
	case "bubblewrap":
		out, err := bubblewrap(exe, argv, p)
		return out, "bubblewrap", err
	default:
		return nil, "", fmt.Errorf("sandboxing is unavailable on %s", runtime.GOOS)
	}
}

func bubblewrap(exe string, argv []string, p Policy) ([]string, error) {
	out := []string{exe,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", p.Workspace, p.Workspace,
	}
	entries, err := os.ReadDir(p.Workspace)
	if err != nil {
		return nil, fmt.Errorf("read sandbox workspace: %w", err)
	}
	paths := DefaultDenyPaths(resolve(p.Home))
	for _, entry := range entries {
		name := entry.Name()
		if name == ".env" || strings.HasPrefix(name, ".env.") {
			paths = append(paths, filepath.Join(p.Workspace, name))
		}
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect sandbox deny path %s: %w", path, err)
		}
		path = resolve(path)
		if info.IsDir() {
			out = append(out, "--tmpfs", path)
		} else {
			out = append(out, "--ro-bind", "/dev/null", path)
		}
	}
	if p.DenyNetwork {
		out = append(out, "--unshare-net")
	}
	return append(append(out, "--"), argv...), nil
}

// Profile renders a Seatbelt profile. The default policy is permissive except
// for credential paths, workspace .env files and, optionally, the network.
func Profile(p Policy) string {
	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(allow default)\n")
	for _, path := range DefaultDenyPaths(resolve(p.Home)) {
		if path == "" {
			continue
		}
		b.WriteString("(deny file-read* file-write* (subpath ")
		b.WriteString(quote(path))
		b.WriteString("))\n")
	}
	if p.Workspace != "" {
		b.WriteString("(deny file-read* (regex ")
		b.WriteString(quote(`^` + regexEscape(resolve(p.Workspace)+string(os.PathSeparator)) + `\.env(\..*)?$`))
		b.WriteString("))\n")
	}
	if p.DenyNetwork {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}

// resolve expands symlinks because Seatbelt matches the resolved path. On
// macOS /tmp and /var are symlinks, so an unresolved deny silently does nothing.
func resolve(path string) string {
	if path == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func regexEscape(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`.`, `\.`,
		`+`, `\+`,
		`?`, `\?`,
		`(`, `\(`,
		`)`, `\)`,
		`[`, `\[`,
		`]`, `\]`,
		`{`, `\{`,
		`}`, `\}`,
		`^`, `\^`,
		`$`, `\$`,
		`|`, `\|`,
	)
	return replacer.Replace(s)
}
