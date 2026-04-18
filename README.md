# c-sweet

A local terminal dashboard for supervising coding agents.

Instead of flipping between many agent terminals, `c-sweet` watches them for you and shows one compact view: what's running, what it's doing, what changed, and what needs attention.

The dashboard groups sessions by task when present, otherwise by repo.

## What it watches

- **Managed sessions** you start through `csweet launch` (wrapped in a PTY)
- **Discovered sessions** it finds on your machine from local Codex and Claude state files

For each session it tracks terminal output, workspace file changes, and process liveness, then stores a rolling snapshot in a local SQLite database.

## Commands

```
csweet                                  # open the dashboard
csweet serve                            # run discovery in the background, no TUI
csweet launch [--task T] [--name N] ... # start an agent under observation
csweet status [--json]                  # print a snapshot
csweet discover                         # scan for local sessions
csweet paths                            # show config and state locations
```

## Install

```bash
./scripts/install.sh              # ~/bin on macOS, ~/.local/bin on Linux
./scripts/install.sh --prefix DIR # custom location
go install github.com/alessandro/csweet@latest
go build -o csweet .              # local build in the repo
```

## Local-only by default

No network calls unless you set `OPENROUTER_API_KEY`, which enables LLM-written status summaries.

**Reads:**
- `~/.claude/sessions/*.json`, `~/.claude/projects/**/*.jsonl`
- `~/.codex/state_5.sqlite` and live Codex rollout transcripts
- `pgrep`, `ps`, `lsof` for process info

**Writes:**
- macOS: `~/Library/Application Support/csweet/csweet.db`
- Linux: `$XDG_STATE_HOME/csweet/csweet.db` (or `~/.local/state/csweet/csweet.db`)

**Config lookup:** repo `.env`, then `~/Library/Application Support/csweet/config.env` (macOS) or `$XDG_CONFIG_HOME/csweet/config.env` (Linux). Override with `CSWEET_CONFIG_HOME` and `CSWEET_STATE_HOME`.

## Code layout

| File | Role |
|---|---|
| `main.go` | CLI dispatch |
| `launch.go` | agent registration, PTY, watchers, inference loop |
| `pty.go` | PTY wrapper |
| `watcher.go` | workspace file-change tracking |
| `inference.go` | OpenRouter summaries |
| `store.go` | SQLite schema and persistence |
| `dashboard.go` | Bubble Tea TUI |
| `status.go` | text / JSON status |
| `cleanup.go` | stale-agent detection |

Data model: an `agents` table holds the latest snapshot per agent; an `events` table is append-only history. The dashboard polls SQLite every few seconds.

## Status

Early prototype. Local-only, single binary, SQLite-backed. Not yet implemented: daemon / socket split, cross-agent overlap detection, deterministic rules-based inference, a control plane, git-aware snapshots.

The bet: external telemetry (PTY output, file changes, process state) is enough to tell whether an agent is making progress, stuck, or done — without privileged integrations.
