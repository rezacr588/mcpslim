// Package lockfile pins MCP tool definitions by canonical hash so an upstream
// server cannot silently change a tool's description, schema or metadata.
package lockfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/rezacr588/mcpslim/internal/mcp"
)

// Version is the lockfile format version. Version 2 pins the complete tool
// definition, including title, annotations, outputSchema and _meta.
const Version = 2

// Lock is the on-disk mcpslim.lock document.
type Lock struct {
	Version int                `json:"version"`
	Servers map[string]*Server `json:"servers"`

	path      string
	migrated  bool
	needsSave bool
	pruned    map[string]map[string]bool
}

// Server pins the tools of one upstream server.
type Server struct {
	Tools map[string]*Pin `json:"tools"`
}

// Pin holds the approved hash and, when drift was seen, the pending hash.
// A new tool awaiting review has an empty SHA256 and a Pending hash.
type Pin struct {
	SHA256     string `json:"sha256"`
	Pending    string `json:"pending,omitempty"`
	ApprovedAt string `json:"approved_at,omitempty"`
}

// Drift describes a tool that changed or appeared since it was pinned.
type Drift struct {
	Server string
	Tool   string
}

// Load reads a lockfile, returning an empty lock when the file is absent.
// Version 1 lockfiles are read, backed up to <path>.v1 and upgraded in memory.
func Load(path string) (*Lock, error) {
	l := &Lock{Version: Version, Servers: map[string]*Server{}, path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, fmt.Errorf("lockfile %s: %w", path, err)
	}
	switch header.Version {
	case Version:
		if err := decode(raw, path, l); err != nil {
			return nil, err
		}
		return l, nil
	case 1:
		if err := backupV1(path, raw); err != nil {
			return nil, err
		}
		if err := decode(raw, path, l); err != nil {
			return nil, err
		}
		l.Version = Version
		l.migrated = true
		l.needsSave = true
		return l, nil
	default:
		return nil, fmt.Errorf("lockfile %s: unsupported format version %d (this binary supports up to %d)", path, header.Version, Version)
	}
}

func decode(raw []byte, path string, dst *Lock) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("lockfile %s: %w", path, err)
	}
	dst.path = path
	if dst.Servers == nil {
		dst.Servers = map[string]*Server{}
	}
	for _, s := range dst.Servers {
		if s == nil {
			continue
		}
		if s.Tools == nil {
			s.Tools = map[string]*Pin{}
		}
	}
	return nil
}

func backupV1(path string, raw []byte) error {
	backup := path + ".v1"
	f, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup v1 lockfile: %w", err)
	}
	_, werr := f.Write(raw)
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(backup)
		return fmt.Errorf("backup v1 lockfile: %w", err)
	}
	return nil
}

// NeedsSave reports whether Load/Check recorded changes not yet written.
func (l *Lock) NeedsSave() bool { return l.needsSave || l.migrated }

// Save writes the lockfile atomically while holding an exclusive file lock,
// merging pins written by other concurrent mcpslim processes. Pins for tools
// removed by this session are deleted; concurrent approvals are preserved.
func (l *Lock) Save() error {
	if l.path == "" {
		return errors.New("lockfile: no path")
	}
	dir := filepath.Dir(l.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	guard, err := acquireGuard(filepath.Join(dir, "."+filepath.Base(l.path)+".flock"))
	if err != nil {
		return err
	}
	defer releaseGuard(guard)

	disk := &Lock{Version: Version, Servers: map[string]*Server{}}
	raw, err := os.ReadFile(l.path)
	switch {
	case err == nil:
		var header struct {
			Version int `json:"version"`
		}
		if err := json.Unmarshal(raw, &header); err != nil {
			return fmt.Errorf("lockfile %s: %w", l.path, err)
		}
		if header.Version != Version && header.Version != 1 {
			return fmt.Errorf("lockfile %s: unsupported format version %d (this binary supports up to %d)", l.path, header.Version, Version)
		}
		if err := decode(raw, l.path, disk); err != nil {
			return err
		}
	case errors.Is(err, os.ErrNotExist):
		// first write
	default:
		return err
	}

	merged := mergeServers(disk.Servers, l)
	doc := Lock{Version: Version, Servers: merged}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(l.path, append(out, '\n')); err != nil {
		return err
	}
	l.Version = Version
	l.Servers = merged
	l.migrated = false
	l.needsSave = false
	l.pruned = nil
	return nil
}

func writeAtomic(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcpslim-lock-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func acquireGuard(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func releaseGuard(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// Check compares the upstream tools of server with the pins and records drift.
// The first run for a server pins its tools as a baseline; later new tools and
// changed definitions become pending and are reported as drift. Removed tools
// are pruned. It returns the drifted tools and whether the lock changed.
func (l *Lock) Check(server string, tools []mcp.Tool) ([]Drift, bool, error) {
	s, existed := l.Servers[server]
	if !existed || s == nil {
		s = &Server{Tools: map[string]*Pin{}}
		l.Servers[server] = s
	}
	if s.Tools == nil {
		s.Tools = map[string]*Pin{}
	}

	var drift []Drift
	changed := false
	current := make(map[string]bool, len(tools))
	now := time.Now().UTC().Format(time.RFC3339)

	for _, tool := range tools {
		current[tool.Name] = true
		hash, err := Hash(tool)
		if err != nil {
			return nil, false, fmt.Errorf("%s/%s: %w", server, tool.Name, err)
		}
		pin := s.Tools[tool.Name]
		if pin == nil {
			if !existed {
				// First sight of this server: trust-on-first-use baseline.
				s.Tools[tool.Name] = &Pin{SHA256: hash, ApprovedAt: now}
				changed = true
				continue
			}
			// The server was already pinned; a new tool needs review.
			s.Tools[tool.Name] = &Pin{Pending: hash}
			changed = true
			drift = append(drift, Drift{Server: server, Tool: tool.Name})
			continue
		}

		if l.migrated {
			if legacy, err := legacyHash(tool); err == nil {
				if pin.SHA256 != "" && pin.SHA256 != hash && pin.SHA256 == legacy {
					pin.SHA256 = hash
					changed = true
				}
				if pin.Pending != "" && pin.Pending != hash && pin.Pending == legacy {
					pin.Pending = hash
					changed = true
				}
			}
		}

		switch {
		case pin.SHA256 == hash:
			if pin.Pending != "" {
				pin.Pending = ""
				changed = true
			}
		case pin.SHA256 == "" && pin.Pending == "":
			pin.Pending = hash
			changed = true
			drift = append(drift, Drift{Server: server, Tool: tool.Name})
		default:
			if pin.Pending != hash {
				pin.Pending = hash
				changed = true
			}
			drift = append(drift, Drift{Server: server, Tool: tool.Name})
		}
	}

	for name := range s.Tools {
		if current[name] {
			continue
		}
		delete(s.Tools, name)
		if l.pruned == nil {
			l.pruned = map[string]map[string]bool{}
		}
		if l.pruned[server] == nil {
			l.pruned[server] = map[string]bool{}
		}
		l.pruned[server][name] = true
		changed = true
	}
	if changed {
		l.needsSave = true
	}
	return drift, changed, nil
}

func mergeServers(disk map[string]*Server, mem *Lock) map[string]*Server {
	out := cloneServers(disk)
	for server, tools := range mem.pruned {
		s := out[server]
		if s == nil {
			continue
		}
		for name := range tools {
			delete(s.Tools, name)
		}
	}
	for server, ms := range mem.Servers {
		if ms == nil {
			continue
		}
		ds := out[server]
		if ds == nil {
			ds = &Server{Tools: map[string]*Pin{}}
			out[server] = ds
		}
		if ds.Tools == nil {
			ds.Tools = map[string]*Pin{}
		}
		for tool, mp := range ms.Tools {
			if mp == nil {
				continue
			}
			dp := ds.Tools[tool]
			if dp == nil {
				ds.Tools[tool] = clonePin(mp)
				continue
			}
			ds.Tools[tool] = mergePin(mp, dp)
		}
	}
	return out
}

// mergePin combines an in-memory pin (mem) with one written by another
// process (disk). An approval of a hash the other side observed as pending
// wins; otherwise the later explicit approval wins.
func mergePin(mem, disk *Pin) *Pin {
	switch {
	case mem.SHA256 == disk.SHA256:
		out := &Pin{SHA256: mem.SHA256}
		if mem.Pending != "" {
			out.Pending = mem.Pending
		} else {
			out.Pending = disk.Pending
		}
		out.ApprovedAt = mem.ApprovedAt
		if disk.ApprovedAt > out.ApprovedAt {
			out.ApprovedAt = disk.ApprovedAt
		}
		return out
	case mem.Pending != "" && mem.Pending == disk.SHA256:
		return clonePin(disk)
	case disk.Pending != "" && disk.Pending == mem.SHA256:
		return clonePin(mem)
	case mem.SHA256 == "" && mem.Pending != "":
		return &Pin{SHA256: disk.SHA256, Pending: mem.Pending, ApprovedAt: disk.ApprovedAt}
	case disk.SHA256 == "" && disk.Pending != "":
		return &Pin{SHA256: mem.SHA256, Pending: disk.Pending, ApprovedAt: mem.ApprovedAt}
	case mem.ApprovedAt >= disk.ApprovedAt && mem.SHA256 != "":
		return clonePin(mem)
	default:
		return clonePin(disk)
	}
}

func clonePin(p *Pin) *Pin {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

func cloneServers(in map[string]*Server) map[string]*Server {
	out := make(map[string]*Server, len(in))
	for name, s := range in {
		if s == nil {
			continue
		}
		ns := &Server{Tools: make(map[string]*Pin, len(s.Tools))}
		for tool, pin := range s.Tools {
			if pin != nil {
				ns.Tools[tool] = clonePin(pin)
			}
		}
		out[name] = ns
	}
	return out
}

// Approve promotes pending hashes to approved. With empty server/tool it
// approves every pending change.
func (l *Lock) Approve(server, tool string) int {
	now := time.Now().UTC().Format(time.RFC3339)
	n := 0
	for name, s := range l.Servers {
		if server != "" && name != server {
			continue
		}
		for toolName, pin := range s.Tools {
			if tool != "" && toolName != tool {
				continue
			}
			if pin == nil || pin.Pending == "" {
				continue
			}
			pin.SHA256 = pin.Pending
			pin.Pending = ""
			pin.ApprovedAt = now
			n++
		}
	}
	if n > 0 {
		l.needsSave = true
	}
	return n
}

// Pending lists every unapproved change.
func (l *Lock) Pending() []Drift {
	var out []Drift
	for name, s := range l.Servers {
		if s == nil {
			continue
		}
		for toolName, pin := range s.Tools {
			if pin != nil && pin.Pending != "" {
				out = append(out, Drift{Server: name, Tool: toolName})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Server == out[j].Server {
			return out[i].Tool < out[j].Tool
		}
		return out[i].Server < out[j].Server
	})
	return out
}

// Hash returns the SHA-256 of a tool's complete canonical definition.
func Hash(tool mcp.Tool) (string, error) {
	canonical, err := Canonical(tool)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// Canonical serialises a tool with sorted keys, normalised numbers and no
// insignificant whitespace, including every extra field such as title,
// annotations, outputSchema and _meta.
func Canonical(tool mcp.Tool) ([]byte, error) {
	raw, err := json.Marshal(tool)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("tool definition: %w", err)
	}
	if desc, ok := doc["description"].(string); ok {
		doc["description"] = normaliseText(desc)
	}
	return json.Marshal(doc)
}

// legacyHash reproduces the version 1 canonical hash so existing pins can be
// upgraded without falsely reporting drift when metadata is added.
func legacyHash(tool mcp.Tool) (string, error) {
	var schema any
	if len(tool.InputSchema) > 0 {
		dec := json.NewDecoder(bytes.NewReader(tool.InputSchema))
		dec.UseNumber()
		if err := dec.Decode(&schema); err != nil {
			return "", fmt.Errorf("inputSchema: %w", err)
		}
	}
	doc := map[string]any{
		"name":        tool.Name,
		"description": normaliseText(tool.Description),
		"inputSchema": schema,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func normaliseText(s string) string {
	out := make([]rune, 0, len(s))
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			space = true
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false
		out = append(out, r)
	}
	return string(out)
}
