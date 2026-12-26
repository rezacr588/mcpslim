# mcpslim

[![CI](https://github.com/rezacr588/mcpslim/actions/workflows/ci.yml/badge.svg)](https://github.com/rezacr588/mcpslim/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/rezacr588/mcpslim.svg)](https://pkg.go.dev/github.com/rezacr588/mcpslim)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Status: alpha](https://img.shields.io/badge/status-alpha-orange.svg)](#status)

A single Go binary that sits between your AI coding client and your local MCP
servers. It loads tool schemas on demand and sandboxes the servers it spawns.

- **Load tools on demand.** Start with `search_tools` and load matching tool
  schemas mid-session.
- **Restrict local server processes.** Run stdio servers with macOS Seatbelt
  or Linux bubblewrap to protect selected credential paths.
- **Review changed tool definitions.** `mcpslim.lock` pins each tool's full
  definition (name, title, description, input schema, annotations, output schema
  and `_meta`) by hash and blocks changes until approved.

## Try the demo

![Animated output from make demo on macOS showing tool discovery, sandboxed reads, and schema approval](docs/demo.gif)

```bash
make demo
```

From a source checkout, this builds the CLI and a local MCP fixture in a
temporary directory. The demo verifies discovery, an allowed file read, a
protected dummy `.env`, and a tool definition change blocked until approval.
On Linux it requires `bwrap` and working user namespaces.

## Status

Alpha (`v0.2.x`). The gateway supports tools from local stdio MCP servers.

## Install

Download a prebuilt binary for macOS or Linux (arm64 or amd64) from the
[v0.2.0 release](https://github.com/rezacr588/mcpslim/releases/tag/v0.2.0).
Each archive has an entry in `checksums.txt`. You can also install with Go 1.23+.

```bash
go install github.com/rezacr588/mcpslim/cmd/mcpslim@v0.2.0
```

You can also build from a source checkout.

```bash
go build -o mcpslim ./cmd/mcpslim
```

## Quick start

Wrap one server by using this command in your MCP client's stdio configuration.
This example uses Node.js and the Filesystem MCP server. Install `bwrap` on Linux.

```bash
mcpslim wrap --all-tools --dir /path/to/workspace --lock /path/to/workspace/mcpslim.lock -- \
  npx -y @modelcontextprotocol/server-filesystem@2.4.1 .
```

Use an absolute path to `mcpslim` if your client launches with a different
`PATH`. For clients that refresh during a session, omit `--all-tools` to start
with `search_tools` and load schemas on demand.

### Verified clients

| Client | Result on macOS arm64 |
| --- | --- |
| Claude Code 2.1.334 | `--all-tools` listed the fixture tool and the client called it successfully. |
| Gemini CLI 0.46.0 | `--all-tools` listed the fixture tool and the client called it successfully. |
| MCP Inspector 2.13.0 | Lazy mode listed only `search_tools`. `--all-tools` listed all 16 Filesystem tools and `list_directory` succeeded. |

The coding clients used a local model stub. In lazy mode, their request
immediately after the search still contained only `search_tools`.

### Configure multiple servers

Write a config and run `mcpslim serve`. Set `router.allTools` to `true` to list
tools immediately.

```json
{
  "servers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem@2.4.1", "/path/to/workspace"],
      "dir": "/path/to/workspace"
    }
  },
  "router": { "topK": 5 }
}
```

```bash
mcpslim serve --config /path/to/mcpslim.json
```

Set `dir` to the workspace whose root `.env` files the sandbox should protect.
The sandbox uses the client's working directory when `dir` is omitted.

### Migrate an existing config

`mcpslim init` looks for Claude Code's project `.mcp.json`, Cursor's
`~/.cursor/mcp.json` and Gemini CLI's `~/.gemini/settings.json`. It previews
plain stdio servers eligible for migration into a shared mcpslim config.
Remote entries and entries with client-specific options remain in the client.
Migrated clients start the gateway with `--all-tools`.

```bash
mcpslim init            # dry run
mcpslim init --write
mcpslim init restore /path/to/config.mcpslim-backup-TIMESTAMP-SUFFIX
```

Use the backup path printed by `init --write`. Backups and generated configs
have owner-only permissions. Restore puts back the original file bytes and
backs up any intervening changes.

## How it works

```
MCP client
   │  MCP over stdio
   ▼
mcpslim
   ├── router    BM25 over tool name, description and schema → search_tools
   ├── lockfile  canonical SHA-256 pinning, drift blocking, approve
   ├── sandbox   Seatbelt profile / bubblewrap wrapper
   └── gateway   one session, multiple upstream servers
        │
        ▼
   sandboxed stdio servers
```

The client starts with one tool:

```
search_tools({"query": "read a file"})
→ Found 1 tool(s) for "read a file":
  - read_file (filesystem): Read the contents of a file from disk
```

mcpslim then sends `notifications/tools/list_changed`; the next `tools/list`
contains `read_file` with its real schema, and calls route to the owning
server.

### Measured effect

`go test -v ./internal/gateway -run '^TestSchemaTokenReduction$'` compares
initial catalog JSON with 30 fixture tools. The catalog decreases from
13,046 bytes to 439 bytes (96.6%). Model-token use depends on the client, its
own deferral settings and which tools the session loads.

### Commands

| Command | Purpose |
| --- | --- |
| `mcpslim wrap -- <cmd>` | Proxy one server, no config changes |
| `mcpslim serve` | Serve every configured upstream |
| `mcpslim init [--write]` | Discover and rewrite client configs |
| `mcpslim init restore <backup-file>` | Restore a client config from a backup |
| `mcpslim approve` | Accept a pinned schema change |
| `mcpslim doctor` | Check config, lockfile and sandbox readiness |
| `mcpslim version` | Build information |

### Flags

`serve` and `wrap` accept `--no-sandbox`, `--deny-network`, `--top-k`,
`--all-tools` and `--lock`. `serve` also accepts repeatable `--server name=command`.
`wrap --dir` sets the upstream's working directory and sandbox workspace.

Child processes inherit a short list of runtime variables such as `PATH`,
`HOME`, `TMPDIR` and locale. Use `mcpslim wrap --pass-env NAME -- <command>` to
pass an extra variable by name. For `serve`, set `passEnv` on the server entry
or set explicit values with its `env` map.

## Limitations

- **Sandbox scope.** Both backends apply a deny list to selected credential
  paths. Seatbelt denies reads of root workspace `.env` and `.env.*` files.
  Linux masks the matching paths present at startup.
- **Startup requires a working sandbox.** Linux needs `bwrap` and working user
  namespaces. Sandbox mode is reported on stderr after startup. `--no-sandbox`
  explicitly opts out for a trusted server.
- **Network is allowed by default** for first-run `npx`/`uvx` downloads. Use
  `--deny-network` for servers that are installed locally and can run offline.
- **Dynamic tool updates depend on the client.** Use `--all-tools` for clients
  that keep a fixed catalog.
- **Tools-only stdio.** Resources, prompts, sampling and remote HTTP transport
  are outside the current alpha's supported surface.

## Development

```bash
make test        # unit + integration tests
make race        # race detector
make build       # ./mcpslim
make lint        # go vet (golangci-lint in CI)
```

The test suite includes a real Seatbelt enforcement test on macOS and a
schema-drift test that runs the gateway twice against a mutated server.

See [NEXT-ACTIONS.md](docs/NEXT-ACTIONS.md), [CONTRIBUTING.md](CONTRIBUTING.md),
[SECURITY.md](SECURITY.md) and [docs/roadmap.md](docs/roadmap.md).

## License

MIT — see [LICENSE](LICENSE).
