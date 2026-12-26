package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"
)

func FuzzReadMessage(f *testing.F) {
	f.Add([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n"))
	f.Add([]byte("{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"))
	f.Add([]byte("\n\n{\"jsonrpc\":\"2.0\",\"id\":\"abc\",\"result\":{}}\n"))
	f.Add([]byte("not json\n"))
	f.Add([]byte("{\"jsonrpc\":\"1.0\",\"id\":1}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		msg, err := ReadMessage(bufio.NewReaderSize(bytes.NewReader(data), 64<<10))
		if err != nil {
			return
		}
		if msg.JSONRPC != "2.0" {
			t.Fatalf("accepted message with jsonrpc %q", msg.JSONRPC)
		}
	})
}

func FuzzToolJSON(f *testing.F) {
	f.Add([]byte(`{"name":"read_file","description":"Read a file","inputSchema":{"type":"object"}}`))
	f.Add([]byte(`{"name":"x","annotations":{"destructiveHint":false},"_meta":{"a":1}}`))
	f.Add([]byte(`{"name":123}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		var tool Tool
		if err := json.Unmarshal(data, &tool); err != nil {
			return
		}
		out, err := json.Marshal(tool)
		if err != nil {
			t.Fatalf("marshal after successful unmarshal failed: %v", err)
		}
		var roundTrip Tool
		if err := json.Unmarshal(out, &roundTrip); err != nil {
			t.Fatalf("re-unmarshal failed: %v\n%s", err, out)
		}
	})
}
