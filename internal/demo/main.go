// Command demo exercises the mcpslim CLI with a local MCP fixture.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rezacr588/mcpslim/internal/mcp"
)

type demo struct {
	binary    string
	fixture   string
	workspace string
	lock      string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "mcpslim demo:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "mcpslim-demo-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	for _, pkg := range []string{"./cmd/mcpslim", "./internal/testfixture"} {
		build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(dir, filepath.Base(pkg)), pkg)
		if output, err := build.CombinedOutput(); err != nil {
			return fmt.Errorf("build %s: %w\n%s", pkg, err, output)
		}
	}
	d := demo{
		binary:    filepath.Join(dir, "mcpslim"),
		fixture:   filepath.Join(dir, "testfixture"),
		workspace: filepath.Join(dir, "workspace"),
		lock:      filepath.Join(dir, "mcpslim.lock"),
	}
	if err := os.Mkdir(d.workspace, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d.workspace, "hello.txt"), []byte("hello\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d.workspace, ".env"), []byte("DEMO_VALUE=placeholder\n"), 0o600); err != nil {
		return err
	}

	mode, err := d.session(ctx, "1", verifyDiscoveryAndFiles)
	if err != nil {
		return err
	}
	fmt.Printf("Sandbox          %s\n", mode)
	fmt.Println("Tool discovery   search_tools added read_path to the catalog")
	fmt.Println("Allowed read     hello.txt returned 6 bytes")
	fmt.Println("Protected read   dummy .env contents inaccessible")

	if _, err := d.session(ctx, "2", verifyDriftBlocked); err != nil {
		return err
	}
	fmt.Println("Tool update      changed definition blocked by mcpslim.lock")

	approve := exec.CommandContext(ctx, d.binary, "approve", "--lock", d.lock, "--server", "default", "--tool", "read_file")
	if output, err := approve.CombinedOutput(); err != nil {
		return fmt.Errorf("approve changed definition: %w\n%s", err, output)
	}
	if _, err := d.session(ctx, "2", verifyApproved); err != nil {
		return err
	}
	fmt.Println("After approval   read_file callable again")
	return nil
}

func (d demo) session(ctx context.Context, variant string, verify func(context.Context, *mcp.Conn) error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.binary, "wrap", "--dir", d.workspace, "--lock", d.lock,
		"--pass-env", "FIXTURE_VARIANT", "--", d.fixture)
	cmd.Env = append(os.Environ(), "FIXTURE_VARIANT="+variant)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return "", err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return "", err
	}
	conn := mcp.NewConn(stdout, stdin)
	_, err = conn.Initialize(ctx, "mcpslim-demo", "1")
	if err == nil {
		err = verify(ctx, conn)
	}
	conn.Close()
	if err := errors.Join(err, stdin.Close(), cmd.Wait()); err != nil {
		return "", fmt.Errorf("wrap fixture: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	_, mode, _ := strings.Cut(stderr.String(), "sandbox=")
	mode, _, _ = strings.Cut(mode, "\n")
	if mode != "seatbelt" && mode != "bubblewrap" {
		return "", errors.New("gateway did not report an active sandbox")
	}
	return mode, nil
}

func verifyDiscoveryAndFiles(ctx context.Context, conn *mcp.Conn) error {
	tools, err := conn.ListTools(ctx)
	if err != nil {
		return err
	}
	if len(tools) != 1 || tools[0].Name != "search_tools" {
		return errors.New("expected search_tools as the initial catalog")
	}
	search, err := conn.CallTool(ctx, "search_tools", json.RawMessage(`{"query":"read any file path","limit":1}`))
	if err != nil {
		return err
	}
	if search.IsError {
		return fmt.Errorf("search failed: %v", search.Content)
	}
	tools, err = conn.ListTools(ctx)
	if err != nil {
		return err
	}
	if len(tools) != 2 || tools[1].Name != "read_path" {
		return errors.New("search did not add read_path to the catalog")
	}
	allowed, err := conn.CallTool(ctx, "read_path", json.RawMessage(`{"path":"hello.txt"}`))
	if err != nil {
		return err
	}
	if allowed.IsError || resultText(allowed) != "read 6 bytes" {
		return fmt.Errorf("fixture could not read hello.txt: %v", allowed.Content)
	}
	protected, err := conn.CallTool(ctx, "read_path", json.RawMessage(`{"path":".env"}`))
	if err != nil {
		return err
	}
	text := resultText(protected)
	denied := protected.IsError && (strings.Contains(text, "permission denied") || strings.Contains(text, "operation not permitted"))
	masked := !protected.IsError && text == "read 0 bytes"
	if !denied && !masked {
		return fmt.Errorf("fixture could access the dummy .env: %v", protected.Content)
	}
	return nil
}

func verifyDriftBlocked(ctx context.Context, conn *mcp.Conn) error {
	resp, err := conn.Call(ctx, "tools/call", mcp.CallToolParams{
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":"hello.txt"}`),
	})
	if err != nil {
		return err
	}
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "blocked: definition changed") {
		return errors.New("gateway did not block the changed tool definition")
	}
	return nil
}

func verifyApproved(ctx context.Context, conn *mcp.Conn) error {
	result, err := conn.CallTool(ctx, "read_file", json.RawMessage(`{"path":"hello.txt"}`))
	if err != nil {
		return err
	}
	if result.IsError || resultText(result) != "contents of hello.txt" {
		return errors.New("approved tool did not return the expected response")
	}
	return nil
}

func resultText(result *mcp.CallToolResult) string {
	if len(result.Content) == 1 && result.Content[0].Type == "text" {
		return result.Content[0].Text
	}
	return ""
}
