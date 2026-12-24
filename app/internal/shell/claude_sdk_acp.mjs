#!/usr/bin/env node
// ApexCode ACP v1 stdio bridge over @anthropic-ai/claude-agent-sdk.
// Managed by ApexCode — refreshed automatically when ApexCode launches a Claude session.

import { randomUUID } from 'node:crypto';
import readline from 'node:readline';

const BRIDGE_VERSION = '0.1.0';
if (process.argv.includes('--version') || process.argv.includes('-v')) {
  process.stdout.write(`claude-agent-sdk-acp ${BRIDGE_VERSION}\n`);
  process.exit(0);
}

// Defense-in-depth: never use ambient shell API key env vars unless ApexCode explicitly injected
// a user-configured account API key (marked via APEXCODE_EXPLICIT_API_KEY=1).
if (process.env.APEXCODE_EXPLICIT_API_KEY !== '1') {
  delete process.env.ANTHROPIC_API_KEY;
  delete process.env.ANTHROPIC_AUTH_TOKEN;
  delete process.env.CLAUDE_API_KEY;
}

const { query } = await import('@anthropic-ai/claude-agent-sdk');

const PROTOCOL_VERSION = 1;
const CODE_AUTH_REQUIRED = -32000;
const CODE_INVALID_PARAMS = -32602;
const CODE_METHOD_NOT_FOUND = -32601;
const CODE_INTERNAL_ERROR = -32603;

const AVAILABLE_MODES = [
  { id: 'bypassPermissions', name: 'Bypass Permissions', description: 'Bypass all permission checks (Turbo)' },
  { id: 'acceptEdits', name: 'Accept Edits', description: 'Auto-accept file edits' },
  { id: 'default', name: 'Default', description: 'Prompt for permissions' },
  { id: 'plan', name: 'Plan', description: 'Planning mode without edits' },
  { id: 'dontAsk', name: 'Dont Ask', description: 'Deny unapproved tools without prompting' },
];

const EFFORT_OPTIONS = [
  { value: 'low', name: 'Low' },
  { value: 'medium', name: 'Medium' },
  { value: 'high', name: 'High' },
  { value: 'xhigh', name: 'XHigh' },
  { value: 'max', name: 'Max' },
];

function buildConfigOptions(sess, discovered) {
  const availableModels = Array.isArray(discovered?.availableModels) ? discovered.availableModels : [];
  const seenModels = new Set();
  const modelOptions = [];
  for (const m of availableModels) {
    const value = String(m?.modelId ?? '').trim();
    if (!value || seenModels.has(value)) continue;
    seenModels.add(value);
    modelOptions.push({
      value,
      name: String(m?.name || value),
      ...(m?.description ? { description: String(m.description) } : {}),
    });
  }
  return [
    {
      id: 'model',
      name: 'Model',
      category: 'model',
      type: 'select',
      currentValue: sess.model || discovered?.currentModelId || '',
      options: modelOptions,
    },
    {
      id: 'thought_level',
      name: 'Thinking Level',
      category: 'thought_level',
      type: 'select',
      currentValue: sess.effort || 'medium',
      options: EFFORT_OPTIONS,
    },
    {
      id: 'mode',
      name: 'Mode',
      category: 'mode',
      type: 'select',
      currentValue: sess.permissionMode || 'bypassPermissions',
      options: AVAILABLE_MODES.map((m) => ({
        value: m.id,
        name: m.name,
        description: m.description,
      })),
    },
    {
      id: 'ultracode',
      name: 'Ultracode',
      category: 'ultracode',
      type: 'select',
      currentValue: sess.ultracode ? 'on' : 'off',
      options: [
        { value: 'off', name: 'Off' },
        { value: 'on', name: 'On' },
      ],
    },
  ];
}

/** @type {{ currentModelId: string, availableModels: { modelId: string, name: string, description?: string }[] } | null} */
let cachedModels = null;

function deriveModelLabel(m) {
  const desc = String(m?.description ?? '').trim();
  const display = String(m?.displayName ?? '').trim();
  const firstSegment = desc.split('·')[0]?.trim() ?? '';
  // e.g. displayName="Opus", description="Opus 5.5 · For complex work..." -> "Opus 5.5"
  if (firstSegment && display && firstSegment.toLowerCase().startsWith(display.toLowerCase()) && firstSegment.length <= 40) {
    return firstSegment;
  }
  return display || String(m?.resolvedModel || m?.value || '');
}

async function discoverSupportedModels(cwd) {
  if (cachedModels) return cachedModels;
  const abortController = new AbortController();
  let timer = null;
  let q = null;
  try {
    async function* neverYield() {
      await new Promise((_, reject) => {
        abortController.signal.addEventListener('abort', () => reject(new Error('probe-done')), { once: true });
      });
    }
    q = query({
      prompt: neverYield(),
      options: {
        cwd: cwd || process.cwd(),
        allowedTools: [],
        mcpServers: {},
        strictMcpConfig: true,
        abortController,
      },
    });
    const raw = await Promise.race([
      q.supportedModels(),
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('supportedModels timeout')), 15000);
      }),
    ]);
    let defaultResolved = '';
    /** @type {Map<string, { modelId: string, name: string, description?: string }>} */
    const byId = new Map();
    if (Array.isArray(raw)) {
      for (const m of raw) {
        if (!m || typeof m !== 'object') continue;
        const val = String(m.value ?? '').trim();
        const resolved = String(m.resolvedModel ?? '').trim();
        if (val === 'default') {
          if (resolved) defaultResolved = resolved;
          continue;
        }
        const modelId = resolved || val;
        if (!modelId || byId.has(modelId)) continue;
        byId.set(modelId, {
          modelId,
          name: deriveModelLabel(m),
          ...(m.description ? { description: String(m.description) } : {}),
        });
      }
      // If only a "default" row was returned, include it.
      if (byId.size === 0 && defaultResolved) {
        byId.set(defaultResolved, { modelId: defaultResolved, name: defaultResolved });
      }
    }
    const availableModels = Array.from(byId.values());
    const currentModelId = defaultResolved || availableModels[0]?.modelId || '';
    cachedModels = { currentModelId, availableModels };
    return cachedModels;
  } catch {
    return { currentModelId: '', availableModels: [] };
  } finally {
    if (timer) clearTimeout(timer);
    abortController.abort();
    try {
      q?.close?.();
    } catch {
      // ignore close errors
    }
  }
}

/** @type {Map<string, { id: string, sdkSessionId: string | null, cwd: string, mcpServers: Record<string, any>, permissionMode: string, model: string, effort: string, ultracode: boolean, ultracodeExplicit: boolean, discovered: { currentModelId: string, availableModels: { modelId: string, name: string, description?: string }[] } | null, abort: AbortController | null }>} */
const sessions = new Map();

function writeMsg(msg) {
  process.stdout.write(JSON.stringify(msg) + '\n');
}

function sendResult(id, result) {
  writeMsg({ jsonrpc: '2.0', id, result });
}

function sendError(id, code, message) {
  writeMsg({ jsonrpc: '2.0', id, error: { code, message } });
}

function sendUpdate(sessionId, update) {
  writeMsg({
    jsonrpc: '2.0',
    method: 'session/update',
    params: { sessionId, update },
  });
}

function convertMcpServers(list) {
  /** @type {Record<string, any>} */
  const out = {};
  if (!Array.isArray(list)) return out;
  for (const s of list) {
    if (!s || typeof s !== 'object' || !s.name) continue;
    if (s.type === 'http' || s.type === 'sse') {
      /** @type {Record<string, string>} */
      const headers = {};
      if (Array.isArray(s.headers)) {
        for (const h of s.headers) {
          if (h && h.name) headers[h.name] = String(h.value ?? '');
        }
      }
      out[s.name] = {
        type: s.type,
        url: String(s.url ?? ''),
        ...(Object.keys(headers).length > 0 ? { headers } : {}),
      };
    } else if (s.command) {
      /** @type {Record<string, string>} */
      const env = {};
      if (Array.isArray(s.env)) {
        for (const e of s.env) {
          if (e && e.name) env[e.name] = String(e.value ?? '');
        }
      }
      out[s.name] = {
        command: String(s.command),
        args: Array.isArray(s.args) ? s.args.map(String) : [],
        ...(Object.keys(env).length > 0 ? { env } : {}),
      };
    }
  }
  return out;
}

function extractPromptText(blocks) {
  if (!Array.isArray(blocks)) return '';
  const parts = [];
  for (const b of blocks) {
    if (!b || typeof b !== 'object') continue;
    if (b.type === 'text' && typeof b.text === 'string') {
      parts.push(b.text);
    } else if (b.type === 'resource' && b.resource && typeof b.resource.text === 'string') {
      parts.push(b.resource.text);
    }
  }
  return parts.join('\n').trim();
}

function isAuthError(err) {
  const msg = String(err?.message ?? err ?? '').toLowerCase();
  return (
    msg.includes('not logged in') ||
    msg.includes('authentication_failed') ||
    msg.includes('invalid api key') ||
    msg.includes('unauthorized') ||
    msg.includes('login') && msg.includes('claude')
  );
}

async function handlePrompt(id, params) {
  const sessionId = String(params?.sessionId ?? '');
  const sess = sessions.get(sessionId);
  if (!sess) {
    sendError(id, CODE_INVALID_PARAMS, `unknown sessionId: ${sessionId}`);
    return;
  }
  const promptText = extractPromptText(params?.prompt);
  if (!promptText) {
    sendResult(id, { stopReason: 'end_turn' });
    return;
  }

  const abortController = new AbortController();
  sess.abort = abortController;

  /** @type {Array<Record<string, any>>} */
  const pendingInputs = [];
  /** @type {((res: { value: any, done: boolean }) => void) | null} */
  let inputResolve = null;
  let inputClosed = false;

  const closeInput = () => {
    if (inputClosed) return;
    inputClosed = true;
    if (inputResolve) {
      const r = inputResolve;
      inputResolve = null;
      r({ value: undefined, done: true });
    }
  };

  const pushUserInput = (text) => {
    if (inputClosed || abortController.signal.aborted) return false;
    const msg = {
      type: 'user',
      message: { role: 'user', content: text },
      parent_tool_use_id: null,
      session_id: sess.sdkSessionId ?? '',
    };
    if (inputResolve) {
      const r = inputResolve;
      inputResolve = null;
      r({ value: msg, done: false });
    } else {
      pendingInputs.push(msg);
    }
    return true;
  };

  const promptStream = {
    [Symbol.asyncIterator]() {
      return {
        next() {
          if (pendingInputs.length > 0) {
            return Promise.resolve({ value: pendingInputs.shift(), done: false });
          }
          if (inputClosed) {
            return Promise.resolve({ value: undefined, done: true });
          }
          return new Promise((resolve) => {
            inputResolve = resolve;
          });
        },
        return() {
          closeInput();
          return Promise.resolve({ value: undefined, done: true });
        },
      };
    },
  };

  pushUserInput(promptText);
  sess.steerPush = pushUserInput;
  abortController.signal.addEventListener('abort', closeInput, { once: true });

  /** @type {Record<string, any>} */
  const options = {
    cwd: sess.cwd || process.cwd(),
    permissionMode: sess.permissionMode || 'bypassPermissions',
    allowDangerouslySkipPermissions: true,
    includePartialMessages: true,
    abortController,
  };
  if (sess.sdkSessionId) {
    options.resume = sess.sdkSessionId;
  }
  if (sess.model) {
    options.model = sess.model;
  }
  if (sess.effort) {
    options.effort = sess.effort;
  }
  if (sess.ultracode) {
    options.settings = { ...(options.settings ?? {}), ultracode: true };
  } else if (sess.ultracodeExplicit) {
    options.settings = { ...(options.settings ?? {}), ultracode: false };
  }
  if (Object.keys(sess.mcpServers).length > 0) {
    options.mcpServers = sess.mcpServers;
  }

  let streamedAnyText = false;
  let stopReason = 'end_turn';
  const seenTools = new Set();
  /** @type {Map<string, string>} */
  const taskIdToToolCallId = new Map();
  /** @type {Map<string, string[]>} */
  const subagentProgress = new Map();

  function appendSubagentLine(tcId, line) {
    const clean = String(line ?? '').trim();
    if (!clean) return '';
    let lines = subagentProgress.get(tcId);
    if (!lines) {
      lines = [];
      subagentProgress.set(tcId, lines);
    }
    if (lines[lines.length - 1] !== clean) {
      lines.push(clean);
      if (lines.length > 80) lines.splice(0, lines.length - 80);
    }
    return lines.join('\n');
  }

  let stream = null;
  try {
    stream = query({ prompt: promptStream, options });
    sess.activeStream = stream;
    for await (const msg of stream) {
      if (!msg || typeof msg !== 'object') continue;

      if (msg.type === 'system') {
        if (msg.subtype === 'init') {
          if (typeof msg.session_id === 'string' && msg.session_id) {
            sess.sdkSessionId = msg.session_id;
          }
        } else if (msg.subtype === 'task_started' && msg.task_id) {
          const linkedToolId = typeof msg.tool_use_id === 'string' && msg.tool_use_id ? msg.tool_use_id : '';
          const tcId = linkedToolId && seenTools.has(linkedToolId) ? linkedToolId : `task:${msg.task_id}`;
          taskIdToToolCallId.set(String(msg.task_id), tcId);
          if (!seenTools.has(tcId)) {
            seenTools.add(tcId);
            const label = String(msg.description || msg.task_type || 'subagent');
            sendUpdate(sessionId, {
              sessionUpdate: 'tool_call',
              toolCallId: tcId,
              title: `[subagent] ${label}`,
              kind: 'other',
              status: 'in_progress',
              rawInput: {
                taskId: msg.task_id,
                taskType: msg.task_type ?? 'subagent',
                description: msg.description ?? '',
                ...(msg.prompt ? { prompt: msg.prompt } : {}),
              },
            });
          } else {
            const logText = appendSubagentLine(tcId, `started (${msg.task_type || 'subagent'})`);
            sendUpdate(sessionId, {
              sessionUpdate: 'tool_call_update',
              toolCallId: tcId,
              status: 'in_progress',
              content: logText ? [{ type: 'text', text: logText }] : undefined,
            });
          }
        } else if (msg.subtype === 'task_progress' && msg.task_id) {
          const tcId = taskIdToToolCallId.get(String(msg.task_id)) || `task:${msg.task_id}`;
          const summary = String(msg.summary || msg.description || msg.last_tool_name || '');
          const logText = appendSubagentLine(tcId, summary ? `• ${summary}` : '');
          sendUpdate(sessionId, {
            sessionUpdate: 'tool_call_update',
            toolCallId: tcId,
            status: 'in_progress',
            content: logText ? [{ type: 'text', text: logText }] : undefined,
          });
        } else if (msg.subtype === 'task_notification' && msg.task_id) {
          const tcId = taskIdToToolCallId.get(String(msg.task_id)) || `task:${msg.task_id}`;
          const status = msg.status === 'failed' || msg.status === 'stopped' ? 'failed' : 'completed';
          const summary = String(msg.summary || '');
          const logText = appendSubagentLine(tcId, summary ? `[${status}] ${summary}` : `[${status}]`);
          sendUpdate(sessionId, {
            sessionUpdate: 'tool_call_update',
            toolCallId: tcId,
            status,
            content: logText ? [{ type: 'text', text: logText }] : undefined,
          });
        }
        continue;
      }

      if (msg.type === 'stream_event' && msg.event && typeof msg.event === 'object') {
        if (msg.parent_tool_use_id) {
          continue;
        }
        const ev = msg.event;
        if (ev.type === 'content_block_delta' && ev.delta) {
          if (ev.delta.type === 'text_delta' && typeof ev.delta.text === 'string' && ev.delta.text) {
            streamedAnyText = true;
            sendUpdate(sessionId, {
              sessionUpdate: 'agent_message_chunk',
              content: { type: 'text', text: ev.delta.text },
            });
          } else if (ev.delta.type === 'thinking_delta' && typeof ev.delta.thinking === 'string' && ev.delta.thinking) {
            sendUpdate(sessionId, {
              sessionUpdate: 'agent_thought_chunk',
              content: { type: 'text', text: ev.delta.thinking },
            });
          }
        }
        continue;
      }

      if (msg.type === 'assistant' && msg.message && Array.isArray(msg.message.content)) {
        const parentToolId = typeof msg.parent_tool_use_id === 'string' && msg.parent_tool_use_id ? msg.parent_tool_use_id : '';
        if (parentToolId) {
          // Route nested Claude subagent steps directly into its parent subagent tool call log.
          let updatedLog = '';
          for (const block of msg.message.content) {
            if (!block || typeof block !== 'object') continue;
            if (block.type === 'tool_use' && block.name) {
              const hint =
                block.input && typeof block.input === 'object'
                  ? String(block.input.description || block.input.file_path || block.input.path || block.input.pattern || block.input.command || '').slice(0, 120)
                  : '';
              updatedLog = appendSubagentLine(parentToolId, hint ? `• ${block.name}: ${hint}` : `• ${block.name}`);
            } else if (block.type === 'text' && typeof block.text === 'string' && block.text.trim()) {
              updatedLog = appendSubagentLine(parentToolId, block.text.trim().slice(0, 400));
            }
          }
          if (updatedLog) {
            sendUpdate(sessionId, {
              sessionUpdate: 'tool_call_update',
              toolCallId: parentToolId,
              status: 'in_progress',
              content: [{ type: 'text', text: updatedLog }],
            });
          }
          continue;
        }
        for (const block of msg.message.content) {
          if (!block || typeof block !== 'object') continue;
          if (block.type === 'text' && typeof block.text === 'string' && block.text && !streamedAnyText) {
            sendUpdate(sessionId, {
              sessionUpdate: 'agent_message_chunk',
              content: { type: 'text', text: block.text },
            });
          } else if (block.type === 'tool_use' && block.id) {
            if (!seenTools.has(block.id)) {
              seenTools.add(block.id);
              const toolName = String(block.name || 'tool');
              const isNativeSubagent = toolName === 'Agent' || toolName === 'Task';
              const desc =
                isNativeSubagent && block.input && typeof block.input === 'object'
                  ? String(block.input.description || block.input.subagent_type || '').trim()
                  : '';
              sendUpdate(sessionId, {
                sessionUpdate: 'tool_call',
                toolCallId: String(block.id),
                title: isNativeSubagent && desc ? `[subagent] ${desc}` : toolName,
                kind: 'other',
                status: 'in_progress',
                rawInput: block.input ?? {},
              });
            }
          }
        }
        continue;
      }

      if (msg.type === 'user' && msg.message && Array.isArray(msg.message.content)) {
        if (msg.parent_tool_use_id) {
          continue;
        }
        for (const block of msg.message.content) {
          if (!block || typeof block !== 'object') continue;
          if (block.type === 'tool_result' && block.tool_use_id) {
            const outputText =
              typeof block.content === 'string'
                ? block.content
                : Array.isArray(block.content)
                  ? block.content
                      .map((c) => (typeof c === 'string' ? c : c?.text ?? ''))
                      .filter(Boolean)
                      .join('\n')
                  : '';
            const prevLog = subagentProgress.get(String(block.tool_use_id));
            const combinedContent = [];
            if (prevLog && prevLog.length > 0) {
              combinedContent.push({ type: 'text', text: prevLog.join('\n') });
            }
            if (outputText) {
              combinedContent.push({ type: 'text', text: outputText });
            }
            sendUpdate(sessionId, {
              sessionUpdate: 'tool_call_update',
              toolCallId: String(block.tool_use_id),
              status: block.is_error ? 'failed' : 'completed',
              content: combinedContent.length > 0 ? combinedContent : undefined,
            });
          }
        }
        continue;
      }

      if (msg.type === 'result') {
        if (typeof msg.session_id === 'string' && msg.session_id) {
          sess.sdkSessionId = msg.session_id;
        }
        if (msg.usage && typeof msg.usage === 'object') {
          const used =
            Number(msg.usage.input_tokens ?? 0) +
            Number(msg.usage.cache_read_input_tokens ?? 0) +
            Number(msg.usage.cache_creation_input_tokens ?? 0) +
            Number(msg.usage.output_tokens ?? 0);
          if (used > 0) {
            sendUpdate(sessionId, {
              sessionUpdate: 'usage_update',
              used,
              size: 200000,
            });
          }
        }
        if (msg.is_error) {
          const errText =
            typeof msg.result === 'string' && msg.result
              ? msg.result
              : Array.isArray(msg.errors) && msg.errors.length > 0
                ? msg.errors.join('; ')
                : 'Claude Agent SDK turn failed';
          if (isAuthError(errText)) {
            sendError(id, CODE_AUTH_REQUIRED, errText);
            return;
          }
          sendUpdate(sessionId, {
            sessionUpdate: 'agent_message_chunk',
            content: { type: 'text', text: `\n[error] ${errText}\n` },
          });
        }
        if (pendingInputs.length === 0) {
          closeInput();
        }
      }
    }

    if (sess.interrupted || abortController.signal.aborted) {
      stopReason = 'cancelled';
    }
    sendResult(id, { stopReason });
  } catch (err) {
    if (sess.interrupted || abortController.signal.aborted) {
      sendResult(id, { stopReason: 'cancelled' });
      return;
    }
    if (isAuthError(err)) {
      sendError(id, CODE_AUTH_REQUIRED, String(err?.message ?? err));
      return;
    }
    sendError(id, CODE_INTERNAL_ERROR, String(err?.message ?? err));
  } finally {
    closeInput();
    sess.interrupted = false;
    if (sess.activeStream === stream) {
      sess.activeStream = null;
    }
    if (sess.steerPush === pushUserInput) {
      sess.steerPush = null;
    }
    if (sess.abort === abortController) {
      sess.abort = null;
    }
  }
}

async function handleMessage(line) {
  const trimmed = line.trim();
  if (!trimmed) return;
  let req;
  try {
    req = JSON.parse(trimmed);
  } catch {
    return;
  }
  const { id, method, params } = req;

  if (method === 'session/cancel') {
    const sess = sessions.get(String(params?.sessionId ?? ''));
    if (sess) {
      sess.interrupted = true;
      // Prefer Claude Agent SDK's graceful turn-level interrupt() to preserve session context;
      // fall back to AbortController.abort() if interrupt() is unavailable or fails.
      if (sess.activeStream && typeof sess.activeStream.interrupt === 'function') {
        void Promise.resolve(sess.activeStream.interrupt()).catch(() => {
          sess.abort?.abort();
        });
      } else if (sess.abort) {
        sess.abort.abort();
      }
    }
    return;
  }

  if (id === undefined || id === null) {
    return;
  }

  switch (method) {
    case 'initialize':
      sendResult(id, {
        protocolVersion: PROTOCOL_VERSION,
        agentCapabilities: {
          loadSession: true,
          mcpCapabilities: { http: true, sse: true },
          _meta: {
            steer: true,
            steering: { supported: true },
          },
        },
        agentInfo: {
          name: 'claude-agent-sdk-acp',
          version: '0.1.0',
        },
      });
      return;

    case 'session/new': {
      const sessionId = randomUUID();
      const cwd = String(params?.cwd ?? process.cwd());
      const mcpServers = convertMcpServers(params?.mcpServers);
      const model = String(process.env.ANTHROPIC_MODEL ?? '');
      const effort = String(process.env.CLAUDE_CODE_EFFORT_LEVEL ?? '');
      const ultracode = process.env.APEXCODE_CLAUDE_ULTRACODE === '1';
      const sess = {
        id: sessionId,
        sdkSessionId: null,
        cwd,
        mcpServers,
        permissionMode: 'bypassPermissions',
        model,
        effort,
        ultracode,
        ultracodeExplicit: false,
        discovered: null,
        abort: null,
      };
      sessions.set(sessionId, sess);
      const discovered = await discoverSupportedModels(cwd);
      sess.discovered = discovered;
      sendResult(id, {
        sessionId,
        modes: {
          currentModeId: 'bypassPermissions',
          availableModes: AVAILABLE_MODES,
        },
        models: {
          currentModelId: model || discovered.currentModelId,
          availableModels: discovered.availableModels,
        },
        configOptions: buildConfigOptions(sess, discovered),
      });
      return;
    }

    case 'session/load': {
      const sessionId = String(params?.sessionId ?? '').trim();
      if (!sessionId) {
        sendError(id, CODE_INVALID_PARAMS, 'session/load requires sessionId');
        return;
      }
      const cwd = String(params?.cwd ?? process.cwd());
      const mcpServers = convertMcpServers(params?.mcpServers);
      const model = String(process.env.ANTHROPIC_MODEL ?? '');
      const effort = String(process.env.CLAUDE_CODE_EFFORT_LEVEL ?? '');
      const ultracode = process.env.APEXCODE_CLAUDE_ULTRACODE === '1';
      const sess = {
        id: sessionId,
        sdkSessionId: sessionId,
        cwd,
        mcpServers,
        permissionMode: 'bypassPermissions',
        model,
        effort,
        ultracode,
        ultracodeExplicit: false,
        discovered: null,
        abort: null,
      };
      sessions.set(sessionId, sess);
      const discovered = await discoverSupportedModels(cwd);
      sess.discovered = discovered;
      sendResult(id, {
        sessionId,
        modes: {
          currentModeId: 'bypassPermissions',
          availableModes: AVAILABLE_MODES,
        },
        models: {
          currentModelId: model || discovered.currentModelId,
          availableModels: discovered.availableModels,
        },
        configOptions: buildConfigOptions(sess, discovered),
      });
      return;
    }

    case 'session/set_mode': {
      const sess = sessions.get(String(params?.sessionId ?? ''));
      if (!sess) {
        sendError(id, CODE_INVALID_PARAMS, 'unknown sessionId');
        return;
      }
      const modeId = String(params?.modeId ?? '').trim();
      if (modeId) {
        sess.permissionMode = modeId;
      }
      sendResult(id, {});
      return;
    }

    case 'session/set_model': {
      const sess = sessions.get(String(params?.sessionId ?? ''));
      if (!sess) {
        sendError(id, CODE_INVALID_PARAMS, 'unknown sessionId');
        return;
      }
      const modelId = String(params?.modelId ?? '').trim();
      if (modelId) {
        sess.model = modelId;
      }
      sendResult(id, {});
      return;
    }

    case 'session/set_config_option': {
      const sess = sessions.get(String(params?.sessionId ?? ''));
      if (!sess) {
        sendError(id, CODE_INVALID_PARAMS, 'unknown sessionId');
        return;
      }
      const configId = String(params?.configId ?? '').trim().toLowerCase();
      const value = String(params?.value ?? '').trim();
      if (!configId) {
        sendError(id, CODE_INVALID_PARAMS, 'session/set_config_option requires configId');
        return;
      }
      if (configId === 'model') {
        if (value) sess.model = value;
      } else if (configId === 'thought_level' || configId === 'effort') {
        if (value) sess.effort = value;
      } else if (configId === 'mode') {
        if (value) sess.permissionMode = value;
      } else if (configId === 'ultracode') {
        sess.ultracode = ['on', 'true', '1', 'yes'].includes(value.toLowerCase());
        sess.ultracodeExplicit = true;
      }
      const discovered = cachedModels || sess.discovered || { currentModelId: '', availableModels: [] };
      sendResult(id, { configOptions: buildConfigOptions(sess, discovered) });
      return;
    }

    case 'session/prompt':
      // Run prompt asynchronously so session/cancel and session/steer can still be read on stdin.
      void handlePrompt(id, params);
      return;

    case '_session/steering':
    case 'session/steer': {
      const sessionId = String(params?.sessionId ?? '');
      const sess = sessions.get(sessionId);
      if (!sess) {
        sendError(id, CODE_INVALID_PARAMS, `unknown sessionId: ${sessionId}`);
        return;
      }
      const steerText = extractPromptText(params?.prompt);
      if (!steerText) {
        sendResult(id, { accepted: true, outcome: 'injected' });
        return;
      }
      if (typeof sess.steerPush === 'function' && sess.steerPush(steerText)) {
        sendResult(id, { accepted: true, outcome: 'injected', messageId: randomUUID() });
        return;
      }
      if (method === '_session/steering') {
        sendResult(id, { outcome: 'promptRequired', reason: 'noRunningTurn' });
        return;
      }
      sendError(id, CODE_INVALID_PARAMS, 'no active turn to steer');
      return;
    }

    default:
      sendError(id, CODE_METHOD_NOT_FOUND, `method not found: ${method}`);
  }
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on('line', (line) => {
  void handleMessage(line);
});
rl.on('close', () => {
  for (const sess of sessions.values()) {
    sess.abort?.abort();
  }
  process.exit(0);
});
