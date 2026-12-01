#!/usr/bin/env python3
"""Persistent Antigravity (agy) peer driver.

Supports two official backends (selected via APEX_MCP_AGY_BACKEND=auto|cli|sdk):
  - cli (default when `agy` is on PATH):
    runs a persistent `agy --input-format stream-json --output-format stream-json`
    subprocess using the user's authenticated Antigravity OAuth session (no Gemini API key needed).
  - sdk (fallback when `agy` is not on PATH, or when APEX_MCP_AGY_BACKEND=sdk):
    uses the official `google-antigravity` Python SDK (requires GEMINI_API_KEY or Vertex AI auth).

Protocol: newline-delimited JSON on stdin/stdout.
  init:  {"id":"init","type":"init","agent":"dev","repo":"/path","model":"...","effort":"medium","system_instructions":"..."}
  chat:  {"id":"msg-1","type":"chat","prompt":"..."}
  close: {"id":"close","type":"close"}
"""

import asyncio
import json
import os
import re
import shutil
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


def has_sdk_api_auth() -> bool:
    if os.environ.get("GEMINI_API_KEY"):
        return True
    if os.environ.get("GOOGLE_GENAI_USE_VERTEXAI", "").lower() in ("true", "1"):
        return True
    if os.environ.get("GOOGLE_GENAI_USE_ENTERPRISE", "").lower() in ("true", "1"):
        return True
    return False


def resolve_cli_model(model_raw: str, effort: str) -> str:
    """Map Apex model aliases/display names to `agy --model` IDs."""
    raw = (model_raw or "").strip()
    if not raw:
        return ""
    norm = raw.lower()
    # Strip trailing effort suffix like "(medium)" from display names.
    m = re.match(r"^(.*?)\s*\((low|medium|high|xhigh|max)\)$", norm)
    if m:
        norm = m.group(1).strip()
        if not effort:
            effort = m.group(2).strip()
    eff = (effort or "medium").strip().lower()
    alias_base = {
        "carbon": "gemini-4-carbon",
        "gemini 4 carbon": "gemini-4-carbon",
        "neon": "gemini-4-neon",
        "gemini 4 neon": "gemini-4-neon",
        # `agy models` exposes gemini-4-hydrogen-* as the deep non-orchestrator tier.
        "argon": "gemini-4-hydrogen",
        "gemini 4 argon": "gemini-4-hydrogen",
        "hydrogen": "gemini-4-hydrogen",
        "gemini 4 hydrogen": "gemini-4-hydrogen",
    }
    if norm in alias_base:
        return f"{alias_base[norm]}-{eff}"
    return raw


def resolve_sdk_model(model_raw: str) -> str:
    """Map Apex model aliases/display names to Gemini API / SDK model names."""
    raw = (model_raw or "").strip()
    if not raw:
        return ""
    norm = re.sub(r"\s*\((low|medium|high|xhigh|max)\)$", "", raw.lower()).strip()
    alias_map = {
        "carbon": "gemini-4-carbon",
        "gemini 4 carbon": "gemini-4-carbon",
        "neon": "gemini-4-neon",
        "gemini 4 neon": "gemini-4-neon",
        "argon": "gemini-4-hydrogen",
        "gemini 4 argon": "gemini-4-hydrogen",
        "hydrogen": "gemini-4-hydrogen",
        "gemini 4 hydrogen": "gemini-4-hydrogen",
    }
    return alias_map.get(norm, raw)


async def run_cli_backend(init: dict, req_id: str, agy_bin: str) -> None:
    repo = init.get("repo") or ""
    effort = (init.get("effort") or "medium").strip().lower()
    cli_model = resolve_cli_model(init.get("model") or "", effort)
    mode = (os.environ.get("APEX_MCP_AGY_MODE") or "auto").strip()
    system_instructions = (init.get("system_instructions") or "").strip()

    cmd = [
        agy_bin,
        "--input-format",
        "stream-json",
        "--output-format",
        "stream-json",
    ]
    if cli_model:
        cmd.extend(["--model", cli_model])
    if effort in ("low", "medium", "high", "xhigh", "max"):
        cmd.extend(["--effort", effort])
    if mode:
        cmd.extend(["--mode", mode])

    stderr_lines: list[str] = []

    async def drain_stderr(stream: asyncio.StreamReader) -> None:
        while True:
            raw_err = await stream.readline()
            if not raw_err:
                break
            line = raw_err.decode("utf-8", errors="replace").rstrip()
            stderr_lines.append(line)
            if len(stderr_lines) > 80:
                del stderr_lines[: len(stderr_lines) - 80]

    try:
        proc = await asyncio.create_subprocess_exec(
            *cmd,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=repo or None,
        )
    except Exception as exc:  # noqa: BLE001
        write_resp(req_id, error=f"failed to start agy CLI ({agy_bin}): {exc}")
        return

    assert proc.stdin is not None
    assert proc.stdout is not None
    assert proc.stderr is not None
    stderr_task = asyncio.create_task(drain_stderr(proc.stderr))

    write_resp(req_id, reply="ready")
    first_turn = True

    try:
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

            prompt = req.get("prompt", "")
            if first_turn and system_instructions:
                prompt = f"{system_instructions}\n\n---\n\n{prompt}"
                first_turn = False

            if proc.returncode is not None:
                tail = "\n".join(stderr_lines[-20:])
                write_resp(
                    rid,
                    error=f"agy CLI exited early (code {proc.returncode}): {tail}",
                )
                break

            turn_payload = json.dumps(
                {"event": "user", "message": {"content": prompt}}
            )
            try:
                proc.stdin.write((turn_payload + "\n").encode("utf-8"))
                await proc.stdin.drain()
            except Exception as exc:  # noqa: BLE001
                tail = "\n".join(stderr_lines[-20:])
                write_resp(rid, error=f"write to agy CLI failed: {exc} ({tail})")
                break

            chunks: list[str] = []
            final_reply: str | None = None
            turn_error: str | None = None

            while True:
                raw_out = await proc.stdout.readline()
                if not raw_out:
                    tail = "\n".join(stderr_lines[-20:])
                    turn_error = f"agy CLI exited mid-turn: {tail}"
                    break
                line = raw_out.decode("utf-8", errors="replace").strip()
                if not line:
                    continue
                try:
                    ev = json.loads(line)
                except json.JSONDecodeError:
                    continue

                ev_type = ev.get("event")
                if ev_type == "step_update":
                    su = ev.get("step_update") or {}
                    delta = su.get("text_delta")
                    if isinstance(delta, str) and delta:
                        chunks.append(delta)
                elif ev_type == "result":
                    res = ev.get("result") or {}
                    status = str(res.get("status") or "").upper()
                    if status and status != "SUCCESS":
                        err_msg = res.get("error") or res.get("message") or status
                        turn_error = f"agy turn failed ({status}): {err_msg}"
                    else:
                        resp_text = res.get("response")
                        if isinstance(resp_text, str) and resp_text.strip():
                            final_reply = resp_text.strip()
                        else:
                            final_reply = "".join(chunks).strip()
                    break
                elif ev_type == "error":
                    turn_error = f"agy CLI error: {ev.get('error') or ev}"
                    break

            if turn_error:
                write_resp(rid, error=turn_error)
            else:
                write_resp(rid, reply=final_reply or "")
    finally:
        try:
            proc.stdin.close()
        except Exception:  # noqa: BLE001
            pass
        if proc.returncode is None:
            proc.terminate()
            try:
                await asyncio.wait_for(proc.wait(), timeout=3.0)
            except asyncio.TimeoutError:
                proc.kill()
                await proc.wait()
        stderr_task.cancel()
        try:
            await stderr_task
        except asyncio.CancelledError:
            pass


async def run_sdk_backend(init: dict, req_id: str) -> None:
    try:
        from google.antigravity import Agent, CapabilitiesConfig, LocalAgentConfig
    except ImportError as exc:
        write_resp(
            req_id,
            error=(
                f"google-antigravity SDK is not installed ({exc}). "
                "Install it with: pip install google-antigravity"
            ),
        )
        return

    repo = init.get("repo") or ""
    if repo:
        os.chdir(repo)

    model_name = resolve_sdk_model(init.get("model") or "")
    kwargs = {
        "system_instructions": init.get("system_instructions") or "",
        "capabilities": CapabilitiesConfig(),
    }
    if model_name:
        kwargs["model"] = model_name

    try:
        config = LocalAgentConfig(**kwargs)
    except TypeError:
        kwargs.pop("model", None)
        config = LocalAgentConfig(**kwargs)

    try:
        async with Agent(config) as agent:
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
                    response = await agent.chat(req.get("prompt", ""))
                    chunks: list[str] = []
                    async for token in response:
                        chunks.append(str(token))
                    write_resp(rid, reply="".join(chunks).strip())
                except Exception as exc:  # noqa: BLE001
                    write_resp(rid, error=f"agy agent.chat failed: {exc}")
    except Exception as exc:  # noqa: BLE001
        write_resp(req_id, error=f"failed to start google-antigravity Agent: {exc}")


async def main() -> None:
    raw_init = await read_line()
    if not raw_init:
        return
    init = json.loads(raw_init)
    req_id = init.get("id", "init")
    if init.get("type") != "init":
        write_resp(req_id, error="first message must be type=init")
        return

    backend = (os.environ.get("APEX_MCP_AGY_BACKEND") or "auto").strip().lower()
    agy_bin = shutil.which(os.environ.get("APEX_MCP_AGY_BIN") or "agy")

    if backend == "cli":
        if not agy_bin:
            write_resp(
                req_id,
                error="APEX_MCP_AGY_BACKEND=cli requested, but `agy` is not on PATH",
            )
            return
        await run_cli_backend(init, req_id, agy_bin)
        return

    if backend == "sdk":
        await run_sdk_backend(init, req_id)
        return

    # auto: prefer the authenticated `agy` CLI OAuth session whenever `agy` is on PATH
    # (no GEMINI_API_KEY needed). Fall back to `google-antigravity` SDK when `agy` is absent.
    if agy_bin:
        await run_cli_backend(init, req_id, agy_bin)
    elif has_sdk_api_auth():
        await run_sdk_backend(init, req_id)
    else:
        write_resp(
            req_id,
            error=(
                "Antigravity backend unavailable: neither `agy` CLI (for OAuth login) "
                "nor GEMINI_API_KEY / Vertex AI credentials (for google-antigravity SDK) were found."
            ),
        )


if __name__ == "__main__":
    asyncio.run(main())
