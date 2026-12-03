package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

const (
	backupMarker    = ".mcpslim-backup-"
	backupTimestamp = "20060102T150405Z"
)

// Candidate is a client config file that contains stdio MCP servers.
type Candidate struct {
	Path    string
	Kind    string
	Servers map[string]Server
	Skipped []string
	raw     []byte
}

type clientServer struct {
	Server
	Type string `json:"type"`
	CWD  string `json:"cwd"`
}

// Discover finds MCP client configs under home and cwd.
func Discover(home, cwd string) ([]Candidate, error) {
	type target struct{ path, kind string }
	targets := []target{
		{filepath.Join(cwd, ".mcp.json"), "claude-project"},
		{filepath.Join(home, ".cursor", "mcp.json"), "cursor"},
		{filepath.Join(home, ".gemini", "settings.json"), "gemini"},
	}
	var out []Candidate
	for _, t := range targets {
		cand, err := readCandidate(t.path, t.kind)
		if err != nil {
			return nil, err
		}
		if cand != nil && len(cand.Servers) > 0 {
			out = append(out, *cand)
		}
	}
	return out, nil
}

func readCandidate(path, kind string) (*Candidate, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cand := &Candidate{Path: path, Kind: kind, Servers: map[string]Server{}, raw: raw}
	for name, entry := range doc.MCPServers {
		s, ok := importServer(entry)
		if !ok || isGateway(name, s.Args) {
			cand.Skipped = append(cand.Skipped, name)
			continue
		}
		cand.Servers[name] = s
	}
	sort.Strings(cand.Skipped)
	return cand, nil
}

// Keep entries with client-specific options or interpolation in the client.
// Moving them to the gateway would change how they start or are authorized.
func importServer(raw json.RawMessage) (Server, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Server{}, false
	}
	for key := range fields {
		switch key {
		case "command", "args", "env", "type", "cwd":
		default:
			return Server{}, false
		}
	}
	var s clientServer
	if err := json.Unmarshal(raw, &s); err != nil || s.Command == "" || (s.Type != "" && s.Type != "stdio") {
		return Server{}, false
	}
	values := append([]string{s.Command, s.CWD}, s.Args...)
	for _, value := range s.Env {
		values = append(values, value)
	}
	for _, value := range values {
		if strings.Contains(value, "${") || strings.Contains(value, "{env:") {
			return Server{}, false
		}
	}
	s.Dir = s.CWD
	return s.Server, true
}

func isGateway(name string, args []string) bool {
	return (name == "mcpslim" || strings.HasPrefix(name, "mcpslim-")) &&
		(len(args) == 3 || (len(args) == 4 && args[3] == "--all-tools")) &&
		args[0] == "serve" && args[1] == "--config"
}

// Apply rewrites one client config to route through mcpslim, keeping a backup.
// The command is normally the absolute path to the mcpslim binary.
func Apply(c Candidate, command, cfgPath string) (string, error) {
	raw, err := os.ReadFile(c.Path)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(raw, c.raw) {
		return "", fmt.Errorf("%s changed during discovery, run init again", c.Path)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("%s: %w", c.Path, err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(doc["mcpServers"], &entries); err != nil {
		return "", err
	}
	for name := range c.Servers {
		delete(entries, name)
	}
	name := "mcpslim"
	for index := 2; entries[name] != nil; index++ {
		if entry, ok := importServer(entries[name]); ok && isGateway(name, entry.Args) && entry.Args[2] == cfgPath {
			break
		}
		name = fmt.Sprintf("mcpslim-%d", index)
	}
	gateway, err := json.Marshal(Server{Command: command, Args: []string{"serve", "--config", cfgPath, "--all-tools"}})
	if err != nil {
		return "", err
	}
	entries[name] = gateway
	doc["mcpServers"], err = json.Marshal(entries)
	if err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return replaceWithBackup(c.Path, raw, append(out, '\n'))
}

// Restore replaces a client config with the exact bytes in a backup from init.
// If the config exists and differs, its current contents are backed up first.
func Restore(backup string) (path, previous string, err error) {
	base := filepath.Base(backup)
	index := strings.LastIndex(base, backupMarker)
	if index <= 0 {
		return "", "", errors.New("expected a client config backup created by mcpslim init")
	}
	stamp, _, _ := strings.Cut(base[index+len(backupMarker):], "-")
	if _, err := time.Parse(backupTimestamp, stamp); err != nil {
		return "", "", errors.New("expected a client config backup created by mcpslim init")
	}
	raw, err := os.ReadFile(backup)
	if err != nil {
		return "", "", err
	}
	path = filepath.Join(filepath.Dir(backup), base[:index])
	current, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, "", writeAtomic(path, raw, 0o600)
	}
	if err != nil || bytes.Equal(current, raw) {
		return path, "", err
	}
	previous, err = replaceWithBackup(path, current, raw)
	return path, previous, err
}

func replaceWithBackup(path string, previous, next []byte) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	pattern := filepath.Base(path) + backupMarker + time.Now().UTC().Format(backupTimestamp) + "-*"
	backup, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return "", err
	}
	_, writeErr := backup.Write(previous)
	closeErr := backup.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(backup.Name())
		return "", err
	}
	return backup.Name(), writeAtomic(path, next, info.Mode())
}

// Merge folds discovered servers into cfg without overwriting distinct
// upstreams that share a name in separate client configs.
func Merge(cfg *Config, candidates []Candidate) error {
	servers := make(map[string]Server, len(cfg.Servers))
	maps.Copy(servers, cfg.Servers)
	for _, c := range candidates {
		for name, server := range c.Servers {
			if existing, ok := servers[name]; ok && !reflect.DeepEqual(existing, server) {
				return fmt.Errorf("%s: server %q conflicts with another upstream in the shared config", c.Path, name)
			}
			servers[name] = server
		}
	}
	cfg.Servers = servers
	return nil
}
