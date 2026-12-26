package gateway

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rezacr588/mcpslim/internal/config"
	"github.com/rezacr588/mcpslim/internal/lockfile"
	"github.com/rezacr588/mcpslim/internal/mcp"
	"github.com/rezacr588/mcpslim/internal/router"
	"github.com/rezacr588/mcpslim/internal/sandbox"
)

const (
	searchToolName = "search_tools"
	callTimeout    = 120 * time.Second
	startTimeout   = 30 * time.Second
)

// Options configures a gateway session.
type Options struct {
	Config  *config.Config
	Version string
	In      io.Reader
	Out     io.Writer
	Log     io.Writer
}

// toolID identifies one tool on one upstream server. It is independent of
// the client-facing name, which can change when another server starts or
// refreshes.
type toolID struct {
	server string
	tool   string
}

type toolRef struct {
	up       *upstream
	original string
}

// Gateway multiplexes MCP servers behind one client connection.
type Gateway struct {
	cfg     *config.Config
	version string
	out     *mcp.Writer
	log     io.Writer
	lock    *lockfile.Lock

	mu        sync.Mutex
	lockMu    sync.Mutex
	servers   []*upstream
	byExposed map[string]toolRef
	reverse   map[toolID]string
	index     *router.Index
	hydrated  map[toolID]bool
}

type upstream struct {
	name  string
	conn  *mcp.Conn
	cmd   *exec.Cmd
	stdin io.Closer

	refreshMu sync.Mutex
	mu        sync.Mutex
	tools     []mcp.Tool
	blocked   map[string]string // upstream name -> reason
}

// Serve runs the gateway until the client disconnects or ctx is cancelled.
func Serve(ctx context.Context, opts Options) error {
	if opts.Log == nil {
		opts.Log = os.Stderr
	}
	if err := opts.Config.Validate(); err != nil {
		return err
	}
	g := &Gateway{
		cfg:       opts.Config,
		version:   opts.Version,
		out:       mcp.NewWriter(opts.Out),
		log:       opts.Log,
		byExposed: map[string]toolRef{},
		reverse:   map[toolID]string{},
		hydrated:  map[toolID]bool{},
	}
	lock, err := lockfile.Load(opts.Config.LockPath())
	if err != nil {
		return err
	}
	g.lock = lock

	if err := g.start(ctx); err != nil {
		g.close()
		return err
	}
	defer g.close()

	if err := g.saveLock(); err != nil {
		_, _ = fmt.Fprintf(g.log, "mcpslim: warning: could not write %s: %v\n", opts.Config.LockPath(), err)
	}
	return g.loop(ctx, opts.In)
}

func (g *Gateway) start(ctx context.Context) error {
	if len(g.cfg.Servers) == 0 {
		return errors.New("no upstream servers configured")
	}
	for _, name := range g.cfg.ServerNames() {
		if err := g.startServer(ctx, name, g.cfg.Servers[name]); err != nil {
			return fmt.Errorf("server %s: %w", name, err)
		}
	}
	g.rebuildIndex()
	return nil
}

func (g *Gateway) startServer(ctx context.Context, name string, sc config.Server) error {
	argv := append([]string{sc.Command}, sc.Args...)
	argv, mode, err := sandbox.Wrap(argv, sandbox.Policy{
		Enabled:     !g.cfg.Sandbox.Disabled,
		Workspace:   sc.Dir,
		DenyNetwork: g.cfg.Sandbox.DenyNetwork,
	})
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = sc.Dir
	cmd.Env = serverEnvironment(sc)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = &prefixWriter{w: g.log, prefix: "mcpslim[" + name + "]: "}
	if err := cmd.Start(); err != nil {
		return err
	}

	conn := mcp.NewConn(stdout, stdin)
	up := &upstream{name: name, conn: conn, cmd: cmd, stdin: stdin, blocked: map[string]string{}}
	conn.SetNotificationHandler(func(msg *mcp.Message) {
		if msg.Method != "notifications/tools/list_changed" {
			return
		}
		// Refresh sends tools/list on the same connection. Run it off the
		// connection read loop so its response can be read.
		go func() {
			if err := g.refresh(ctx, up); err != nil {
				_, _ = fmt.Fprintf(g.log, "mcpslim: %s: refresh failed: %v\n", name, err)
			}
		}()
	})

	initCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if _, err := conn.Initialize(initCtx, "mcpslim", g.version); err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("initialize: %w", err)
	}
	tools, err := conn.ListTools(initCtx)
	if err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("tools/list: %w", err)
	}
	drift, changed, err := g.checkLock(name, tools)
	if err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	if err := g.saveLockIfNeeded(changed); err != nil {
		_, _ = fmt.Fprintf(g.log, "mcpslim: warning: could not write lockfile: %v\n", err)
	}
	up.setTools(tools)
	for _, d := range drift {
		up.block(d.Tool, "definition changed, review and approve it with mcpslim approve --server and --tool")
		_, _ = fmt.Fprintf(g.log, "mcpslim: %s/%s schema changed and is blocked until approved\n", d.Server, d.Tool)
	}
	g.servers = append(g.servers, up)
	_, _ = fmt.Fprintf(g.log, "mcpslim: %s: sandbox=%s\n", name, mode)
	return nil
}

func serverEnvironment(server config.Server) []string {
	base := []string{"HOME", "PATH", "TMPDIR", "TMP", "TEMP", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE"}
	env := make([]string, 0, len(base)+len(server.PassEnv)+len(server.Env))
	for _, name := range append(base, server.PassEnv...) {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	// os/exec uses the last value for duplicate keys.
	for name, value := range server.Env {
		env = append(env, name+"="+value)
	}
	return env
}

func (g *Gateway) loop(ctx context.Context, in io.Reader) error {
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		msg, err := mcp.ReadMessage(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !msg.IsRequest() {
			continue
		}
		go g.handle(ctx, msg)
	}
}

func (g *Gateway) handle(ctx context.Context, req *mcp.Message) {
	var resp *mcp.Message
	switch req.Method {
	case "initialize":
		resp = g.initialize(req)
	case "ping":
		resp, _ = mcp.NewResult(req.ID, map[string]any{})
	case "tools/list":
		resp, _ = mcp.NewResult(req.ID, map[string]any{"tools": g.visibleTools()})
	case "tools/call":
		resp = g.callTool(ctx, req)
	case "resources/list":
		resp, _ = mcp.NewResult(req.ID, map[string]any{"resources": []any{}})
	case "prompts/list":
		resp, _ = mcp.NewResult(req.ID, map[string]any{"prompts": []any{}})
	case "shutdown":
		resp, _ = mcp.NewResult(req.ID, map[string]any{})
	default:
		resp = mcp.NewError(req.ID, mcp.CodeMethodNotFound, "method not found: "+req.Method)
	}
	if resp != nil {
		_ = g.out.Write(resp)
	}
}

func (g *Gateway) initialize(req *mcp.Message) *mcp.Message {
	var p mcp.InitializeParams
	_ = json.Unmarshal(req.Params, &p)
	version := p.ProtocolVersion
	if version == "" {
		version = mcp.ProtocolVersion
	}
	res := mcp.InitializeResult{
		ProtocolVersion: version,
		Capabilities:    mcp.Capabilities{Tools: &mcp.ListChanged{ListChanged: true}},
		ServerInfo:      mcp.ServerInfo{Name: "mcpslim", Version: g.version},
	}
	if !g.cfg.Router.AllTools {
		res.Instructions = "Tool schemas load on demand. Call search_tools with a capability description; matching tools appear in tools/list and become callable."
	}
	resp, err := mcp.NewResult(req.ID, res)
	if err != nil {
		return mcp.NewError(req.ID, mcp.CodeInternalError, err.Error())
	}
	return resp
}

func (g *Gateway) callTool(ctx context.Context, req *mcp.Message) *mcp.Message {
	var p mcp.CallToolParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return mcp.NewError(req.ID, mcp.CodeInvalidParams, "invalid tools/call params")
	}
	if p.Name == searchToolName && !g.cfg.Router.AllTools {
		return g.search(req)
	}

	g.mu.Lock()
	ref, ok := g.byExposed[p.Name]
	g.mu.Unlock()
	if !ok {
		return mcp.NewError(req.ID, mcp.CodeInvalidParams, "unknown tool: "+p.Name)
	}
	up, original := ref.up, ref.original
	if reason := up.blockedReason(original); reason != "" {
		return mcp.NewError(req.ID, mcp.CodeInvalidParams, fmt.Sprintf("tool %s is blocked: %s", p.Name, reason))
	}

	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := up.conn.Call(callCtx, "tools/call", mcp.CallToolParams{Name: original, Arguments: p.Arguments})
	if err != nil {
		return mcp.NewError(req.ID, mcp.CodeInternalError, err.Error())
	}
	if resp.Error != nil {
		return mcp.NewError(req.ID, resp.Error.Code, resp.Error.Message)
	}
	out, err := mcp.NewResult(req.ID, json.RawMessage(resp.Result))
	if err != nil {
		return mcp.NewError(req.ID, mcp.CodeInternalError, err.Error())
	}
	return out
}

func (g *Gateway) search(req *mcp.Message) *mcp.Message {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	_ = json.Unmarshal(req.Params, &args)
	// The client may nest arguments under "arguments" (MCP shape).
	var wrapper struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(args.Query) == 0 {
		if err := json.Unmarshal(req.Params, &wrapper); err == nil && len(wrapper.Arguments) > 0 {
			_ = json.Unmarshal(wrapper.Arguments, &args)
		}
	}
	if strings.TrimSpace(args.Query) == "" {
		return mcp.NewError(req.ID, mcp.CodeInvalidParams, "search_tools requires a non-empty query")
	}
	limit := args.Limit
	if limit <= 0 || limit > 20 {
		limit = g.cfg.Router.TopK
	}

	g.mu.Lock()
	hits := g.index.Search(args.Query, limit)
	type hitInfo struct {
		exposed string
		server  string
		desc    string
	}
	infos := make([]hitInfo, 0, len(hits))
	added := false
	for _, h := range hits {
		ref, ok := g.byExposed[h.ID]
		if !ok {
			continue
		}
		id := toolID{server: ref.up.name, tool: ref.original}
		if g.cfg.Router.HydrateEnabled() && !g.hydrated[id] {
			g.hydrated[id] = true
			added = true
		}
		infos = append(infos, hitInfo{exposed: h.ID, server: ref.up.name, desc: ref.up.description(ref.original)})
	}
	g.mu.Unlock()

	if added {
		if msg, err := mcp.NewNotification("notifications/tools/list_changed", nil); err == nil {
			_ = g.out.Write(msg)
		}
	}

	var b strings.Builder
	if len(infos) == 0 {
		_, _ = fmt.Fprintf(&b, "No tools matched %q. Try a broader capability description.", args.Query)
	} else {
		_, _ = fmt.Fprintf(&b, "Found %d tool(s) for %q:\n", len(infos), args.Query)
		for _, info := range infos {
			_, _ = fmt.Fprintf(&b, "- %s (%s): %s\n", info.exposed, info.server, truncate(info.desc, 180))
		}
		if g.cfg.Router.HydrateEnabled() {
			b.WriteString("These tools are now available in tools/list and can be called directly.")
		}
	}
	resp, err := mcp.NewResult(req.ID, mcp.TextResult(b.String()))
	if err != nil {
		return mcp.NewError(req.ID, mcp.CodeInternalError, err.Error())
	}
	return resp
}

func (g *Gateway) visibleTools() []mcp.Tool {
	g.mu.Lock()
	defer g.mu.Unlock()
	tools := []mcp.Tool{}
	if !g.cfg.Router.AllTools {
		tools = append(tools, searchTool(g.cfg.Router.TopK))
	}
	firstUpstream := len(tools)
	for _, up := range g.servers {
		for _, tool := range up.snapshot() {
			id := toolID{server: up.name, tool: tool.Name}
			exposed := g.reverse[id]
			if exposed == "" || (!g.cfg.Router.AllTools && !g.hydrated[id]) {
				continue
			}
			if up.blockedReason(tool.Name) != "" {
				continue
			}
			tool.Name = exposed
			tools = append(tools, tool)
		}
	}
	upstreamTools := tools[firstUpstream:]
	sort.Slice(upstreamTools, func(i, j int) bool { return upstreamTools[i].Name < upstreamTools[j].Name })
	return tools
}

func (g *Gateway) rebuildIndex() {
	g.mu.Lock()
	defer g.mu.Unlock()
	ix := router.New()
	g.byExposed = map[string]toolRef{}
	g.reverse = map[toolID]string{}
	names := assignExposedNames(g.servers)
	for _, up := range g.servers {
		for _, tool := range up.snapshot() {
			id := toolID{server: up.name, tool: tool.Name}
			exposed := names[id]
			if exposed == "" {
				continue
			}
			g.reverse[id] = exposed
			g.byExposed[exposed] = toolRef{up: up, original: tool.Name}
			if up.blockedReason(tool.Name) != "" {
				continue
			}
			ix.Add(exposed, tool.Name+" "+tool.Description+" "+schemaProperties(tool.InputSchema))
		}
	}
	g.index = ix
}

// assignExposedNames gives every tool across every server a unique,
// deterministic client-facing name. Unique tool names stay bare; collisions
// (across or within servers) are namespaced as server__tool, and any
// remaining conflict - including with a literal tool name or search_tools -
// gets a stable hash suffix. Sorted iteration makes the result independent of
// map order and server start order.
func assignExposedNames(servers []*upstream) map[toolID]string {
	type item struct {
		id   toolID
		bare string
	}
	counts := map[string]int{}
	var items []item
	seen := map[toolID]bool{}
	for _, up := range servers {
		for _, tool := range up.snapshot() {
			id := toolID{server: up.name, tool: tool.Name}
			if seen[id] {
				continue
			}
			seen[id] = true
			counts[tool.Name]++
			items = append(items, item{id: id, bare: tool.Name})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].id.server == items[j].id.server {
			return items[i].id.tool < items[j].id.tool
		}
		return items[i].id.server < items[j].id.server
	})
	taken := map[string]bool{searchToolName: true}
	names := make(map[toolID]string, len(items))
	for _, it := range items {
		candidate := it.bare
		if candidate == "" {
			candidate = it.id.server + "__"
		}
		if counts[it.bare] > 1 || taken[candidate] {
			candidate = namespaced(it.id)
			if taken[candidate] {
				sum := sha256.Sum256([]byte(it.id.server + "\x00" + it.id.tool))
				suffix := hex.EncodeToString(sum[:4])
				candidate = namespaced(it.id) + "__" + suffix
				for n := 2; taken[candidate]; n++ {
					candidate = namespaced(it.id) + "__" + suffix + fmt.Sprintf("_%d", n)
				}
			}
		}
		taken[candidate] = true
		names[it.id] = candidate
	}
	return names
}

func namespaced(id toolID) string {
	return id.server + "__" + id.tool
}

func (g *Gateway) refresh(ctx context.Context, up *upstream) error {
	up.refreshMu.Lock()
	defer up.refreshMu.Unlock()
	refreshCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	tools, err := up.conn.ListTools(refreshCtx)
	if err != nil {
		return err
	}
	drift, changed, err := g.checkLock(up.name, tools)
	if err != nil {
		return err
	}
	if err := g.saveLockIfNeeded(changed); err != nil {
		_, _ = fmt.Fprintf(g.log, "mcpslim: warning: could not write lockfile: %v\n", err)
	}
	up.setTools(tools)
	for _, d := range drift {
		up.block(d.Tool, "definition changed, review and approve it with mcpslim approve --server and --tool")
		_, _ = fmt.Fprintf(g.log, "mcpslim: %s/%s schema changed and is blocked until approved\n", d.Server, d.Tool)
	}
	g.rebuildIndex()
	if msg, err := mcp.NewNotification("notifications/tools/list_changed", nil); err == nil {
		_ = g.out.Write(msg)
	}
	return nil
}

func (g *Gateway) checkLock(server string, tools []mcp.Tool) ([]lockfile.Drift, bool, error) {
	g.lockMu.Lock()
	defer g.lockMu.Unlock()
	return g.lock.Check(server, tools)
}

func (g *Gateway) saveLock() error {
	g.lockMu.Lock()
	defer g.lockMu.Unlock()
	return g.lock.Save()
}

func (g *Gateway) saveLockIfNeeded(changed bool) error {
	g.lockMu.Lock()
	defer g.lockMu.Unlock()
	if !changed && !g.lock.NeedsSave() {
		return nil
	}
	return g.lock.Save()
}

func (g *Gateway) close() {
	for _, up := range g.servers {
		up.conn.Close()
		if up.stdin != nil {
			_ = up.stdin.Close()
		}
		if up.cmd != nil && up.cmd.Process != nil {
			_ = up.cmd.Process.Kill()
			_, _ = up.cmd.Process.Wait()
		}
	}
}

func searchTool(topK int) mcp.Tool {
	schema := fmt.Sprintf(`{"type":"object","properties":{"query":{"type":"string","description":"Capability to search for, for example 'read a file' or 'open a pull request'"},"limit":{"type":"integer","minimum":1,"maximum":20,"description":"Maximum results (default %d)"}},"required":["query"]}`, topK)
	return mcp.Tool{
		Name:        searchToolName,
		Description: "Search the MCP tools available in this session by capability. Matched tools become callable immediately.",
		InputSchema: json.RawMessage(schema),
	}
}

func schemaProperties(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var doc struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	names := make([]string, 0, len(doc.Properties))
	for name := range doc.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

type prefixWriter struct {
	w      io.Writer
	prefix string
	mu     sync.Mutex
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	text := strings.TrimRight(string(b), "\n")
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if _, err := fmt.Fprintln(p.w, p.prefix+line); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}

func (u *upstream) setTools(tools []mcp.Tool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	seen := make(map[string]bool, len(tools))
	unique := make([]mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		if seen[tool.Name] {
			continue
		}
		seen[tool.Name] = true
		unique = append(unique, tool)
	}
	u.tools = unique
	u.blocked = map[string]string{}
}

func (u *upstream) snapshot() []mcp.Tool {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]mcp.Tool, len(u.tools))
	copy(out, u.tools)
	return out
}

func (u *upstream) block(tool, reason string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.blocked[tool] = reason
}

func (u *upstream) blockedReason(tool string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.blocked[tool]
}

func (u *upstream) description(original string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, t := range u.tools {
		if t.Name == original {
			return t.Description
		}
	}
	return ""
}
