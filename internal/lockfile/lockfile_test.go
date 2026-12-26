package lockfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rezacr588/mcpslim/internal/mcp"
)

func tool(desc, schema string) mcp.Tool {
	return mcp.Tool{Name: "read_file", Description: desc, InputSchema: []byte(schema)}
}

func TestCanonicalIgnoresFormatting(t *testing.T) {
	a := tool("Read a file\nfrom disk", `{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"string"}}}`)
	b := tool("Read a file   from disk", `{"properties":{"a":{"type":"string"},"b":{"type":"string"}},"type":"object"}`)
	ha, err := Hash(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := Hash(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb {
		t.Fatalf("hashes differ: %s != %s", ha, hb)
	}
}

func TestCheckPinsThenDetectsDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	tools := []mcp.Tool{tool("Read a file", `{"type":"object"}`)}

	drift, changed, err := l.Check("fs", tools)
	if err != nil || len(drift) != 0 || !changed {
		t.Fatalf("first check: drift=%v changed=%v err=%v", drift, changed, err)
	}
	drift, changed, err = l.Check("fs", tools)
	if err != nil || len(drift) != 0 || changed {
		t.Fatalf("stable check: drift=%v changed=%v err=%v", drift, changed, err)
	}

	changedTool := tool("Read a file and print it", `{"type":"object"}`)
	drift, changed, err = l.Check("fs", []mcp.Tool{changedTool})
	if err != nil || len(drift) != 1 || !changed {
		t.Fatalf("drift check: drift=%v changed=%v err=%v", drift, changed, err)
	}
	if pending := l.Pending(); len(pending) != 1 {
		t.Fatalf("pending = %v", pending)
	}
	if n := l.Approve("fs", "read_file"); n != 1 {
		t.Fatalf("approved %d, want 1", n)
	}
	if len(l.Pending()) != 0 {
		t.Fatal("pending not cleared")
	}
	drift, _, err = l.Check("fs", []mcp.Tool{changedTool})
	if err != nil || len(drift) != 0 {
		t.Fatalf("after approve: drift=%v err=%v", drift, err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	l, err := Load(filepath.Join(t.TempDir(), "nope.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != Version || len(l.Servers) != 0 {
		t.Fatalf("unexpected empty lock: %+v", l)
	}
}

func richTool(description, annotations, outputSchema, meta string) mcp.Tool {
	tool := mcp.Tool{
		Name:        "read_file",
		Description: description,
		InputSchema: []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`),
	}
	extra := map[string]json.RawMessage{}
	if annotations != "" {
		extra["annotations"] = json.RawMessage(annotations)
	}
	if outputSchema != "" {
		extra["outputSchema"] = json.RawMessage(outputSchema)
	}
	if meta != "" {
		extra["_meta"] = json.RawMessage(meta)
	}
	if len(extra) > 0 {
		tool.Extra = extra
	}
	return tool
}

func TestHashIncludesMetadataAndNormalisesFormatting(t *testing.T) {
	base := richTool("Read a file", `{"destructiveHint":false,"readOnlyHint":true}`, `{"type":"object"}`, `{"rev":1}`)
	reformatted := richTool("Read a file", `{ "readOnlyHint" : true , "destructiveHint" : false }`, `{ "type" : "object" }`, `{ "rev" : 1 }`)
	destructive := richTool("Read a file", `{"destructiveHint":true,"readOnlyHint":true}`, `{"type":"object"}`, `{"rev":1}`)
	output := richTool("Read a file", `{"destructiveHint":false,"readOnlyHint":true}`, `{"type":"object","properties":{"x":{"type":"string"}}}`, `{"rev":1}`)
	meta := richTool("Read a file", `{"destructiveHint":false,"readOnlyHint":true}`, `{"type":"object"}`, `{"rev":2}`)

	hash := func(tool mcp.Tool) string {
		t.Helper()
		h, err := Hash(tool)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	baseHash := hash(base)
	if hash(reformatted) != baseHash {
		t.Fatal("formatting-only change altered the hash")
	}
	for name, other := range map[string]mcp.Tool{
		"annotations":  destructive,
		"outputSchema": output,
		"_meta":        meta,
	} {
		if hash(other) == baseHash {
			t.Errorf("%s-only change did not alter the hash", name)
		}
	}
}

func TestNewToolRequiresApproval(t *testing.T) {
	l, err := Load(filepath.Join(t.TempDir(), "mcpslim.lock"))
	if err != nil {
		t.Fatal(err)
	}
	a := tool("Read a file", `{"type":"object"}`)
	if drift, _, err := l.Check("fs", []mcp.Tool{a}); err != nil || len(drift) != 0 {
		t.Fatalf("bootstrap: drift=%v err=%v", drift, err)
	}

	b := mcp.Tool{Name: "write_file", Description: "Write a file", InputSchema: []byte(`{"type":"object"}`)}
	drift, changed, err := l.Check("fs", []mcp.Tool{a, b})
	if err != nil || !changed || len(drift) != 1 || drift[0].Tool != "write_file" {
		t.Fatalf("new tool: drift=%v changed=%v err=%v", drift, changed, err)
	}
	if len(l.Pending()) != 1 {
		t.Fatalf("pending = %v", l.Pending())
	}
	drift, changed, err = l.Check("fs", []mcp.Tool{a, b})
	if err != nil || changed || len(drift) != 1 {
		t.Fatalf("repeat new tool: drift=%v changed=%v err=%v", drift, changed, err)
	}
	if n := l.Approve("fs", "write_file"); n != 1 {
		t.Fatalf("approved %d, want 1", n)
	}
	if drift, _, err := l.Check("fs", []mcp.Tool{a, b}); err != nil || len(drift) != 0 {
		t.Fatalf("after approve: drift=%v err=%v", drift, err)
	}
}

func TestPruneRemovedTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a := tool("Read a file", `{"type":"object"}`)
	b := mcp.Tool{Name: "write_file", Description: "Write a file", InputSchema: []byte(`{"type":"object"}`)}
	if _, _, err := l.Check("fs", []mcp.Tool{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}

	l, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	_, changed, err := l.Check("fs", []mcp.Tool{a})
	if err != nil || !changed {
		t.Fatalf("prune check: changed=%v err=%v", changed, err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	l, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	tools := l.Servers["fs"].Tools
	if _, ok := tools["write_file"]; ok {
		t.Fatal("removed tool remained pinned")
	}
	if _, ok := tools["read_file"]; !ok {
		t.Fatal("remaining tool lost its pin")
	}
}

func TestConcurrentSavesPreserveEveryServersPins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l, err := Load(path)
			if err != nil {
				errs <- err
				return
			}
			server := "server-" + string(rune('a'+i))
			name := "tool-" + string(rune('a'+i))
			tool := mcp.Tool{Name: name, Description: "tool " + name, InputSchema: []byte(`{"type":"object"}`)}
			if _, _, err := l.Check(server, []mcp.Tool{tool}); err != nil {
				errs <- err
				return
			}
			if err := l.Save(); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Servers) != workers {
		t.Fatalf("lock has %d servers, want %d: %+v", len(l.Servers), workers, l.Servers)
	}
	for i := 0; i < workers; i++ {
		server := "server-" + string(rune('a'+i))
		if l.Servers[server] == nil {
			t.Errorf("server %s pin lost", server)
		}
	}
}

func TestStaleSaveDoesNotUndoConcurrentApproval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	a := tool("Read a file", `{"type":"object"}`)
	seed, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := seed.Check("fs", []mcp.Tool{a}); err != nil {
		t.Fatal(err)
	}
	if err := seed.Save(); err != nil {
		t.Fatal(err)
	}

	changed := tool("Read a file and return its bytes", `{"type":"object"}`)
	first, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if drift, _, err := first.Check("fs", []mcp.Tool{changed}); err != nil || len(drift) != 1 {
		t.Fatalf("first check: drift=%v err=%v", drift, err)
	}
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	if drift, _, err := second.Check("fs", []mcp.Tool{changed}); err != nil || len(drift) != 1 {
		t.Fatalf("second check: drift=%v err=%v", drift, err)
	}
	if n := second.Approve("fs", "read_file"); n != 1 {
		t.Fatalf("approved %d", n)
	}
	if err := second.Save(); err != nil {
		t.Fatal(err)
	}
	// The first process still holds its stale pending hash; saving again must
	// keep the concurrent approval instead of reverting it.
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	final, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	pin := final.Servers["fs"].Tools["read_file"]
	want, err := Hash(changed)
	if err != nil {
		t.Fatal(err)
	}
	if pin.SHA256 != want || pin.Pending != "" {
		t.Fatalf("approval reverted: %+v", pin)
	}
}

func TestV1LockfileMigratesWithBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	rich := richTool("Read a file", `{"destructiveHint":false,"readOnlyHint":true}`, `{"type":"object"}`, `{"rev":1}`)
	legacy, err := legacyHash(rich)
	if err != nil {
		t.Fatal(err)
	}
	rawV1, err := json.Marshal(map[string]any{
		"version": 1,
		"servers": map[string]any{
			"fs": map[string]any{
				"tools": map[string]any{
					"read_file": map[string]any{"sha256": legacy, "approved_at": "2026-12-01T00:00:00Z"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, rawV1, 0o644); err != nil {
		t.Fatal(err)
	}

	l, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != Version || !l.NeedsSave() {
		t.Fatalf("v1 not marked for migration: version=%d needsSave=%v", l.Version, l.NeedsSave())
	}
	backup, err := os.ReadFile(path + ".v1")
	if err != nil || string(backup) != string(rawV1) {
		t.Fatalf("v1 backup missing or changed: %v", err)
	}

	drift, changed, err := l.Check("fs", []mcp.Tool{rich})
	if err != nil || len(drift) != 0 || !changed {
		t.Fatalf("migration check: drift=%v changed=%v err=%v", drift, changed, err)
	}
	want, err := Hash(rich)
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Servers["fs"].Tools["read_file"].SHA256; got != want {
		t.Fatalf("pin not upgraded: got %s want %s", got, want)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Version != Version {
		t.Fatalf("saved version = %d", reloaded.Version)
	}
	if got := reloaded.Servers["fs"].Tools["read_file"].SHA256; got != want {
		t.Fatalf("saved pin = %s, want %s", got, want)
	}
}

func TestLoadRejectsUnknownVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	if err := os.WriteFile(path, []byte(`{"version":3,"servers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "unsupported format version 3") {
		t.Fatalf("Load error = %v", err)
	}
}

func TestLoadMalformedAndSaveWithoutPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	if err := os.WriteFile(path, []byte(`{bad`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "lockfile") {
		t.Fatalf("malformed Load error = %v", err)
	}
	if err := (&Lock{}).Save(); err == nil {
		t.Fatal("Save without path succeeded")
	}
}

func TestV1LoadKeepsExistingBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcpslim.lock")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".v1", []byte("older-backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Load(path)
	if err != nil || l.Version != Version || !l.NeedsSave() {
		t.Fatalf("Load = %+v, %v", l, err)
	}
	backup, err := os.ReadFile(path + ".v1")
	if err != nil || string(backup) != "older-backup" {
		t.Fatalf("existing backup overwritten: %q, %v", backup, err)
	}
}

func TestPendingSkipsNilEntries(t *testing.T) {
	l := &Lock{Servers: map[string]*Server{
		"nil-server": nil,
		"srv": {
			Tools: map[string]*Pin{
				"nil-pin": nil,
				"pending": {Pending: "abc"},
				"clean":   {SHA256: "def"},
			},
		},
	}}
	pending := l.Pending()
	if len(pending) != 1 || pending[0].Tool != "pending" {
		t.Fatalf("Pending = %+v", pending)
	}
}

func TestMergePinCases(t *testing.T) {
	cases := []struct {
		name         string
		mem, disk    Pin
		sha, pending string
		approvedAt   string
	}{
		{"same sha keeps disk pending", Pin{SHA256: "a"}, Pin{SHA256: "a", Pending: "p"}, "a", "p", ""},
		{"disk approved mem pending", Pin{SHA256: "a", Pending: "b", ApprovedAt: "t1"}, Pin{SHA256: "b", ApprovedAt: "t2"}, "b", "", "t2"},
		{"mem approved disk pending", Pin{SHA256: "b", ApprovedAt: "t2"}, Pin{SHA256: "a", Pending: "b"}, "b", "", "t2"},
		{"mem new pending vs disk approved", Pin{Pending: "b"}, Pin{SHA256: "a", ApprovedAt: "t1"}, "a", "b", "t1"},
		{"mem later approval wins", Pin{SHA256: "b", ApprovedAt: "t2"}, Pin{SHA256: "a", ApprovedAt: "t1"}, "b", "", "t2"},
		{"disk pending with mem approval", Pin{SHA256: "a", ApprovedAt: "t1"}, Pin{Pending: "b"}, "a", "b", "t1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergePin(&tc.mem, &tc.disk)
			if got.SHA256 != tc.sha || got.Pending != tc.pending || got.ApprovedAt != tc.approvedAt {
				t.Fatalf("mergePin = %+v, want sha=%q pending=%q approved=%q", got, tc.sha, tc.pending, tc.approvedAt)
			}
		})
	}
	if clonePin(nil) != nil {
		t.Fatal("clonePin(nil) != nil")
	}
}
