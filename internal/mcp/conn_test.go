package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// newPipeConn starts a Conn against an in-process fake server.
func newPipeConn(t *testing.T, serve func(r *bufio.Reader, w *bufio.Writer)) *Conn {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	conn := NewConn(s2cR, c2sW)
	go func() {
		defer func() { _ = s2cW.Close() }()
		serve(bufio.NewReader(c2sR), bufio.NewWriter(s2cW))
	}()
	t.Cleanup(func() {
		conn.Close()
		_ = c2sW.Close()
		_ = c2sR.Close()
		_ = s2cR.Close()
	})
	return conn
}

func writeLine(w *bufio.Writer, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = w.Write(append(raw, '\n'))
	_ = w.Flush()
}

func TestConnInitializeAndPaginatedListTools(t *testing.T) {
	initialized := make(chan struct{}, 1)
	conn := newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		for {
			msg, err := ReadMessage(r)
			if err != nil {
				return
			}
			if msg.IsNotification() {
				if msg.Method == "notifications/initialized" {
					select {
					case initialized <- struct{}{}:
					default:
					}
				}
				continue
			}
			if !msg.IsRequest() {
				continue
			}
			switch msg.Method {
			case "initialize":
				writeLine(w, map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{
						"protocolVersion": ProtocolVersion,
						"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
						"serverInfo":      map[string]any{"name": "fake", "version": "1"},
					},
				})
			case "tools/list":
				var p struct {
					Cursor string `json:"cursor"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				var result map[string]any
				switch p.Cursor {
				case "":
					result = map[string]any{
						"tools":      []map[string]any{{"name": "first", "description": "first tool", "inputSchema": map[string]any{"type": "object"}}},
						"nextCursor": "page-2",
					}
				case "page-2":
					result = map[string]any{
						"tools": []map[string]any{{"name": "second", "description": "second tool", "inputSchema": map[string]any{"type": "object"}}},
					}
				default:
					result = map[string]any{"error": "bad cursor"}
				}
				writeLine(w, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
			case "tools/call":
				writeLine(w, map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
				})
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	init, err := conn.Initialize(ctx, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != ProtocolVersion || init.ServerInfo.Name != "fake" {
		t.Fatalf("init = %+v", init)
	}
	select {
	case <-initialized:
	case <-time.After(2 * time.Second):
		t.Fatal("notifications/initialized was not sent")
	}
	tools, err := conn.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0].Name != "first" || tools[1].Name != "second" {
		t.Fatalf("tools = %+v", tools)
	}
	result, err := conn.CallTool(ctx, "first", json.RawMessage(`{}`))
	if err != nil || len(result.Content) != 1 || result.Content[0].Text != "ok" {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
}

func TestConnCallToolPropagatesJSONRPCError(t *testing.T) {
	conn := newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		msg, err := ReadMessage(r)
		if err != nil {
			return
		}
		writeLine(w, NewError(msg.ID, CodeInvalidParams, "tool is blocked"))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := conn.CallTool(ctx, "blocked_tool", nil)
	if err == nil || !strings.Contains(err.Error(), "tool is blocked") {
		t.Fatalf("CallTool error = %v", err)
	}
}

func TestConnCallTimesOutAndCleansPending(t *testing.T) {
	conn := newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		for {
			if _, err := ReadMessage(r); err != nil {
				return
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := conn.Call(ctx, "never", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	conn.mu.Lock()
	pending := len(conn.pending)
	conn.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pending requests leaked: %d", pending)
	}
}

func TestConnRejectsUnsupportedServerRequest(t *testing.T) {
	reply := make(chan *Message, 1)
	newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		writeLine(w, map[string]any{
			"jsonrpc": "2.0", "id": 99, "method": "sampling/createMessage", "params": map[string]any{},
		})
		msg, err := ReadMessage(r)
		if err == nil {
			reply <- msg
		}
	})
	select {
	case msg := <-reply:
		if msg.Error == nil || msg.Error.Code != CodeMethodNotFound {
			t.Fatalf("reply = %+v, want method not found", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no reply to server request")
	}
}

func TestConnServerRequestHandlerAndNotification(t *testing.T) {
	send := make(chan struct{})
	reply := make(chan *Message, 1)
	note := make(chan string, 1)

	conn := newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		<-send
		writeLine(w, map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
		writeLine(w, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "roots/list"})
		msg, err := ReadMessage(r)
		if err == nil {
			reply <- msg
		}
	})
	conn.SetNotificationHandler(func(msg *Message) {
		note <- msg.Method
	})
	conn.SetRequestHandler(func(msg *Message) *Message {
		resp, err := NewResult(msg.ID, map[string]any{"roots": []any{}})
		if err != nil {
			return NewError(msg.ID, CodeInternalError, err.Error())
		}
		return resp
	})
	close(send)

	select {
	case method := <-note:
		if method != "notifications/tools/list_changed" {
			t.Fatalf("notification = %q", method)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notification handler not called")
	}
	select {
	case msg := <-reply:
		if msg.Error != nil || len(msg.Result) == 0 {
			t.Fatalf("roots reply = %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no reply to roots request")
	}
}

func TestConnCloseReleasesCall(t *testing.T) {
	conn := newPipeConn(t, func(r *bufio.Reader, w *bufio.Writer) {
		for {
			if _, err := ReadMessage(r); err != nil {
				return
			}
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := conn.Call(context.Background(), "blocked", nil)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	conn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Call returned nil error after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Call did not return after Close")
	}
}

func TestReadMessageFramingErrors(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"blank lines skipped", "\n  \n{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n", ""},
		{"bad json", "{nope}\n", "decode"},
		{"wrong version", "{\"jsonrpc\":\"1.0\",\"id\":1}\n", "unsupported jsonrpc version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := ReadMessage(bufio.NewReaderSize(bytes.NewBufferString(tc.in), 64<<10))
			if tc.want == "" {
				if err != nil || msg == nil || msg.Method != "ping" {
					t.Fatalf("msg=%+v err=%v", msg, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
