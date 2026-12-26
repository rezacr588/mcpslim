package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/rezacr588/mcpslim/internal/mcp"
)

func fakeConn(t *testing.T, reply func(*mcp.Message) *mcp.Message) *mcp.Conn {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	conn := mcp.NewConn(s2cR, c2sW)
	go func() {
		defer func() { _ = s2cW.Close() }()
		r := bufio.NewReader(c2sR)
		for {
			msg, err := mcp.ReadMessage(r)
			if err != nil {
				return
			}
			if !msg.IsRequest() {
				continue
			}
			resp := reply(msg)
			if resp == nil {
				continue
			}
			raw, err := json.Marshal(resp)
			if err != nil {
				return
			}
			if _, err := s2cW.Write(append(raw, '\n')); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		conn.Close()
		_ = c2sW.Close()
		_ = c2sR.Close()
		_ = s2cR.Close()
	})
	return conn
}

func TestResultText(t *testing.T) {
	if got := resultText(&mcp.CallToolResult{Content: []mcp.Content{{Type: "text", Text: "hello"}}}); got != "hello" {
		t.Fatalf("resultText = %q", got)
	}
	if got := resultText(&mcp.CallToolResult{}); got != "" {
		t.Fatalf("empty resultText = %q", got)
	}
	if got := resultText(&mcp.CallToolResult{Content: []mcp.Content{{Type: "text", Text: "a"}, {Type: "text", Text: "b"}}}); got != "" {
		t.Fatalf("multi-content resultText = %q", got)
	}
	if got := resultText(&mcp.CallToolResult{Content: []mcp.Content{{Type: "image"}}}); got != "" {
		t.Fatalf("non-text resultText = %q", got)
	}
}

func TestVerifyDriftBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	blocked := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		return mcp.NewError(msg.ID, mcp.CodeInvalidParams, "tool read_file is blocked: definition changed")
	})
	if err := verifyDriftBlocked(ctx, blocked); err != nil {
		t.Fatalf("blocked tool rejected: %v", err)
	}

	allowed := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		resp, err := mcp.NewResult(msg.ID, mcp.TextResult("ok"))
		if err != nil {
			return mcp.NewError(msg.ID, mcp.CodeInternalError, err.Error())
		}
		return resp
	})
	if err := verifyDriftBlocked(ctx, allowed); err == nil {
		t.Fatal("unblocked tool was accepted")
	}

	other := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		return mcp.NewError(msg.ID, mcp.CodeInvalidParams, "unknown tool")
	})
	if err := verifyDriftBlocked(ctx, other); err == nil {
		t.Fatal("unrelated error accepted")
	}
}

func TestVerifyApproved(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ok := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		resp, err := mcp.NewResult(msg.ID, mcp.TextResult("contents of hello.txt"))
		if err != nil {
			return mcp.NewError(msg.ID, mcp.CodeInternalError, err.Error())
		}
		return resp
	})
	if err := verifyApproved(ctx, ok); err != nil {
		t.Fatalf("approved response rejected: %v", err)
	}

	broken := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		return mcp.NewError(msg.ID, mcp.CodeInvalidParams, "blocked")
	})
	if err := verifyApproved(ctx, broken); err == nil {
		t.Fatal("blocked response accepted")
	}
}

func TestVerifyDiscoveryErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	empty := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		var result any
		switch msg.Method {
		case "tools/list":
			result = map[string]any{"tools": []any{}}
		default:
			return mcp.NewError(msg.ID, mcp.CodeMethodNotFound, "nope")
		}
		resp, err := mcp.NewResult(msg.ID, result)
		if err != nil {
			return mcp.NewError(msg.ID, mcp.CodeInternalError, err.Error())
		}
		return resp
	})
	if err := verifyDiscoveryAndFiles(ctx, empty); err == nil || !strings.Contains(err.Error(), "initial catalog") {
		t.Fatalf("empty catalog error = %v", err)
	}

	// A server whose search reports an error.
	errSearch := fakeConn(t, func(msg *mcp.Message) *mcp.Message {
		if msg.Method == "tools/list" {
			resp, _ := mcp.NewResult(msg.ID, map[string]any{"tools": []map[string]any{{"name": "search_tools"}}})
			return resp
		}
		resp, _ := mcp.NewResult(msg.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": "failed"}},
			"isError": true,
		})
		return resp
	})
	if err := verifyDiscoveryAndFiles(ctx, errSearch); err == nil || !strings.Contains(err.Error(), "search failed") {
		t.Fatalf("search error = %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestSessionReportsFailure(t *testing.T) {
	d := demo{binary: "/nonexistent", lock: t.TempDir() + "/lock"}
	if _, err := d.session(context.Background(), "1", func(context.Context, *mcp.Conn) error { return nil }); err == nil {
		t.Fatal("session with missing binary succeeded")
	}
}
