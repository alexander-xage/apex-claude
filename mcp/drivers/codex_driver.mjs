#!/usr/bin/env node
/**
 * Persistent Codex peer driver using the official @openai/codex-sdk package.
 *
 * Protocol: newline-delimited JSON on stdin/stdout.
 *   init:  {"id":"init","type":"init","agent":"qa","repo":"/path","model":"...","system_instructions":"..."}
 *   chat:  {"id":"msg-1","type":"chat","prompt":"..."}
 *   close: {"id":"close","type":"close"}
 */

import readline from 'node:readline'

function writeResp(id, reply = '', error = '') {
  const payload = error ? { id, error } : { id, reply }
  process.stdout.write(`${JSON.stringify(payload)}\n`)
}

async function main() {
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity })
  const iter = rl[Symbol.asyncIterator]()

  let Codex
  try {
    ;({ Codex } = await import('@openai/codex-sdk'))
  } catch (err) {
    const first = await iter.next()
    let id = 'init'
    if (!first.done && first.value) {
      try {
        id = JSON.parse(first.value).id || 'init'
      } catch {
        // ignore parse failure
      }
    }
    writeResp(
      id,
      '',
      `@openai/codex-sdk is not installed (${err.message}). Install it with: npm install @openai/codex-sdk`,
    )
    return
  }

  const first = await iter.next()
  if (first.done || !first.value) return
  const init = JSON.parse(first.value)
  const initId = init.id || 'init'
  if (init.type !== 'init') {
    writeResp(initId, '', 'first message must be type=init')
    return
  }

  let thread
  let systemInstructions = (init.system_instructions || '').trim()
  let firstTurn = true
  try {
    const codex = new Codex()
    const threadOpts = {}
    if (init.repo) threadOpts.workingDirectory = init.repo
    if (init.model) threadOpts.model = init.model
    thread = codex.startThread(threadOpts)
    writeResp(initId, 'ready')
  } catch (err) {
    writeResp(initId, '', `failed to start Codex thread: ${err.message}`)
    return
  }

  for await (const raw of iter) {
    const line = raw.trim()
    if (!line) continue
    let req
    try {
      req = JSON.parse(line)
    } catch (err) {
      writeResp('', '', `invalid json: ${err.message}`)
      continue
    }
    const rid = req.id || ''
    if (req.type === 'close') {
      writeResp(rid, 'closed')
      break
    }
    if (req.type !== 'chat') {
      writeResp(rid, '', `unsupported request type: ${req.type}`)
      continue
    }
    try {
      let prompt = req.prompt || ''
      if (firstTurn && systemInstructions) {
        prompt = `${systemInstructions}\n\n---\n\n${prompt}`
        firstTurn = false
      }
      const turn = await thread.run(prompt)
      const reply = typeof turn?.finalResponse === 'string' ? turn.finalResponse : String(turn ?? '')
      writeResp(rid, reply.trim())
    } catch (err) {
      writeResp(rid, '', `codex thread.run failed: ${err.message}`)
    }
  }
}

main().catch((err) => {
  process.stderr.write(`${err.stack || err.message}\n`)
  process.exit(1)
})
