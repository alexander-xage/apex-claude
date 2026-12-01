#!/usr/bin/env python3
"""Persistent Claude peer driver using the official claude-agent-sdk Python SDK.

Protocol: newline-delimited JSON on stdin/stdout.
  init:  {"id":"init","type":"init","agent":"ops","repo":"/path","model":"...","system_instructions":"..."}
  chat:  {"id":"msg-1","type":"chat","prompt":"..."}
  close: {"id":"close","type":"close"}
"""

import asyncio
import json
import os
import sys


def write_resp(req_id: str, reply: str = "", error: str = "") -> None:
    payload = {"id": req_id}
    if error:
        payload["error"] = error
    else:
        payload["reply"] = reply
    sys.stdout.write(json.dumps(payload) + "\n")
    sys.stdout.flush()


async def read_line() -> str | None:
    line = await asyncio.to_thread(sys.stdin.readline)
    if not line:
        return None
    return line.strip()


def extract_text(message) -> str:
    """Extract text blocks from an AssistantMessage or ResultMessage."""
    content = getattr(message, "content", None)
    if isinstance(content, list):
        parts = []
        for block in content:
            text = getattr(block, "text", None)
            if isinstance(text, str):
                parts.append(text)
        if parts:
            return "".join(parts)
    result = getattr(message, "result", None)
    if isinstance(result, str):
        return result
    return ""


async def main() -> None:
    try:
        from claude_agent_sdk import ClaudeAgentOptions, ClaudeSDKClient
    except ImportError as exc:
        raw = await read_line()
        req_id = "init"
        if raw:
            try:
                req_id = json.loads(raw).get("id", "init")
            except json.JSONDecodeError:
                pass
        write_resp(
            req_id,
            error=(
                f"claude-agent-sdk is not installed ({exc}). "
                "Install it with: pip install claude-agent-sdk"
            ),
        )
        return

    raw_init = await read_line()
    if not raw_init:
        return
    init = json.loads(raw_init)
    req_id = init.get("id", "init")
    if init.get("type") != "init":
        write_resp(req_id, error="first message must be type=init")
        return

    repo = init.get("repo") or os.getcwd()
    opt_kwargs = {
        "cwd": repo,
        "system_prompt": init.get("system_instructions") or None,
    }
    if init.get("model"):
        opt_kwargs["model"] = init["model"]

    options = ClaudeAgentOptions(**opt_kwargs)

    try:
        async with ClaudeSDKClient(options=options) as client:
            write_resp(req_id, reply="ready")
            while True:
                raw = await read_line()
                if raw is None:
                    break
                if not raw:
                    continue
                req = json.loads(raw)
                rid = req.get("id", "")
                rtype = req.get("type", "")
                if rtype == "close":
                    write_resp(rid, reply="closed")
                    break
                if rtype != "chat":
                    write_resp(rid, error=f"unsupported request type: {rtype}")
                    continue
                try:
                    await client.query(req.get("prompt", ""))
                    chunks: list[str] = []
                    async for msg in client.receive_response():
                        txt = extract_text(msg)
                        if txt:
                            chunks.append(txt)
                    write_resp(rid, reply="\n".join(chunks).strip())
                except Exception as exc:  # noqa: BLE001
                    write_resp(rid, error=f"claude-agent-sdk query failed: {exc}")
    except Exception as exc:  # noqa: BLE001
        write_resp(req_id, error=f"failed to start ClaudeSDKClient: {exc}")


if __name__ == "__main__":
    asyncio.run(main())
