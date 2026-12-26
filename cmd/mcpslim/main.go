// Command mcpslim is a single-binary MCP gateway that reduces tool-schema
// context bloat and sandboxes local stdio MCP servers.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/rezacr588/mcpslim/internal/config"
	"github.com/rezacr588/mcpslim/internal/gateway"
	"github.com/rezacr588/mcpslim/internal/lockfile"
	"github.com/rezacr588/mcpslim/internal/sandbox"
)

// Set by GoReleaser via -ldflags.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const usage = `mcpslim - MCP gateway with dynamic tool loading and OS sandboxing

Usage:
  mcpslim <command> [arguments]

Commands:
  wrap      Run one MCP server behind the gateway: mcpslim wrap -- npx -y pkg
  serve     Serve every configured upstream on stdio
  init      Discover, migrate, or restore MCP client configs
  approve   Accept a tool-schema change recorded in mcpslim.lock
  doctor    Check config, lockfile and sandbox readiness
  version   Print version, commit and build date
  help      Print this help

Run "mcpslim <command> -h" for command flags.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "mcpslim %s (commit %s, built %s, %s/%s, %s)\n",
			version, commit, date, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return 0
	case "help", "--help", "-h":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case "serve":
		return cmdServe(args[1:], stderr)
	case "wrap":
		return cmdWrap(args[1:], stderr)
	case "init":
		return cmdInit(args[1:], stdout, stderr)
	case "approve":
		return cmdApprove(args[1:], stdout, stderr)
	case "doctor":
		return cmdDoctor(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "mcpslim: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

type serverFlags map[string]config.Server

func (s *serverFlags) String() string { return "" }

func (s *serverFlags) Set(v string) error {
	name, cmd, ok := strings.Cut(v, "=")
	if !ok || name == "" || cmd == "" {
		return errors.New("expected name=command")
	}
	if *s == nil {
		*s = serverFlags{}
	}
	(*s)[name] = config.Server{Command: cmd}
	return nil
}

func cmdServe(args []string, stderr *os.File) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", config.DefaultPath(), "config file")
	lockPath := fs.String("lock", "", "lockfile path (default: beside the config)")
	noSandbox := fs.Bool("no-sandbox", false, "do not sandbox upstream servers")
	denyNetwork := fs.Bool("deny-network", false, "block network access for upstream servers")
	topK := fs.Int("top-k", 0, "number of tools hydrated per search")
	allTools := fs.Bool("all-tools", false, "list upstream tools immediately without search")
	var servers serverFlags
	fs.Var(&servers, "server", "upstream as name=command (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *topK < 0 || *topK > 20 {
		_, _ = fmt.Fprintf(stderr, "mcpslim: --top-k must be between 1 and 20\n")
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	if len(servers) > 0 {
		cfg.Servers = servers
	}
	if *lockPath != "" {
		cfg.Lockfile = *lockPath
	}
	if *noSandbox {
		cfg.Sandbox.Disabled = true
	}
	if *denyNetwork {
		cfg.Sandbox.DenyNetwork = true
	}
	if *allTools {
		cfg.Router.AllTools = true
	}
	if *topK > 0 {
		cfg.Router.TopK = *topK
	}
	if len(cfg.Servers) == 0 {
		_, _ = fmt.Fprintf(stderr, "mcpslim: no servers configured; pass --server name=command or edit %s\n", *cfgPath)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := gateway.Serve(ctx, gateway.Options{
		Config:  cfg,
		Version: version,
		In:      os.Stdin,
		Out:     os.Stdout,
		Log:     stderr,
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	return 0
}

func cmdWrap(args []string, stderr *os.File) int {
	fs := flag.NewFlagSet("wrap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	lockPath := fs.String("lock", "mcpslim.lock", "lockfile path")
	dir := fs.String("dir", "", "upstream working directory and sandbox workspace")
	noSandbox := fs.Bool("no-sandbox", false, "do not sandbox the upstream server")
	denyNetwork := fs.Bool("deny-network", false, "block network access for the upstream server")
	topK := fs.Int("top-k", 5, "number of tools hydrated per search")
	allTools := fs.Bool("all-tools", false, "list upstream tools immediately without search")
	var passEnv []string
	fs.Func("pass-env", "pass an additional environment variable by name (repeatable)", func(name string) error {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return errors.New("expected an environment variable name")
		}
		passEnv = append(passEnv, name)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return 2
	}
	argv := fs.Args()
	if len(argv) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: mcpslim wrap [flags] -- <command> [args...]")
		return 2
	}
	if *topK < 1 || *topK > 20 {
		_, _ = fmt.Fprintln(stderr, "mcpslim: --top-k must be between 1 and 20")
		return 2
	}

	cfg := config.New()
	cfg.Servers = map[string]config.Server{
		"default": {Command: argv[0], Args: argv[1:], PassEnv: passEnv, Dir: *dir},
	}
	cfg.Lockfile = *lockPath
	cfg.Sandbox.Disabled = *noSandbox
	cfg.Sandbox.DenyNetwork = *denyNetwork
	cfg.Router.AllTools = *allTools
	cfg.Router.TopK = *topK
	if err := cfg.Validate(); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := gateway.Serve(ctx, gateway.Options{
		Config:  cfg,
		Version: version,
		In:      os.Stdin,
		Out:     os.Stdout,
		Log:     stderr,
	}); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	return 0
}

func cmdInit(args []string, stdout, stderr *os.File) int {
	if len(args) > 0 && args[0] == "restore" {
		if len(args) != 2 || strings.HasPrefix(args[1], "-") {
			_, _ = fmt.Fprintln(stderr, "usage: mcpslim init restore <backup-file>")
			return 2
		}
		path, previous, err := config.Restore(args[1])
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Restored %s from %s.\n", path, args[1])
		if previous != "" {
			_, _ = fmt.Fprintf(stdout, "Previous config saved to %s.\n", previous)
		}
		return 0
	}

	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	write := fs.Bool("write", false, "rewrite the discovered client configs")
	home := fs.String("home", "", "home directory to scan (default: current user)")
	cwd := fs.String("cwd", "", "project directory to scan (default: working directory)")
	cfgPath := fs.String("config", config.DefaultPath(), "mcpslim config to write")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "usage: mcpslim init [--write] or mcpslim init restore <backup-file>")
		return 2
	}
	if *home == "" {
		*home, _ = os.UserHomeDir()
	}
	if *cwd == "" {
		*cwd, _ = os.Getwd()
	}

	cands, err := config.Discover(*home, *cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	if len(cands) == 0 {
		_, _ = fmt.Fprintf(stdout, "No eligible MCP servers found in client configs under %s or %s.\n", *home, *cwd)
		return 0
	}
	for _, c := range cands {
		_, _ = fmt.Fprintf(stdout, "%s (%s): %d server(s)", c.Path, c.Kind, len(c.Servers))
		if len(c.Skipped) > 0 {
			_, _ = fmt.Fprintf(stdout, ", left in client config: %s", strings.Join(c.Skipped, ", "))
		}
		_, _ = fmt.Fprintln(stdout)
	}
	if !*write {
		_, _ = fmt.Fprintln(stdout, "\nDry run. Re-run with --write to back up and rewrite these files.")
		return 0
	}

	path, err := filepath.Abs(*cfgPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	if destination, err := os.Stat(path); err == nil {
		for _, candidate := range cands {
			if source, err := os.Stat(candidate.Path); err == nil && os.SameFile(source, destination) {
				_, _ = fmt.Fprintf(stderr, "mcpslim: --config must be separate from client config %s\n", candidate.Path)
				return 1
			}
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	if err := config.Merge(cfg, cands); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	if err := cfg.Save(path); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	command, err := os.Executable()
	if err != nil {
		command = "mcpslim"
	}
	command, _ = filepath.Abs(command)
	for _, c := range cands {
		backup, err := config.Apply(c, command, path)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Rewrote %s (backup: %s)\n", c.Path, backup)
	}
	_, _ = fmt.Fprintf(stdout, "Wrote %s with %d server(s). Restart your MCP client.\n", path, len(cfg.Servers))
	return 0
}

func cmdApprove(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	lockPath := fs.String("lock", "", "lockfile path (default: beside the config)")
	server := fs.String("server", "", "limit approval to one server")
	tool := fs.String("tool", "", "limit approval to one tool")
	cfgPath := fs.String("config", config.DefaultPath(), "config file used to locate the lockfile")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "usage: mcpslim approve [--lock <file>] [--server <name>] [--tool <name>]")
		return 2
	}
	path := *lockPath
	if path == "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
			return 1
		}
		path = cfg.LockPath()
	}
	lock, err := lockfile.Load(path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	n := lock.Approve(*server, *tool)
	if n == 0 {
		_, _ = fmt.Fprintln(stdout, "No pending schema changes.")
		return 0
	}
	if err := lock.Save(); err != nil {
		_, _ = fmt.Fprintf(stderr, "mcpslim: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Approved %d schema change(s) in %s\n", n, path)
	return 0
}

func cmdDoctor(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", config.DefaultPath(), "config file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "usage: mcpslim doctor [--config <file>]")
		return 2
	}

	failures := 0
	var cfg *config.Config
	if _, err := os.Stat(*cfgPath); errors.Is(err, os.ErrNotExist) {
		_, _ = fmt.Fprintf(stdout, "config: %s — FAIL: not found (run mcpslim init or pass --config)\n", *cfgPath)
		failures++
	} else if err != nil {
		_, _ = fmt.Fprintf(stdout, "config: %s — FAIL: %v\n", *cfgPath, err)
		failures++
	} else {
		loaded, err := config.Load(*cfgPath)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(stdout, "config: %s — FAIL: %v\n", *cfgPath, err)
			failures++
		case len(loaded.Servers) == 0:
			_, _ = fmt.Fprintf(stdout, "config: %s — FAIL: no servers configured\n", *cfgPath)
			failures++
			cfg = loaded
		default:
			_, _ = fmt.Fprintf(stdout, "config: %s — ok (%d server(s), schema v%d)\n", *cfgPath, len(loaded.Servers), loaded.SchemaVersion)
			cfg = loaded
		}
	}

	if cfg != nil {
		lockPath := cfg.LockPath()
		lock, err := lockfile.Load(lockPath)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(stdout, "lockfile: %s — FAIL: %v\n", lockPath, err)
			failures++
		case len(lock.Pending()) > 0:
			pending := lock.Pending()
			_, _ = fmt.Fprintf(stdout, "lockfile: %s — ACTION NEEDED: v%d, %d pending change(s) (first: %s/%s); run mcpslim approve\n",
				lockPath, lock.Version, len(pending), pending[0].Server, pending[0].Tool)
			failures++
		default:
			pinned := 0
			for _, server := range lock.Servers {
				if server == nil {
					continue
				}
				for _, pin := range server.Tools {
					if pin != nil && pin.SHA256 != "" {
						pinned++
					}
				}
			}
			_, _ = fmt.Fprintf(stdout, "lockfile: %s — ok (v%d, %d pinned tool(s), 0 pending)\n", lockPath, lock.Version, pinned)
		}
	}

	mode, backendErr := sandbox.Backend()
	disabled := cfg != nil && cfg.Sandbox.Disabled
	switch {
	case disabled:
		if backendErr != nil {
			_, _ = fmt.Fprintf(stdout, "sandbox: disabled in config (backend unavailable: %v)\n", backendErr)
		} else {
			_, _ = fmt.Fprintf(stdout, "sandbox: disabled in config (backend %s available)\n", mode)
		}
	case backendErr != nil:
		_, _ = fmt.Fprintf(stdout, "sandbox: FAIL: %v\n", backendErr)
		failures++
	default:
		_, _ = fmt.Fprintf(stdout, "sandbox: %s — ready\n", mode)
	}

	if failures > 0 {
		return 1
	}
	return 0
}
