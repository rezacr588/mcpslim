# Changelog

All notable changes are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.2.0] - 2026-12-26

### Added

- `mcpslim doctor` checks config validity, lockfile state (pending drift or
  unsupported versions) and sandbox backend availability.
- Strict config validation with `schemaVersion` (v1): unknown fields, invalid
  router/sandbox values and malformed server entries are rejected with the
  config path and field in the error.
- Fuzz targets for JSON-RPC framing, tool JSON, lockfile decoding and config
  decoding, plus a CI fuzz-smoke job.

### Fixed

- Give every exposed tool a unique global name across servers, with deterministic
  namespacing for collisions (including names that collide with a literal
  `server__tool` or `search_tools`), and route `tools/call` and `search_tools`
  to the owning upstream.
- Preserve the complete tool definition (`title`, `annotations`, `outputSchema`,
  `_meta` and unknown fields) when listing tools and when computing schema pins.
- Run upstream `notifications/tools/list_changed` refreshes off the connection
  read loop (and serialized per upstream), preventing a deadlock when refresh
  requests its own `tools/list` response.

### Changed

- Lockfile format **v2** hashes the complete tool definition. Version 1
  lockfiles are read, backed up to `<lockfile>.v1`, and upgraded without false
  drift when the legacy known-field hash still matches.
- New tools on an already pinned server are blocked as pending until
  `mcpslim approve`; removed tools are pruned.
- Lockfile saves take an exclusive `flock` and merge concurrent changes, so
  parallel sessions keep each other's pins and approvals.
- Lockfile loader rejects unsupported format versions.
- `--top-k` must be between 1 and 20; configs are validated on `serve` startup.
- GitHub Actions are pinned by commit SHA to their latest majors and grouped
  for Dependabot updates.

## [0.1.1] - 2026-12-03

### Added

- Add `make demo` to verify discovery, sandboxed file access, and approval of a
  changed tool definition against the real CLI.
- Add `--all-tools` for clients that load or cache their own tool catalog.
- Add `wrap --dir` to set the upstream working directory and protected workspace.

### Changed

- Preserve remote and client-managed entries during `init --write`. Keep
  private backups and restore a client config with `mcpslim init restore`.
  Migrated clients start with `--all-tools` for compatibility.
- Require the selected sandbox at startup and report its mode on stderr.
- Use a small default environment for upstream processes. Allow additional
  variables with `wrap --pass-env` or a server's `passEnv` and `env` config.

## [0.1.0] - 2026-11-26

First working alpha.

### Added

- MCP stdio gateway: one client session, many upstream stdio servers,
  collision-safe tool names.
- BM25 tool router with a `search_tools` meta-tool and mid-session hydration
  through `notifications/tools/list_changed`.
- `mcpslim.lock` schema pinning: canonical SHA-256 hashes, drift blocking and
  `mcpslim approve`.
- OS sandbox: generated macOS Seatbelt profiles (symlink-resolved) and Linux
  bubblewrap wrappers; denies `~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.netrc`,
  `~/.config/gcloud` and workspace `.env`.
- CLI: `wrap`, `serve`, `init`, `approve`, `version`.
- `mcpslim init` discovery and rewrite for Claude project, Cursor and Gemini
  configs, with timestamped backups.
- Test suite: gateway round trip, hydration, schema drift, Seatbelt
  enforcement, config rewrite, and a token-reduction test (96.5% on 29 tools).

### Known limitations

- Deny-list sandbox rather than default-deny.
- Network allowed unless `--deny-network`.
- Tools only: resources, prompts and sampling are not proxied.
- Linux sandboxing requires `bwrap` and unprivileged user namespaces.
