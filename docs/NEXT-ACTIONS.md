# Next actions — mcpslim

`v0.1.0` shipped on 2026-11-26. The current 30-tool fixture measures a 96.6%
reduction in initial tool catalog JSON. See [the claims ledger](claims.md)
for evidence and benchmark scope.

## P0 — before asking for stars

| # | Action | Acceptance criteria | Why |
| --- | --- | --- | --- |
| 1 | **Session ROI receipt.** On session close, print one stderr line with estimated prompt tokens saved, hydration count, drift blocks and sandbox denials. | `mcpslim: saved ~X prompt tokens (-Y%) \| hydrated N tools \| 0 drift alerts \| 1 sandbox denial`. Integration test asserts the line after a wrapped session. Methodology for the token estimate in `docs/claims.md`. | It is the viral loop in the proposal. Every user gets something worth screenshotting. |
| 2 | **Reproducible demo.** `make demo` verifies discovery, sandboxed reads, and schema approval. | [The animated output](demo.gif) is visible in the README. The live demo passed with Seatbelt and bubblewrap. | Readers can see the behavior and reproduce it with a local fixture. |
| 3 | **Reproducible benchmark command.** Turn `TestSchemaTokenReduction` into `mcpslim bench` over 10 real public MCP servers. | `make bench` writes `docs/benchmarks.md`: per-server tool count, baseline/exposed tokens, % saved, p50/p99 routing overhead, commit hash. `docs/claims.md` moves the relevant rows to *measured*. | A named, reproducible number survives HN scrutiny; an uncited percentage does not. |
| 4 | **Client compatibility matrix.** Run `mcpslim wrap` under Claude Code, OpenCode, Gemini CLI and Cursor. | Record which client versions refresh the tool list during a turn and which work with `--all-tools`. | Users can choose a mode supported by their client. |

## P1 — launch sequence (48 hours after P0)

| # | Action | Acceptance criteria |
| --- | --- | --- |
| 5 | **Show HN.** Weekday morning ET. Title: "Show HN: mcpslim – load MCP tools on demand and sandbox local MCP servers". | Draft in `docs/launch/hn.md`: architecture, measured numbers, explicit caveats (prompt-cache invalidation, deny-list sandbox, `bwrap` needed), one question about `list_changed` support. First three hours reserved for replies. |
| 6 | **Cross-posts.** `r/ClaudeAI`, `r/golang`, `r/cursor`, Lobsters, DEV, one X thread with the GIF, one LinkedIn post framed as a systems-engineering artifact. | Each post links to the same release and uses the measured numbers only. No uncited statistics. |
| 7 | **Directory PRs.** One PR each to `punkpeye/awesome-mcp-servers`, `avelino/awesome-go`, `subinium/awesome-claude-code`, plus Glama / PulseMCP registry listings. | One factual sentence per entry, alphabetical placement, affiliation disclosed where required. Track status in `docs/launch/directories.md`. |
| 8 | **Maintainer outreach.** ~20 authors of popular MCP servers: "your server runs behind mcpslim, here are the measurements, any feedback?" | No star requests. Log responses and compatibility findings in `docs/clients.md`. |

## P2 — product hardening (parallel with P1)

| # | Action | Acceptance criteria |
| --- | --- | --- |
| 9 | **Default-deny Seatbelt profile** behind `--strict-sandbox`, with an explicit allowlist for dyld, sockets and the workspace. | Real test proves an unlisted path is denied; existing deny-list stays the default until the strict profile passes the fixture suite. |
| 10 | **Native Linux Landlock** path when kernel ≥5.13, with bubblewrap fallback and a clear warning when neither works. | CI on Ubuntu exercises the fallback; a Linux test proves a credential path is denied. |
| 11 | **`mcpslim init restore`.** Included in `v0.1.1`. | The migration test checks preserved entries, private backups and byte-identical restore. |
| 12 | **Collision and refresh tests.** Two servers exposing the same tool name; an upstream `list_changed` causing re-index and drift block. | Tests in `internal/gateway`, `-race` clean. |
| 13 | **Prompt-cache measurement.** Compare cache-adjusted cost with and without hydration on a real client. | Result recorded in `docs/claims.md`; hydration disabled by default if it loses. |

## P3 — release and ops

| # | Action | Acceptance criteria |
| --- | --- | --- |
| 14 | **Homebrew tap.** Create `rezacr588/homebrew-tap`, uncomment `brews:` in `.goreleaser.yaml`, add `HOMEBREW_TAP_GITHUB_TOKEN`. | `brew install rezacr588/tap/mcpslim` works from a clean machine. |
| 15 | **Triage Dependabot PRs.** Rebase/merge or close the open action bumps; they currently fail lint because their base predates the errcheck fixes. | Green checks on `main` and all open PRs. |
| 16 | **`v0.1.1` pilot release.** Package the demo, migration fixes, sandbox startup changes, and `--all-tools` after the `main` checks pass. | GoReleaser publishes the macOS and Linux archives and checksums. Test the published install before sharing. |
| 17 | **Weekly metric check.** Stars, releases/downloads, issues, PRs. | Recorded in `docs/launch/metrics.md`; 90-day targets stay honest (1,000 stars is a target, not a claim). |

## Order lock

`1 → 3 → 4 → 5 → 6/7/8`. Do not launch before the receipt, the GIF and the
real benchmark exist. Any change to prompt-facing behaviour or tool naming
requires re-running `TestSchemaTokenReduction` and the drift suite before the
launch post goes out.

Item 1 and item 3 are independent and should be done first, in parallel.
