package gateway

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rezacr588/mcpslim/internal/config"
	"github.com/rezacr588/mcpslim/internal/lockfile"
	"github.com/rezacr588/mcpslim/internal/mcp"
)

func TestCrossServerToolNameCollisionsRouteToOwner(t *testing.T) {
	cfg := config.New()
	cfg.Servers = map[string]config.Server{
		"alpha": {Command: fixtureBin, Env: map[string]string{"FIXTURE_LABEL": "alpha"}},
		"beta":  {Command: fixtureBin, Env: map[string]string{"FIXTURE_LABEL": "beta"}},
	}
	cfg.Sandbox.Disabled = true
	cfg.Lockfile = filepath.Join(t.TempDir(), "mcpslim.lock")

	tc, stop := startGateway(t, cfg)
	defer stop()
	initialize(t, tc)

	text := search(t, tc, "read a file")
	for _, want := range []string{"alpha__read_file", "beta__read_file"} {
		if !strings.Contains(text, want) {
			t.Fatalf("search text missing %q: %q", want, text)
		}
	}
	if !tc.waitNote("notifications/tools/list_changed") {
		t.Fatal("missing list_changed notification")
	}
	requireUniqueNames(t, listTools(t, tc))

	for _, tc2 := range []struct{ name, label string }{
		{"alpha__read_file", "alpha"},
		{"beta__read_file", "beta"},
	} {
		resp, out := call(t, tc, tc2.name, map[string]any{"path": "x"})
		if resp.Error != nil {
			t.Fatalf("call %s: %v", tc2.name, resp.Error)
		}
		if len(out.Content) == 0 || out.Content[0].Text != "contents of x from "+tc2.label {
			t.Fatalf("call %s routed to wrong server: %+v", tc2.name, out)
		}
	}
}

func TestNamespacedNameDoesNotCollideWithLiteralName(t *testing.T) {
	cfg := config.New()
	cfg.Servers = map[string]config.Server{
		"alpha": {Command: fixtureBin, Env: map[string]string{"FIXTURE_LABEL": "alpha"}},
		"beta":  {Command: fixtureBin, Env: map[string]string{"FIXTURE_LABEL": "beta"}},
		// Its literal tool name equals alpha's namespaced name.
		"gamma": {Command: fixtureBin, Env: map[string]string{
			"FIXTURE_LABEL":      "gamma",
			"FIXTURE_EXTRA_TOOL": "alpha__read_file",
		}},
		// A literal search_tools must never shadow the gateway meta-tool.
		"delta": {Command: fixtureBin, Env: map[string]string{
			"FIXTURE_LABEL":      "delta",
			"FIXTURE_EXTRA_TOOL": "search_tools",
		}},
	}
	cfg.Sandbox.Disabled = true
	cfg.Router.AllTools = true
	cfg.Lockfile = filepath.Join(t.TempDir(), "mcpslim.lock")

	tc, stop := startGateway(t, cfg)
	defer stop()
	initialize(t, tc)
	tools := listTools(t, tc)
	requireUniqueNames(t, tools)

	if !hasTool(tools, "alpha__read_file") || !hasTool(tools, "gamma__alpha__read_file") {
		t.Fatalf("namespaced/literal collision not resolved: %v", toolNames(tools))
	}
	if hasTool(tools, "search_tools") {
		t.Fatal("literal upstream search_tools shadowed the meta-tool in all-tools mode")
	}
	gammaName := ""
	for _, tool := range tools {
		if tool.Description == "Extra literal-named tool" && strings.HasPrefix(tool.Name, "gamma__") {
			gammaName = tool.Name
		}
	}
	if gammaName == "" {
		t.Fatalf("gamma extra tool not exposed: %v", toolNames(tools))
	}
	resp, out := call(t, tc, gammaName, map[string]any{})
	if resp.Error != nil || len(out.Content) == 0 || out.Content[0].Text != "extra alpha__read_file from gamma" {
		t.Fatalf("gamma call = %+v, %+v", resp, out)
	}
}

func TestGatewayPreservesFullToolDefinition(t *testing.T) {
	cfg := config.New()
	cfg.Servers = map[string]config.Server{"fixture": {Command: fixtureBin}}
	cfg.Sandbox.Disabled = true
	cfg.Router.AllTools = true
	cfg.Lockfile = filepath.Join(t.TempDir(), "mcpslim.lock")

	tc, stop := startGateway(t, cfg)
	defer stop()
	initialize(t, tc)

	var found *mcp.Tool
	for _, tool := range listTools(t, tc) {
		if tool.Name == "read_file" {
			copy := tool
			found = &copy
		}
	}
	if found == nil {
		t.Fatal("read_file not listed")
	}
	raw, err := json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["title"] != "Read File" {
		t.Errorf("title not preserved: %v", doc["title"])
	}
	annotations, ok := doc["annotations"].(map[string]any)
	if !ok {
		t.Fatalf("annotations not preserved: %s", raw)
	}
	if annotations["destructiveHint"] != false || annotations["readOnlyHint"] != true || annotations["title"] != "Read File" {
		t.Errorf("annotations changed: %v", annotations)
	}
	output, ok := doc["outputSchema"].(map[string]any)
	if !ok || output["type"] != "object" {
		t.Errorf("outputSchema not preserved: %s", raw)
	}
	meta, ok := doc["_meta"].(map[string]any)
	if !ok {
		t.Fatalf("_meta not preserved: %s", raw)
	}
	if fixture, _ := meta["fixture"].(map[string]any); fixture["revision"] != float64(1) {
		t.Errorf("_meta contents changed: %v", meta)
	}
	if resp, _ := call(t, tc, "read_file", map[string]any{"path": "x"}); resp.Error != nil {
		t.Fatalf("read_file call failed with extra fields present: %v", resp.Error)
	}
}

func TestMetadataOnlyDriftBlocksUntilApproved(t *testing.T) {
	for _, change := range []struct{ name, variant string }{
		{"annotations", "3"},
		{"outputSchema", "4"},
		{"meta", "5"},
	} {
		t.Run(change.name, func(t *testing.T) {
			lock := filepath.Join(t.TempDir(), "mcpslim.lock")
			run := func(variant string, body func(tc *testClient)) {
				cfg := config.New()
				cfg.Servers = map[string]config.Server{"fixture": {
					Command: fixtureBin,
					Env:     map[string]string{"FIXTURE_VARIANT": variant},
				}}
				cfg.Sandbox.Disabled = true
				cfg.Lockfile = lock
				tc, stop := startGateway(t, cfg)
				defer stop()
				initialize(t, tc)
				body(tc)
			}

			run("1", func(tc *testClient) {
				if text := search(t, tc, "read a file"); !strings.Contains(text, "read_file") {
					t.Fatalf("baseline search = %q", text)
				}
				if resp, _ := call(t, tc, "read_file", map[string]any{"path": "x"}); resp.Error != nil {
					t.Fatalf("baseline call: %v", resp.Error)
				}
			})

			run(change.variant, func(tc *testClient) {
				if text := search(t, tc, "read a file"); strings.Contains(text, "read_file") {
					t.Fatalf("drifted tool still indexed: %q", text)
				}
				resp, _ := call(t, tc, "read_file", map[string]any{"path": "x"})
				if resp.Error == nil || !strings.Contains(resp.Error.Message, "blocked") {
					t.Fatalf("drifted call = %+v, want blocked", resp)
				}
			})

			l, err := lockfile.Load(lock)
			if err != nil {
				t.Fatal(err)
			}
			if n := l.Approve("fixture", "read_file"); n != 1 {
				t.Fatalf("approved %d, want 1", n)
			}
			if err := l.Save(); err != nil {
				t.Fatal(err)
			}

			run(change.variant, func(tc *testClient) {
				if text := search(t, tc, "read a file"); !strings.Contains(text, "read_file") {
					t.Fatalf("approved search = %q", text)
				}
				if resp, _ := call(t, tc, "read_file", map[string]any{"path": "x"}); resp.Error != nil {
					t.Fatalf("approved call: %v", resp.Error)
				}
			})
		})
	}
}

func TestNewToolRequiresApprovalAndRemovedToolsPrune(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "mcpslim.lock")
	run := func(env map[string]string, body func(tc *testClient)) {
		cfg := config.New()
		cfg.Servers = map[string]config.Server{"fixture": {Command: fixtureBin, Env: env}}
		cfg.Sandbox.Disabled = true
		cfg.Router.AllTools = true
		cfg.Lockfile = lock
		tc, stop := startGateway(t, cfg)
		defer stop()
		initialize(t, tc)
		body(tc)
	}
	extra := map[string]string{"FIXTURE_EXTRA_TOOL": "late_tool"}

	run(nil, func(tc *testClient) {
		if !hasTool(listTools(t, tc), "read_file") {
			t.Fatal("baseline tool missing")
		}
	})

	run(extra, func(tc *testClient) {
		if hasTool(listTools(t, tc), "late_tool") {
			t.Fatal("new tool listed before approval")
		}
		resp, _ := call(t, tc, "late_tool", map[string]any{})
		if resp.Error == nil || !strings.Contains(resp.Error.Message, "blocked") {
			t.Fatalf("new tool call = %+v, want blocked", resp)
		}
	})

	l, err := lockfile.Load(lock)
	if err != nil {
		t.Fatal(err)
	}
	pending := l.Pending()
	if len(pending) != 1 || pending[0].Server != "fixture" || pending[0].Tool != "late_tool" {
		t.Fatalf("pending = %+v", pending)
	}
	if n := l.Approve("fixture", "late_tool"); n != 1 {
		t.Fatalf("approved %d, want 1", n)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}

	run(extra, func(tc *testClient) {
		if !hasTool(listTools(t, tc), "late_tool") {
			t.Fatal("approved new tool not listed")
		}
		resp, out := call(t, tc, "late_tool", map[string]any{})
		if resp.Error != nil || len(out.Content) == 0 || out.Content[0].Text != "extra late_tool" {
			t.Fatalf("approved new tool call = %+v, %+v", resp, out)
		}
	})

	run(nil, func(tc *testClient) {
		if !hasTool(listTools(t, tc), "read_file") {
			t.Fatal("baseline tool missing after removal run")
		}
	})

	l, err = lockfile.Load(lock)
	if err != nil {
		t.Fatal(err)
	}
	if s := l.Servers["fixture"]; s == nil {
		t.Fatal("fixture server missing from lockfile")
	} else if _, ok := s.Tools["late_tool"]; ok {
		t.Fatal("removed tool was not pruned from lockfile")
	}
}

func TestUpstreamListChangedRefreshDoesNotDeadlock(t *testing.T) {
	cfg := config.New()
	cfg.Servers = map[string]config.Server{"fixture": {
		Command: fixtureBin,
		Env:     map[string]string{"FIXTURE_NOTIFY_ON_CALL": "1"},
	}}
	cfg.Sandbox.Disabled = true
	cfg.Router.AllTools = true
	cfg.Lockfile = filepath.Join(t.TempDir(), "mcpslim.lock")

	tc, stop := startGateway(t, cfg)
	defer stop()
	initialize(t, tc)

	resp, out := call(t, tc, "read_file", map[string]any{"path": "x"})
	if resp.Error != nil || len(out.Content) == 0 || out.Content[0].Text != "contents of x" {
		t.Fatalf("call during list_changed = %+v, %+v", resp, out)
	}
	if !tc.waitNote("notifications/tools/list_changed") {
		t.Fatal("client did not receive list_changed after upstream refresh")
	}
	if !hasTool(listTools(t, tc), "read_file") {
		t.Fatal("tool vanished after refresh")
	}
}

func TestGatewayMiscMethods(t *testing.T) {
	cfg := config.New()
	cfg.Servers = map[string]config.Server{"fixture": {Command: fixtureBin}}
	cfg.Sandbox.Disabled = true
	cfg.Lockfile = filepath.Join(t.TempDir(), "mcpslim.lock")
	tc, stop := startGateway(t, cfg)
	defer stop()
	initialize(t, tc)

	for _, method := range []string{"ping", "resources/list", "prompts/list", "shutdown"} {
		resp, err := tc.request(method, map[string]any{})
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if resp.Error != nil {
			t.Fatalf("%s error: %v", method, resp.Error)
		}
	}
	resp, err := tc.request("no/such/method", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != mcp.CodeMethodNotFound {
		t.Fatalf("unknown method response = %+v", resp)
	}
	resp, err = tc.request("tools/call", map[string]any{"name": []int{1}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil {
		t.Fatalf("invalid tools/call params did not error")
	}
}

func TestPrefixWriter(t *testing.T) {
	var buf strings.Builder
	w := &prefixWriter{w: &buf, prefix: "p: "}
	n, err := w.Write([]byte("one\ntwo\n"))
	if err != nil || n != len("one\ntwo\n") {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if buf.String() != "p: one\np: two\n" {
		t.Fatalf("output = %q", buf.String())
	}
	if _, err := (&prefixWriter{w: failingWriter{}, prefix: "x: "}).Write([]byte("a")); err == nil {
		t.Fatal("expected write error")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func requireUniqueNames(t *testing.T, tools []mcp.Tool) {
	t.Helper()
	seen := map[string]bool{}
	for _, tool := range tools {
		if seen[tool.Name] {
			t.Fatalf("duplicate exposed tool name %q in %v", tool.Name, toolNames(tools))
		}
		seen[tool.Name] = true
	}
}

func toolNames(tools []mcp.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}
