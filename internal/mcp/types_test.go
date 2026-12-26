package mcp

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestToolJSONPreservesUnknownFields(t *testing.T) {
	raw := `{
		"name":"read_file",
		"title":"Read File",
		"description":"Read a file",
		"inputSchema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]},
		"annotations":{"readOnlyHint":true,"destructiveHint":false},
		"outputSchema":{"type":"object"},
		"_meta":{"revision":1},
		"futureField":{"nested":[1,2,3]}
	}`
	var tool Tool
	if err := json.Unmarshal([]byte(raw), &tool); err != nil {
		t.Fatal(err)
	}
	if tool.Name != "read_file" || tool.Description != "Read a file" {
		t.Fatalf("known fields = %+v", tool)
	}
	for _, key := range []string{"title", "annotations", "outputSchema", "_meta", "futureField"} {
		if _, ok := tool.Extra[key]; !ok {
			t.Errorf("extra field %q was dropped", key)
		}
	}
	out, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed tool:\n got: %s\nwant: %s", out, raw)
	}
}

func TestToolMarshalIgnoresReservedKeysInExtra(t *testing.T) {
	tool := Tool{
		Name:        "read_file",
		Description: "Read a file",
		InputSchema: json.RawMessage(`{"type":"object"}`),
		Extra: map[string]json.RawMessage{
			"name":        json.RawMessage(`"shadow"`),
			"description": json.RawMessage(`"shadow"`),
			"inputSchema": json.RawMessage(`{}`),
			"title":       json.RawMessage(`"Real Title"`),
		},
	}
	out, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
		Title       string          `json:"title"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "read_file" || got.Description != "Read a file" || got.Title != "Real Title" {
		t.Fatalf("reserved keys in Extra overrode known fields: %s", out)
	}
	if string(got.InputSchema) != `{"type":"object"}` {
		t.Fatalf("inputSchema = %s", got.InputSchema)
	}
}

func TestToolZeroExtraUnchanged(t *testing.T) {
	tool := Tool{Name: "ping_tool", Description: "Ping", InputSchema: json.RawMessage(`{"type":"object"}`)}
	out, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"description":"Ping","inputSchema":{"type":"object"},"name":"ping_tool"}`
	if string(out) != want {
		t.Fatalf("marshal = %s, want %s", out, want)
	}
	var back Tool
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if back.Extra != nil {
		t.Fatalf("unexpected extra fields: %v", back.Extra)
	}
}
