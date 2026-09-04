# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Build & Run

```bash
go build -o weclaw .          # Build binary
make dev                       # Hot reload via air
./weclaw start                 # Run daemon
./weclaw login                 # QR code login
./weclaw stop                  # Stop daemon
```

## Test

```bash
go test ./... -count=1 -race -v          # All tests with race detector (Linux/macOS, requires CGO)
go test ./... -count=1 -v                # All tests (Windows, no CGO)
go test ./messaging/ -run TestExtract    # Single test by pattern
```

## Architecture

WeClaw is a WeChat-to-AI bridge: receives WeChat messages via iLink long-poll, routes them to AI agents, sends replies back.

**Message flow:** `ilink/monitor` → `messaging/handler` → `agent/*` → `messaging/sender` → iLink API

### Agent System (agent/)

Three agent modes, all implementing the `Agent` interface:

- **ACP** (`acp_agent.go`) — Long-running subprocess via JSON-RPC stdio. Supports `MultiModalAgent` (images). Preferred mode.
- **CLI** (`cli_agent.go`) — Spawns new process per message. Agent-specific dispatch: `chatClaude` (stream-json + `--resume`), `chatCodex` (`codex exec`), `chatAntigravity` (`agy -p` + `--continue`). Supports `MultiModalAgent` via temp files (images saved to disk, referenced in prompt for CLI to read).
- **HTTP** (`http_agent.go`) — OpenAI-compatible Chat Completions API. Text-only.

`MultiModalAgent` interface extends `Agent` with `ChatWithContent()` for image support. ACP passes images as base64 via protocol; CLI saves images to temp files and references paths in prompt. HTTP agents auto-degrade images to `[用户发送了一张图片]` text via `describeMediaContent()` in handler.go.

### Agent Detection (config/detect.go)

Auto-discovers installed agents via `exec.LookPath`, with login shell fallback (`bash -lic`/`zsh -lic`) to find binaries managed by nvm/mise. Priority: Claude > Codex > Cursor > Kimi > Gemini > Antigravity > others. ACP preferred over CLI when both available. Antigravity (`agy`) is CLI-only — upstream does not yet support ACP (issue #31).

### Message Handler (messaging/handler.go)

Routes messages with command parsing: `@agent msg` or `/agent msg` sends to specific agent, `@a @b msg` broadcasts to multiple agents in parallel. Built-in commands: `/info`, `/help`, `/new`, `/cwd`. Message dedup via 5-minute ID tracking window.

### Reply Attachments (messaging/attachment.go)

Agent replies containing absolute file paths (bare lines or backtick-wrapped) are detected, validated against allowed roots (agent cwd + `~/.weclaw/workspace` + `allowed_roots` from config), and auto-sent as WeChat media messages.

### CDN (messaging/cdn.go)

WeChat media upload/download uses AES-128-ECB encryption with per-file keys.

## Config

File: `~/.weclaw/config.json`

Agent config fields: `type` (acp/cli/http), `command`, `args`, `model`, `system_prompt`, `env`, `cwd`, `aliases`, `allowed_roots` (extra directories for file sending). HTTP-only: `endpoint`, `api_key`, `headers`, `max_history`.

Env vars: `WECLAW_DEFAULT_AGENT`, `WECLAW_API_ADDR` (HTTP server, default 127.0.0.1:18011), `WECLAW_SAVE_DIR`.

## Cross-Platform

Platform-specific process management in `cmd/proc_unix.go` and `cmd/proc_windows.go`. CGO disabled for static builds. CI builds for darwin/linux/windows × amd64/arm64.
