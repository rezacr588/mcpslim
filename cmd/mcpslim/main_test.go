package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rezacr588/mcpslim/internal/lockfile"
	"github.com/rezacr588/mcpslim/internal/mcp"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	outFile, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	code := run(args, outFile, errFile)
	if err := outFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := errFile.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	errOut, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out), string(errOut)
}

func TestRunDispatchAndUsage(t *testing.T) {
	if code, _, stderr := runCLI(t); code != 2 || !strings.Contains(stderr, "Usage:") {
		t.Fatalf("no args: code=%d stderr=%q", code, stderr)
	}
	if code, stdout, _ := runCLI(t, "help"); code != 0 || !strings.Contains(stdout, "doctor") {
		t.Fatalf("help: code=%d stdout=%q", code, stdout)
	}
	if code, stdout, _ := runCLI(t, "version"); code != 0 || !strings.Contains(stdout, "mcpslim dev") {
		t.Fatalf("version: code=%d stdout=%q", code, stdout)
	}
	if code, _, stderr := runCLI(t, "bogus"); code != 2 || !strings.Contains(stderr, `unknown command "bogus"`) {
		t.Fatalf("unknown: code=%d stderr=%q", code, stderr)
	}
}

func TestServeCLIValidation(t *testing.T) {
	t.Run("no servers", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.json")
		code, _, stderr := runCLI(t, "serve", "--config", missing)
		if code != 1 || !strings.Contains(stderr, "no servers configured") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})
	t.Run("strict config rejection", func(t *testing.T) {
		cfg := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfg, []byte(`{"bogus":true,"servers":{"x":{"command":"true"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := runCLI(t, "serve", "--config", cfg)
		if code != 1 || !strings.Contains(stderr, "unknown field \"bogus\"") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})
	t.Run("bad flags", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.json")
		if code, _, stderr := runCLI(t, "serve", "--config", missing, "--server", "bad"); code != 2 || !strings.Contains(stderr, "expected name=command") {
			t.Fatalf("bad server flag: code=%d stderr=%q", code, stderr)
		}
		if code, _, stderr := runCLI(t, "serve", "--config", missing, "--top-k", "99"); code != 2 || !strings.Contains(stderr, "--top-k") {
			t.Fatalf("bad top-k: code=%d stderr=%q", code, stderr)
		}
		if code, _, _ := runCLI(t, "serve", "--nope"); code != 2 {
			t.Fatalf("unknown flag code=%d", code)
		}
	})
	t.Run("upstream initialize failure", func(t *testing.T) {
		dir := t.TempDir()
		cfg := filepath.Join(dir, "config.json")
		content := `{"schemaVersion":1,"servers":{"x":{"command":"/bin/true"}},"sandbox":{"disabled":true},"lockfile":"mcpslim.lock"}`
		if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := runCLI(t, "serve", "--config", cfg)
		if code != 1 || !strings.Contains(stderr, "server x") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
	})
}

func TestWrapCLIValidation(t *testing.T) {
	if code, _, stderr := runCLI(t, "wrap"); code != 2 || !strings.Contains(stderr, "usage: mcpslim wrap") {
		t.Fatalf("no command: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runCLI(t, "wrap", "--top-k", "0", "--", "/bin/true"); code != 2 || !strings.Contains(stderr, "--top-k") {
		t.Fatalf("bad top-k: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runCLI(t, "wrap", "--pass-env", "BAD=NAME", "--", "/bin/true"); code != 2 || !strings.Contains(stderr, "expected an environment variable name") {
		t.Fatalf("bad pass-env: code=%d stderr=%q", code, stderr)
	}
	lock := filepath.Join(t.TempDir(), "mcpslim.lock")
	code, _, stderr := runCLI(t, "wrap", "--no-sandbox", "--deny-network", "--lock", lock, "--", "/bin/true")
	if code != 1 || !strings.Contains(stderr, "network restriction requires an enabled sandbox") {
		t.Fatalf("deny-network without sandbox: code=%d stderr=%q", code, stderr)
	}
}

func writeDoctorConfig(t *testing.T, dir, extra string) string {
	t.Helper()
	cfg := filepath.Join(dir, "config.json")
	body := `{"schemaVersion":1,"servers":{"fixture":{"command":"/bin/true"}},"sandbox":{"disabled":true},"lockfile":"mcpslim.lock"` + extra + `}`
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDoctor(t *testing.T) {
	t.Run("missing config", func(t *testing.T) {
		code, stdout, _ := runCLI(t, "doctor", "--config", filepath.Join(t.TempDir(), "missing.json"))
		if code != 1 || !strings.Contains(stdout, "config:") || !strings.Contains(stdout, "FAIL: not found") {
			t.Fatalf("code=%d stdout=%q", code, stdout)
		}
	})
	t.Run("invalid config", func(t *testing.T) {
		cfg := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(cfg, []byte(`{"bogus":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, stdout, _ := runCLI(t, "doctor", "--config", cfg)
		if code != 1 || !strings.Contains(stdout, "FAIL:") || !strings.Contains(stdout, "unknown field") {
			t.Fatalf("code=%d stdout=%q", code, stdout)
		}
	})
	t.Run("healthy config with disabled sandbox", func(t *testing.T) {
		dir := t.TempDir()
		cfg := writeDoctorConfig(t, dir, "")
		code, stdout, _ := runCLI(t, "doctor", "--config", cfg)
		if code != 0 {
			t.Fatalf("code=%d stdout=%q", code, stdout)
		}
		for _, want := range []string{
			"config: " + cfg + " — ok (1 server(s), schema v1)",
			"lockfile: " + filepath.Join(dir, "mcpslim.lock") + " — ok (v2, 0 pinned tool(s), 0 pending)",
			"sandbox: disabled in config",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("doctor output missing %q:\n%s", want, stdout)
			}
		}
	})
	t.Run("pending lockfile fails", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "mcpslim.lock")
		lock, err := lockfile.Load(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		alpha := mcp.Tool{Name: "alpha", Description: "first tool", InputSchema: json.RawMessage(`{"type":"object"}`)}
		beta := mcp.Tool{Name: "beta", Description: "second tool", InputSchema: json.RawMessage(`{"type":"object"}`)}
		if _, _, err := lock.Check("srv", []mcp.Tool{alpha}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := lock.Check("srv", []mcp.Tool{alpha, beta}); err != nil {
			t.Fatal(err)
		}
		if err := lock.Save(); err != nil {
			t.Fatal(err)
		}
		cfg := writeDoctorConfig(t, dir, "")
		code, stdout, _ := runCLI(t, "doctor", "--config", cfg)
		if code != 1 || !strings.Contains(stdout, "ACTION NEEDED") || !strings.Contains(stdout, "srv/beta") {
			t.Fatalf("code=%d stdout=%q", code, stdout)
		}
	})
	t.Run("unsupported lockfile version", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "mcpslim.lock"), []byte(`{"version":9,"servers":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := writeDoctorConfig(t, dir, "")
		code, stdout, _ := runCLI(t, "doctor", "--config", cfg)
		if code != 1 || !strings.Contains(stdout, "lockfile:") || !strings.Contains(stdout, "unsupported format version 9") {
			t.Fatalf("code=%d stdout=%q", code, stdout)
		}
	})
	t.Run("bad arguments", func(t *testing.T) {
		if code, _, stderr := runCLI(t, "doctor", "extra"); code != 2 || !strings.Contains(stderr, "usage: mcpslim doctor") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if code, _, _ := runCLI(t, "doctor", "--nope"); code != 2 {
			t.Fatalf("unknown flag code=%d", code)
		}
	})
}

func TestApproveCommand(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "mcpslim.lock")
	lock, err := lockfile.Load(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	alpha := mcp.Tool{Name: "alpha", Description: "first tool", InputSchema: json.RawMessage(`{"type":"object"}`)}
	beta := mcp.Tool{Name: "beta", Description: "second tool", InputSchema: json.RawMessage(`{"type":"object"}`)}
	if _, _, err := lock.Check("srv", []mcp.Tool{alpha}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lock.Check("srv", []mcp.Tool{alpha, beta}); err != nil {
		t.Fatal(err)
	}
	if err := lock.Save(); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLI(t, "approve", "--lock", lockPath, "--server", "srv", "--tool", "beta")
	if code != 0 || !strings.Contains(stdout, "Approved 1 schema change(s)") {
		t.Fatalf("approve: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reloaded, err := lockfile.Load(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if pending := reloaded.Pending(); len(pending) != 0 {
		t.Fatalf("pending after approve = %+v", pending)
	}
	want, err := lockfile.Hash(beta)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Servers["srv"].Tools["beta"].SHA256; got != want {
		t.Fatalf("approved sha = %s, want %s", got, want)
	}
	code, stdout, _ = runCLI(t, "approve", "--lock", lockPath)
	if code != 0 || !strings.Contains(stdout, "No pending schema changes.") {
		t.Fatalf("second approve: code=%d stdout=%q", code, stdout)
	}
	if code, _, _ := runCLI(t, "approve", "--nope"); code != 2 {
		t.Fatalf("bad flag code=%d", code)
	}
}

func TestInitCLI(t *testing.T) {
	t.Run("dry run with no candidates", func(t *testing.T) {
		home, cwd := t.TempDir(), t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		code, stdout, stderr := runCLI(t, "init", "--home", home, "--cwd", cwd, "--config", cfgPath)
		if code != 0 || !strings.Contains(stdout, "No eligible MCP servers found") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
			t.Fatalf("dry run wrote config: %v", err)
		}
	})
	t.Run("bad arguments", func(t *testing.T) {
		if code, _, stderr := runCLI(t, "init", "extra"); code != 2 || !strings.Contains(stderr, "usage: mcpslim init") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if code, _, _ := runCLI(t, "init", "restore"); code != 2 {
			t.Fatalf("restore without path code=%d", code)
		}
		if code, _, _ := runCLI(t, "init", "restore", "--flag"); code != 2 {
			t.Fatalf("restore with flag code=%d", code)
		}
	})
	t.Run("write config and idempotent rerun", func(t *testing.T) {
		home, cwd := t.TempDir(), t.TempDir()
		cursorDir := filepath.Join(home, ".cursor")
		if err := os.MkdirAll(cursorDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cursorConfig := filepath.Join(cursorDir, "mcp.json")
		original := `{"mcpServers":{"fs":{"command":"echo","args":["hi"]}}}`
		if err := os.WriteFile(cursorConfig, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(home, ".config", "mcpslim", "config.json")
		code, stdout, stderr := runCLI(t, "init", "--home", home, "--cwd", cwd, "--config", cfgPath, "--write")
		if code != 0 || !strings.Contains(stdout, "Rewrote "+cursorConfig) {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		cfgRaw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			SchemaVersion int `json:"schemaVersion"`
			Servers       map[string]struct {
				Command string `json:"command"`
			} `json:"servers"`
		}
		if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.SchemaVersion != 1 || cfg.Servers["fs"].Command != "echo" {
			t.Fatalf("written config = %s", cfgRaw)
		}
		backups, err := filepath.Glob(filepath.Join(cursorDir, "mcp.json.mcpslim-backup-*"))
		if err != nil || len(backups) != 1 {
			t.Fatalf("backups = %v, err=%v", backups, err)
		}
		rewritten, err := os.ReadFile(cursorConfig)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rewritten), `"mcpslim"`) || strings.Contains(string(rewritten), `"fs"`) {
			t.Fatalf("rewritten cursor config = %s", rewritten)
		}
		code, stdout, _ = runCLI(t, "init", "--home", home, "--cwd", cwd, "--config", cfgPath)
		if code != 0 || !strings.Contains(stdout, "No eligible MCP servers found") {
			t.Fatalf("rerun: code=%d stdout=%q", code, stdout)
		}
	})
	t.Run("restore command", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "client.json")
		backup := filepath.Join(dir, "client.json.mcpslim-backup-20261226T000000Z-abc")
		if err := os.WriteFile(target, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(backup, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runCLI(t, "init", "restore", backup)
		if code != 0 || !strings.Contains(stdout, "Restored "+target) || !strings.Contains(stdout, "Previous config saved to") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		restored, err := os.ReadFile(target)
		if err != nil || string(restored) != "original" {
			t.Fatalf("restored content = %q, err=%v", restored, err)
		}
		invalid := filepath.Join(dir, "notabackup")
		if err := os.WriteFile(invalid, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr = runCLI(t, "init", "restore", invalid)
		if code != 1 || !strings.Contains(stderr, "expected a client config backup") {
			t.Fatalf("invalid backup: code=%d stderr=%q", code, stderr)
		}
	})
}
