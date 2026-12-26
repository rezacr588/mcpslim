// Package config loads mcpslim's server configuration and rewrites the MCP
// client configs it discovers.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LatestSchemaVersion is the config schema version written and accepted.
const LatestSchemaVersion = 1

// Config is the mcpslim configuration document.
type Config struct {
	SchemaVersion int               `json:"schemaVersion,omitempty"`
	Servers       map[string]Server `json:"servers"`
	Router        Router            `json:"router"`
	Sandbox       Sandbox           `json:"sandbox"`
	Lockfile      string            `json:"lockfile,omitempty"`
	dir           string
}

// Server is one upstream MCP server.
type Server struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	PassEnv []string          `json:"passEnv,omitempty"`
	Dir     string            `json:"dir,omitempty"`
}

// Router tunes dynamic tool loading.
type Router struct {
	TopK     int   `json:"topK"`
	Hydrate  *bool `json:"hydrate,omitempty"`
	AllTools bool  `json:"allTools,omitempty"`
}

// HydrateEnabled reports whether matched tools are exposed after a search.
func (r Router) HydrateEnabled() bool { return r.Hydrate == nil || *r.Hydrate }

// Sandbox tunes process isolation.
type Sandbox struct {
	Disabled    bool `json:"disabled"`
	DenyNetwork bool `json:"denyNetwork"`
}

// DefaultPath is ~/.config/mcpslim/config.json (or the OS equivalent).
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "mcpslim", "config.json")
}

// New returns a config with defaults applied, rooted at the working directory.
func New() *Config {
	c := &Config{}
	c.applyDefaults(".")
	return c
}

// Load reads path, applying defaults and strict validation. Unknown fields,
// unsupported schema versions and invalid values are errors. A missing file
// yields an empty default config.
func Load(path string) (*Config, error) {
	cfg := &Config{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg.applyDefaults(filepath.Dir(path))
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := decodeConfig(raw, cfg); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	cfg.applyDefaults(filepath.Dir(path))
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func decodeConfig(raw []byte, cfg *Config) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing data after JSON object")
		}
		return fmt.Errorf("trailing data: %w", err)
	}
	return nil
}

// Validate checks schema version, router settings and every server entry.
func (c *Config) Validate() error {
	if c.SchemaVersion == 0 {
		c.SchemaVersion = LatestSchemaVersion
	}
	if c.SchemaVersion != LatestSchemaVersion {
		return fmt.Errorf("schemaVersion: unsupported version %d (supported: %d)", c.SchemaVersion, LatestSchemaVersion)
	}
	if c.Router.TopK < 1 || c.Router.TopK > 20 {
		return fmt.Errorf("router.topK: must be between 1 and 20, got %d", c.Router.TopK)
	}
	if strings.TrimSpace(c.Lockfile) == "" {
		return errors.New("lockfile: must not be empty")
	}
	for _, name := range c.ServerNames() {
		if strings.TrimSpace(name) == "" {
			return errors.New("servers: server name must not be empty")
		}
		if err := c.Servers[name].validate(); err != nil {
			return fmt.Errorf("servers.%s: %w", name, err)
		}
	}
	return nil
}

func (s Server) validate() error {
	if strings.TrimSpace(s.Command) == "" {
		return errors.New("command must not be empty")
	}
	for _, name := range s.PassEnv {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return fmt.Errorf("passEnv: invalid variable name %q", name)
		}
	}
	keys := make([]string, 0, len(s.Env))
	for key := range s.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return fmt.Errorf("env: invalid variable name %q", key)
		}
		if strings.ContainsRune(s.Env[key], '\x00') {
			return fmt.Errorf("env.%s: value contains NUL", key)
		}
	}
	return nil
}

// Save writes the config atomically after validating it.
func (c *Config) Save(path string) error {
	if c.SchemaVersion == 0 {
		c.SchemaVersion = LatestSchemaVersion
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(raw, '\n'), 0o600)
}

func writeAtomic(path string, raw []byte, mode os.FileMode) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcpslim-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Chmod(mode.Perm()); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LockPath resolves the lockfile relative to the config directory.
func (c *Config) LockPath() string {
	if filepath.IsAbs(c.Lockfile) {
		return c.Lockfile
	}
	return filepath.Join(c.dir, c.Lockfile)
}

// Dir is the directory the config was loaded from.
func (c *Config) Dir() string { return c.dir }

// ServerNames returns the configured server names, sorted.
func (c *Config) ServerNames() []string {
	names := make([]string, 0, len(c.Servers))
	for name := range c.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) applyDefaults(dir string) {
	if c.SchemaVersion == 0 {
		c.SchemaVersion = LatestSchemaVersion
	}
	if c.Servers == nil {
		c.Servers = map[string]Server{}
	}
	if c.Router.TopK == 0 {
		c.Router.TopK = 5
	}
	if c.Lockfile == "" {
		c.Lockfile = "mcpslim.lock"
	}
	if dir == "" {
		dir = "."
	}
	c.dir = dir
}
