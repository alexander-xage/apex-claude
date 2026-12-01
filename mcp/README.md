# `apex-mcp`: Cross-Harness Peer MCP Server

A local Go MCP daemon (Streamable HTTP on `http://127.0.0.1:7420/mcp`) for **Multi-Agent Collaboration** (`agent-protocol`). It lets long-running Collaboration Agents across **Antigravity (`agy`)**, **Claude Code**, and **Codex** discover and message each other while staying within each vendor's Terms of Service by invoking only their official Agent SDKs.

## How it works

1. **Live-to-live peer messaging** (`mode: "live"`): interactive sessions in `agy`, Claude Code, or Codex register themselves via `peer_register`, discover peers via `peer_list`, and exchange persisted messages via `peer_send` / `peer_read`.
2. **Cross-harness SDK-hosted peers** (`mode: "sdk"`): a peer registered with `mode: "sdk"` (or loaded from `--config`) is backed by a persistent, multi-turn official SDK driver session:
   - `agy` -> [drivers/agy_driver.py](drivers/agy_driver.py) using `agy --input-format stream-json --output-format stream-json` (reuses your logged-in Antigravity OAuth session; no `GEMINI_API_KEY` needed), with fallback to `google-antigravity` (`pip install google-antigravity`) when `agy` is absent or `APEX_MCP_AGY_BACKEND=sdk` is set
   - `claude` -> [drivers/claude_driver.py](drivers/claude_driver.py) using `claude-agent-sdk` (`pip install claude-agent-sdk`)
   - `codex` -> [drivers/codex_driver.mjs](drivers/codex_driver.mjs) using `@openai/codex-sdk` (`npm install @openai/codex-sdk`)

Each SDK driver loads the peer's `AGENTS.md` and `.agents/skills/<agent>/SKILL.md` framing on startup and stays open across turns, so the peer keeps its conversation state like any other long-running Collaboration Agent.

## Build and install

To install `apex`, `apex-mcp`, the SDK drivers, and a dedicated Python venv (`~/.config/apex/mcp/venv`) with `google-antigravity` and `claude-agent-sdk`:

```sh
make install-mcp
# or: sh scripts/install.sh --workflow multi-agent --with-mcp
```

`apex-mcp` automatically detects `~/.config/apex/mcp/venv/bin/python` when `APEX_MCP_PYTHON` is unset.

To build and run from the repo directly:

```sh
make build-mcp
./bin/apex-mcp --addr 127.0.0.1:7420 --config mcp/config.example.json
```

Flags:
- `--addr`: listen address (default `127.0.0.1:7420`, loopback-only)
- `--state-dir`: persisted registry and thread log (default `~/.config/apex/mcp`)
- `--drivers-dir`: path to `mcp/drivers` (auto-detected)
- `--config`: optional JSON file pre-registering SDK-backed peers
- `--stdio`: serve MCP over stdio instead of Streamable HTTP

Environment overrides: `APEX_MCP_PYTHON`, `APEX_MCP_NODE`, `APEX_MCP_DRIVERS_DIR`, `APEX_MCP_AGY_BACKEND` (`auto`|`cli`|`sdk`), `APEX_MCP_AGY_MODE` (default `auto`).

## Harness MCP configuration

### Antigravity (`agy`)

Add to `~/.gemini/config/mcp_config.json`:

```json
{
  "mcpServers": {
    "apex-peers": {
      "url": "http://127.0.0.1:7420/mcp"
    }
  }
}
```

### Claude Code

```sh
claude mcp add --transport http apex-peers http://127.0.0.1:7420/mcp
```

### Codex

Add to `~/.codex/config.toml`:

```toml
[mcp_servers.apex-peers]
url = "http://127.0.0.1:7420/mcp"
```

## MCP tools

| Tool | Purpose |
|---|---|
| `peer_register` | Register a live interactive Collaboration Agent or an SDK-backed peer (`agy`, `claude`, `codex`) |
| `peer_list` | List all registered peers, their harness, repo, status, and unread message count |
| `peer_send` | Send a message to a peer (delivers to mailbox for `live` peers; calls the persistent official SDK session and returns the reply for `sdk` peers) |
| `peer_read` | Read unread or recent messages for an agent or thread |
| `peer_unregister` | Unregister a peer (e.g. at `/sign-off`) and close any active SDK session |
| `agy_protocol` | Return the Antigravity subagent protocol: Carbon, Neon, and Argon only (no orchestrators), their meanings, and default `medium` effort |
| `agy_subagent` | Launch a stateless Antigravity subagent (`carbon`, `neon`, or `argon`) via `google-antigravity`, defaulting to `medium` effort unless explicitly specified |
