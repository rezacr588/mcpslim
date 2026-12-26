package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Router.TopK != 5 {
		t.Errorf("topK = %d, want 5", cfg.Router.TopK)
	}
	if !cfg.Router.HydrateEnabled() {
		t.Error("hydration should default to on")
	}
	if cfg.Lockfile != "mcpslim.lock" {
		t.Errorf("lockfile = %q", cfg.Lockfile)
	}
	if cfg.SchemaVersion != LatestSchemaVersion {
		t.Errorf("schemaVersion = %d, want %d", cfg.SchemaVersion, LatestSchemaVersion)
	}
}

func TestConfigValidation(t *testing.T) {
	validServer := `"servers":{"fixture":{"command":"npx","args":["-y","pkg"]}}`
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown top-level field", `{"bogus":true,` + validServer + `}`, `unknown field "bogus"`},
		{"unknown nested field", `{"servers":{"fixture":{"command":"npx","nope":1}}}`, `unknown field "nope"`},
		{"negative topK", `{"router":{"topK":-1},` + validServer + `}`, "router.topK"},
		{"topK above maximum", `{"router":{"topK":21},` + validServer + `}`, "router.topK"},
		{"empty command", `{"servers":{"fixture":{"command":"  "}}}`, "servers.fixture: command must not be empty"},
		{"bad passEnv", `{"servers":{"fixture":{"command":"npx","passEnv":["BAD=NAME"]}}}`, "passEnv: invalid variable name"},
		{"empty env value key", `{"servers":{"fixture":{"command":"npx","env":{"":"value"}}}}`, "env: invalid variable name"},
		{"unsupported schemaVersion", `{"schemaVersion":2,` + validServer + `}`, "schemaVersion: unsupported version 2"},
		{"trailing data", `{` + validServer + `}{"extra":1}`, "trailing data"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v, want substring %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "config "+path) {
				t.Fatalf("error does not name config path: %v", err)
			}
		})
	}
}

func TestPathHelpers(t *testing.T) {
	if got := DefaultPath(); !strings.HasSuffix(got, filepath.Join("mcpslim", "config.json")) {
		t.Fatalf("DefaultPath = %q", got)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"servers":{"a":{"command":"x"}},"lockfile":"custom.lock"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dir() != dir {
		t.Fatalf("Dir = %q, want %q", cfg.Dir(), dir)
	}
	if got := cfg.LockPath(); got != filepath.Join(dir, "custom.lock") {
		t.Fatalf("LockPath = %q", got)
	}
	abs := filepath.Join(t.TempDir(), "abs.lock")
	cfg.Lockfile = abs
	if got := cfg.LockPath(); got != abs {
		t.Fatalf("absolute LockPath = %q", got)
	}
}

func TestValidationDirect(t *testing.T) {
	cfg := New()
	cfg.Lockfile = ""
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "lockfile") {
		t.Fatalf("empty lockfile error = %v", err)
	}
	cfg = New()
	cfg.Servers["ok"] = Server{Command: "x"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	cfg.Router.TopK = 21
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted router.topK above 20")
	}
}

func TestSaveRejectsInvalidConfig(t *testing.T) {
	cfg := New()
	cfg.Servers["bad"] = Server{Command: ""}
	if err := cfg.Save(filepath.Join(t.TempDir(), "cfg.json")); err == nil {
		t.Fatal("Save accepted a server without a command")
	}
}

func TestLoadExplicitHydrateFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"router":{"topK":3,"hydrate":false}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Router.TopK != 3 || cfg.Router.HydrateEnabled() {
		t.Fatalf("router = %+v", cfg.Router)
	}
}

func TestDiscoverAndApply(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	cursor := filepath.Join(home, ".cursor")
	if err := os.MkdirAll(cursor, 0o755); err != nil {
		t.Fatal(err)
	}
	cursorConfig := filepath.Join(cursor, "mcp.json")
	original := `{
	  "settings": {"marker": 9007199254740993},
	  "mcpServers": {
	    "filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "."]},
	    "remote": {"type": "http", "url": "https://example.invalid/mcp", "headers": {"X-Example": "value"}},
	    "disabled": {"command": "local-tool", "disabled": true}
	  }
	}`
	writeFile(t, cursorConfig, original)
	writeFile(t, filepath.Join(cwd, ".mcp.json"), `{
	  "mcpServers": {
	    "github": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-github"], "env": {"TOKEN": "x"}}
	  }
	}`)

	cands, err := Discover(home, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("candidates = %d, want 2", len(cands))
	}
	var cursorCand Candidate
	for _, c := range cands {
		if c.Kind == "cursor" {
			cursorCand = c
		}
	}
	if _, ok := cursorCand.Servers["filesystem"]; !ok {
		t.Fatalf("filesystem server missing: %+v", cursorCand.Servers)
	}
	if strings.Join(cursorCand.Skipped, ",") != "disabled,remote" {
		t.Fatalf("skipped = %v", cursorCand.Skipped)
	}

	cfgPath := filepath.Join(home, ".config", "mcpslim", "config.json")
	cfg := New()
	if err := Merge(cfg, cands); err != nil || len(cfg.Servers) != 2 {
		t.Fatalf("merged %d servers: %v", len(cfg.Servers), err)
	}
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	backup, err := Apply(cursorCand, "/usr/local/bin/mcpslim", cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{backup, cfgPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s has permissions %o", path, info.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(cursorCand.Path)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.MCPServers) != 3 || result.MCPServers["filesystem"] != nil ||
		!bytes.Contains(result.MCPServers["mcpslim"], []byte("/usr/local/bin/mcpslim")) ||
		!bytes.Contains(result.MCPServers["mcpslim"], []byte("--all-tools")) ||
		!bytes.Contains(result.MCPServers["remote"], []byte("https://example.invalid/mcp")) ||
		!bytes.Contains(result.MCPServers["remote"], []byte("X-Example")) ||
		!bytes.Contains(result.MCPServers["disabled"], []byte("true")) ||
		!bytes.Contains(raw, []byte("9007199254740993")) {
		t.Fatalf("rewritten config lost entries: %s", raw)
	}
	if again, err := Discover(home, t.TempDir()); err != nil || len(again) != 0 {
		t.Fatalf("repeat discovery would rewrap the gateway: %v, %v", again, err)
	}
	path, previous, err := Restore(backup)
	if err != nil || path != cursorConfig || previous == backup {
		t.Fatalf("restore = %q, %q, %v", path, previous, err)
	}
	restored, err := os.ReadFile(cursorConfig)
	if err != nil || string(restored) != original {
		t.Fatalf("restored config differs from the original: %v", err)
	}
	prior, err := os.ReadFile(previous)
	if err != nil || !bytes.Equal(prior, raw) {
		t.Fatalf("restore did not retain the intervening config: %v", err)
	}
}

func TestMergeRejectsConflictingServers(t *testing.T) {
	cfg := New()
	cfg.Servers["existing"] = Server{Command: "original"}
	candidate := Candidate{Path: "client.json", Servers: map[string]Server{
		"new":      {Command: "new"},
		"existing": {Command: "different"},
	}}
	if err := Merge(cfg, []Candidate{candidate}); err == nil {
		t.Fatal("merge accepted a conflicting upstream")
	}
	if len(cfg.Servers) != 1 || cfg.Servers["existing"].Command != "original" {
		t.Fatalf("failed merge changed the config: %+v", cfg.Servers)
	}
}
