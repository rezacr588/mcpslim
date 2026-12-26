package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func clearFixtureEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"FIXTURE_VARIANT", "FIXTURE_TOOLS", "FIXTURE_EXTRA_TOOL", "FIXTURE_LABEL"} {
		t.Setenv(name, "")
	}
}

func TestToolsMetadataAndVariants(t *testing.T) {
	clearFixtureEnv(t)
	got := tools()
	if len(got) != 5 {
		t.Fatalf("default tools = %d, want 5", len(got))
	}
	read := got[0]
	for _, key := range []string{"title", "annotations", "outputSchema", "_meta"} {
		if _, ok := read[key]; !ok {
			t.Errorf("read_file missing %q", key)
		}
	}

	t.Setenv("FIXTURE_VARIANT", "2")
	if desc, _ := tools()[0]["description"].(string); !strings.Contains(desc, "bytes") {
		t.Errorf("variant 2 description = %q", desc)
	}
	t.Setenv("FIXTURE_VARIANT", "3")
	ann, _ := tools()[0]["annotations"].(map[string]any)
	if ann["destructiveHint"] != true {
		t.Errorf("variant 3 annotations = %v", ann)
	}
	t.Setenv("FIXTURE_VARIANT", "4")
	out, _ := tools()[0]["outputSchema"].(map[string]any)
	props, _ := out["properties"].(map[string]any)
	if _, ok := props["path"]; !ok {
		t.Errorf("variant 4 outputSchema = %v", out)
	}
	t.Setenv("FIXTURE_VARIANT", "5")
	meta, _ := tools()[0]["_meta"].(map[string]any)
	fixture, _ := meta["fixture"].(map[string]any)
	if fixture["revision"] != 2 {
		t.Errorf("variant 5 meta = %v", meta)
	}

	t.Setenv("FIXTURE_VARIANT", "")
	t.Setenv("FIXTURE_EXTRA_TOOL", "late_tool")
	if got := tools(); len(got) != 6 || got[5]["name"] != "late_tool" {
		t.Errorf("extra tool = %v", got)
	}
	t.Setenv("FIXTURE_EXTRA_TOOL", "")
	t.Setenv("FIXTURE_TOOLS", "2")
	got = tools()
	if len(got) != 7 || got[5]["name"] != "synthetic_00" || got[6]["name"] != "synthetic_01" {
		t.Errorf("synthetic tools = %d", len(got))
	}
}

func TestHandleMethods(t *testing.T) {
	clearFixtureEnv(t)
	id := json.RawMessage(`1`)
	for _, method := range []string{"initialize", "ping", "tools/list"} {
		resp := handle(request{JSONRPC: "2.0", ID: id, Method: method})
		if resp["error"] != nil {
			t.Errorf("%s returned error: %v", method, resp["error"])
		}
		if _, ok := resp["result"]; !ok {
			t.Errorf("%s missing result: %v", method, resp)
		}
	}
	init := handle(request{JSONRPC: "2.0", ID: id, Method: "initialize"})
	raw, _ := json.Marshal(init["result"])
	if !strings.Contains(string(raw), `"protocolVersion":"2025-06-18"`) || !strings.Contains(string(raw), `"listChanged":true`) {
		t.Errorf("initialize result = %s", raw)
	}
	unknown := handle(request{JSONRPC: "2.0", ID: id, Method: "prompts/list"})
	if unknown["error"] == nil {
		t.Errorf("unknown method did not error: %v", unknown)
	}
}

func TestCallTools(t *testing.T) {
	clearFixtureEnv(t)
	callJSON := func(name, args string) string {
		raw, _ := json.Marshal(call(json.RawMessage(`1`), name, json.RawMessage(args)))
		return string(raw)
	}
	if got := callJSON("read_file", `{"path":"a.txt"}`); !strings.Contains(got, "contents of a.txt") {
		t.Errorf("read_file = %s", got)
	}
	t.Setenv("FIXTURE_LABEL", "alpha")
	if got := callJSON("read_file", `{"path":"a.txt"}`); !strings.Contains(got, "contents of a.txt from alpha") {
		t.Errorf("read_file label = %s", got)
	}
	if got := callJSON("search_web", `{"query":"go"}`); !strings.Contains(got, "results for go") {
		t.Errorf("search_web = %s", got)
	}
	if got := callJSON("send_email", `{"to":"a@b"}`); !strings.Contains(got, "sent to a@b") {
		t.Errorf("send_email = %s", got)
	}
	if got := callJSON("list_dir", `{}`); !strings.Contains(got, "a.txt") {
		t.Errorf("list_dir = %s", got)
	}
	if got := callJSON("read_path", `{"path":"does-not-exist-xyz"}`); !strings.Contains(got, "isError") {
		t.Errorf("read_path missing file = %s", got)
	}
	t.Setenv("FIXTURE_EXTRA_TOOL", "extra_tool")
	if got := callJSON("extra_tool", `{}`); !strings.Contains(got, "extra extra_tool from alpha") {
		t.Errorf("extra_tool = %s", got)
	}
	if got := callJSON("nope", `{}`); !strings.Contains(got, "unknown tool nope") {
		t.Errorf("unknown tool = %s", got)
	}
}
