package mcp

import (
	"encoding/json"
	"testing"
)

func TestMessagePredicates(t *testing.T) {
	req, err := NewRequest(1, "ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !req.IsRequest() || req.IsNotification() || req.IsResponse() {
		t.Fatalf("request predicates wrong: %+v", req)
	}
	note, err := NewNotification("notifications/initialized", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !note.IsNotification() || note.IsRequest() || note.IsResponse() {
		t.Fatalf("notification predicates wrong: %+v", note)
	}
	resp, err := NewResult(req.ID, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.IsResponse() || resp.IsRequest() || resp.IsNotification() {
		t.Fatalf("response predicates wrong: %+v", resp)
	}
}

func TestNewRequestAndResultEncoding(t *testing.T) {
	req, err := NewRequest(7, "tools/call", map[string]any{"name": "read_file"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.JSONRPC != "2.0" || string(got.ID) != "7" || got.Method != "tools/call" || len(got.Params) == 0 {
		t.Fatalf("encoded request = %s", raw)
	}

	note, err := NewNotification("ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	noteRaw, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	if string(noteRaw) != `{"jsonrpc":"2.0","method":"ping"}` {
		t.Fatalf("notification = %s", noteRaw)
	}
}

func TestNewErrorDefaultsToNullID(t *testing.T) {
	msg := NewError(nil, CodeParseError, "bad json")
	if string(msg.ID) != "null" || msg.Error == nil || msg.Error.Code != CodeParseError {
		t.Fatalf("error message = %+v", msg)
	}
	if msg.Error.Error() != "jsonrpc error -32700: bad json" {
		t.Fatalf("Error() = %q", msg.Error.Error())
	}
}
