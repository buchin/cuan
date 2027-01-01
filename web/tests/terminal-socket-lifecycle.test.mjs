import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import ts from 'typescript'

// Execute the actual component callbacks, including their early guards. Delayed
// events from a replaced socket must never reach terminal or UI state mutations.
const source = fs.readFileSync(new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url), 'utf8')
const ast = ts.createSourceFile('TaskTerminal.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
const callbacks = new Map()
function visit(node) {
  if (ts.isBinaryExpression(node) && /^ws\.on(message|error|close)$/.test(node.left.getText(ast))) {
    callbacks.set(node.left.getText(ast), node.right.getText(ast))
  }
  ts.forEachChild(node, visit)
}
visit(ast)

for (const name of ['onmessage', 'onerror', 'onclose']) {
  test(`replaced socket ${name} cannot reset, write, disable input or reconnect`, async () => {
    const oldSocket = {}, activeSocket = {}
    const socket = { current: activeSocket }
    const term = { current: new Proxy({}, { get() { throw Error('obsolete socket accessed terminal') } }) }
    const code = ts.transpileModule(`const callback = ${callbacks.get('ws.' + name)}`, {
      compilerOptions: { target: ts.ScriptTarget.ES2022 },
    }).outputText
    const callback = new Function('disposed', 'socket', 'ws', 'term', 'setPtyAttached', 'markOutputPainted', 'setConnection', 'setNotice', 'setError', 'fitTerminalRef', 'writeQueueRef', 'streamDecoderRef', 'liveIdRef', 'setAttachedSession', 'inputGeneration', 'everConnected', 'isReconnecting', 'retryCount', 'setConnectionFallback', `${code}; return callback`)(false, socket, oldSocket, term, ()=>{}, ()=>{}, ()=>{}, ()=>{}, ()=>{}, {current:()=>{}}, {current:null}, {current:{decode:b=>b,reset(){}}}, {current:''}, ()=>{}, 'gen', {current:false}, {current:false}, {current:0}, ()=>{})
    await callback({ data: JSON.stringify({type:'connected',session_id:'old'}), code:1000 })
    await callback({ data: new ArrayBuffer(8), code:1012 })
    assert.equal(socket.current, activeSocket)
  })
}

test('active socket output still reaches the terminal', () => {
  const ws = {}, writes = []
  const term = {current:{write(data, done) {writes.push(data);done?.()}}}
  const code = ts.transpileModule(`const callback = ${callbacks.get('ws.onmessage')}`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText
  const callback = new Function('disposed','socket','ws','term','following','setPtyAttached','markOutputPainted','setConnection','setNotice','setError','fitTerminalRef','writeQueueRef','streamDecoderRef','liveIdRef','setAttachedSession','inputGeneration','everConnected','isReconnecting','retryCount',`let outputSequence=0;const acknowledgeOutput=false;${code}; return callback`)(false,{current:ws},ws,term,{current:false},()=>{},()=>{},()=>{},()=>{},()=>{},{current:()=>{}},{current:null},{current:{decode:b=>b,reset(){}}},{current:''},()=>{},'gen',{current:false},{current:false},{current:0})
  const output = 'live output\r\n\x1b[2K{"type":"stdin","data":"valid terminal output"}\r\n日本語🙂'
  const bytes = new TextEncoder().encode(output)
  // Deliberately split inside multibyte UTF-8. Each PTY byte must survive;
  // xterm's streaming parser owns decoding rather than each WS callback.
  const split = bytes.length - 2
  callback({data:bytes.slice(0,split).buffer})
  callback({data:bytes.slice(split).buffer})
  assert(writes.every(x=>x instanceof Uint8Array))
  assert.deepEqual(Buffer.concat(writes.map(x=>Buffer.from(x))),Buffer.from(bytes))
})

test('output credit waits for xterm parsing and yields without touching pending input', () => {
  const callbacksPending=[],scheduled=[],sent=[]
  const ws={readyState:1,send:data=>sent.push(JSON.parse(data))},socket={current:null};socket.current=ws
  const term={current:{textarea:{value:'pending composition'},write(data,done){callbacksPending.push(done)}}}
  const code=ts.transpileModule(`const callback = ${callbacks.get('ws.onmessage')}`,{compilerOptions:{target:ts.ScriptTarget.ES2022}}).outputText
  const callback=new Function('disposed','socket','ws','term','following','setTimeout','WebSocket','setPtyAttached','markOutputPainted','setConnection','setNotice','setError','fitTerminalRef','writeQueueRef','streamDecoderRef','liveIdRef','setAttachedSession','inputGeneration','everConnected','isReconnecting','retryCount',`let outputSequence=0;const acknowledgeOutput=true;${code};return callback`)(false,socket,ws,term,{current:false},fn=>scheduled.push(fn),{OPEN:1},()=>{},()=>{},()=>{},()=>{},()=>{},{current:()=>{}},{current:null},{current:{decode:b=>b,reset(){}}},{current:''},()=>{},'gen',{current:false},{current:false},{current:0})
  callback({data:new TextEncoder().encode('output').buffer})
  assert.equal(sent.length,0)
  callbacksPending.shift()()
  assert.equal(sent.length,0,'credit must yield to input before admitting more output')
  scheduled.shift()()
  assert.deepEqual(sent,[{type:'output_ack',sequence:1}])
  callback({data:new TextEncoder().encode('more').buffer});callbacksPending.shift()()
  socket.current={};scheduled.shift()()
  assert.equal(sent.length,1,'replaced socket cannot receive stale credit')
  assert.equal(term.current.textarea.value,'pending composition')
})

test('initial terminal attach bounds seed_max_bytes to avoid freeze', () => {
  assert.match(source, /url\.searchParams\.set\('seed_max_bytes',\s*'16384'\)/)
})

test('terminal lifecycle effect is decoupled from attempt id', () => {
  assert.match(source, /}, \[taskId, isDedicatedTerminal\]\)/)
  assert.doesNotMatch(source, /}, \[taskId, attempt\.id\]\)/)
})

test('input buffer generation remains stable across attempt updates', () => {
  assert.match(source, /const inputGeneration = taskId/)
  assert.doesNotMatch(source, /const inputGeneration = taskId \+ ':' \+ attemptId/)
})

test('computeTerminalSessionStatus overrides stale cancelled/interrupted state when PTY is live', () => {
  const helpersSrc = fs.readFileSync(new URL('../src/features/tasks/terminal/terminal-session-helpers.tsx', import.meta.url), 'utf8')
  const helpersAst = ts.createSourceFile('terminal-session-helpers.tsx', helpersSrc, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
  let fnText = ''
  helpersAst.forEachChild((node) => {
    if (ts.isFunctionDeclaration(node) && node.name?.text === 'computeTerminalSessionStatus') {
      fnText = node.getText(helpersAst)
    }
  })
  assert.ok(fnText, 'computeTerminalSessionStatus function must exist')
  const compiled = ts.transpileModule(fnText.replace(/^export\s+/, ''), {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText
  const compute = new Function('workStatus', 'workDisplayStatus', 'activePhaseDotStatus', 'workStatusBadgeClass', 'attemptLabel', `${compiled}; return computeTerminalSessionStatus`)(
    (d) => (d?.status === 'cancelled' ? 'Cancelled' : 'Working'),
    (d) => (d?.status === 'cancelled' ? 'Cancelled' : 'Working'),
    () => 'working',
    () => '',
    (a) => a?.status || '',
  )

  const staleDetail = { id: 'term-1', title: 'Terminal · cuan', status: 'cancelled' }
  const interruptedAttempt = { id: 'att-1', task_id: 'term-1', status: 'interrupted', runner_id: 'local_terminal', error_message: 'Execution was interrupted during server restart.' }

  const liveByRuntime = compute({
    detail: staleDetail,
    attempt: interruptedAttempt,
    isDedicatedTerminal: true,
    terminalConnection: 'connecting',
    hasLiveSession: true,
    language: 'id',
  })
  assert.equal(liveByRuntime.active, true)
  assert.equal(liveByRuntime.isStoppedOrCancelled, false)
  assert.equal(liveByRuntime.isConnected, true)
  assert.equal(liveByRuntime.showStatusBadge, false)

  const liveByHandshake = compute({
    detail: staleDetail,
    attempt: interruptedAttempt,
    isDedicatedTerminal: true,
    terminalConnection: 'connected',
    hasLiveSession: false,
    language: 'id',
  })
  assert.equal(liveByHandshake.active, true)
  assert.equal(liveByHandshake.isStoppedOrCancelled, false)
  assert.equal(liveByHandshake.isConnected, true)

  const deadStreamingOnly = compute({
    detail: staleDetail,
    attempt: interruptedAttempt,
    isDedicatedTerminal: true,
    terminalConnection: 'streaming',
    hasLiveSession: false,
    language: 'id',
  })
  assert.equal(deadStreamingOnly.active, false)
  assert.equal(deadStreamingOnly.isStoppedOrCancelled, true)
  assert.equal(deadStreamingOnly.statusLabel, 'Sesi dihentikan')

  const deadStopped = compute({
    detail: staleDetail,
    attempt: interruptedAttempt,
    isDedicatedTerminal: true,
    terminalConnection: 'disconnected',
    hasLiveSession: false,
    language: 'id',
  })
  assert.equal(deadStopped.active, false)
  assert.equal(deadStopped.isStoppedOrCancelled, true)
  assert.equal(deadStopped.statusLabel, 'Sesi dihentikan')
  assert.equal(deadStopped.showStatusBadge, true)

  for (const attemptStatus of ['interrupted', 'failed', 'succeeded', 'canceled', 'cancelled']) {
    const res = compute({
      detail: { id: 'term-1', title: 'Terminal · cuan', status: 'doing' },
      attempt: { id: 'att-1', task_id: 'term-1', status: attemptStatus, runner_id: 'local_terminal' },
      isDedicatedTerminal: true,
      terminalConnection: 'connecting',
      hasLiveSession: false,
      language: 'id',
    })
    assert.equal(res.active, false, `attempt status ${attemptStatus} must stop dedicated terminal`)
    assert.equal(res.isStoppedOrCancelled, true)
    assert.equal(res.statusLabel, 'Sesi dihentikan')
  }

  for (const taskStatus of ['blocked', 'done', 'cancelled', 'canceled']) {
    const res = compute({
      detail: { id: 'term-1', title: 'Terminal · cuan', status: taskStatus },
      attempt: { id: 'att-1', task_id: 'term-1', status: 'running', runner_id: 'local_terminal' },
      isDedicatedTerminal: true,
      terminalConnection: 'connecting',
      hasLiveSession: false,
      language: 'id',
    })
    assert.equal(res.active, false, `task status ${taskStatus} must stop dedicated terminal`)
    assert.equal(res.isStoppedOrCancelled, true)
    assert.equal(res.statusLabel, 'Sesi dihentikan')

    const liveOverride = compute({
      detail: { id: 'term-1', title: 'Terminal · cuan', status: taskStatus },
      attempt: { id: 'att-1', task_id: 'term-1', status: 'failed', runner_id: 'local_terminal' },
      isDedicatedTerminal: true,
      terminalConnection: 'connected',
      hasLiveSession: false,
      language: 'id',
    })
    assert.equal(liveOverride.active, true, `live PTY must override ${taskStatus}`)
    assert.equal(liveOverride.isStoppedOrCancelled, false)
  }

  // Without waiting for the 5-minute reaper, a disconnected/saved/error socket with
  // no live session marks a "doing/running" dedicated terminal as stopped.
  for (const conn of ['disconnected', 'saved', 'error']) {
    const res = compute({
      detail: { id: 'term-1', title: 'Terminal · cuan', status: 'doing' },
      attempt: { id: 'att-1', task_id: 'term-1', status: 'running', runner_id: 'local_terminal' },
      isDedicatedTerminal: true,
      terminalConnection: conn,
      hasLiveSession: false,
      language: 'id',
    })
    assert.equal(res.active, false, `connection ${conn} without live PTY must mark dedicated terminal stopped`)
    assert.equal(res.isStoppedOrCancelled, true)
    assert.equal(res.statusLabel, 'Sesi dihentikan')
  }
})

test('dedicated terminal clean close (code 1000) clears attachedSession without error, while retry preserves it', async () => {
  const createOnClose = ({ isTaskActive = true, retryCount = 0 } = {}) => {
    const ws = {}
    const socket = { current: ws }
    const errors = []
    const connections = []
    let attached = { generation: 'task-1', id: 'project-term-proj--task-1' }
    const code = ts.transpileModule(`const callback = ${callbacks.get('ws.onclose')}`, {
      compilerOptions: { target: ts.ScriptTarget.ES2022 },
    }).outputText
    const callback = new Function(
      'disposed', 'socket', 'ws', 'clearStartupTimer', 'isDedicated', 'setConnection', 'refreshRef',
      'heartbeatTimer', 'clearInterval', 'interactive', 'isTaskActiveRef', 'setInput', 'term',
      'reconnectNoticeTimer', 'clearTimeout', 'setTimeout', 't', 'setNotice', 'probeTerminalAvailability',
      'ptyAbsenceProbes', 'isReconnecting', 'retryCount', 'pollTimerRef', 'pollNextLogsRef',
      'reconnectTimer', 'connectSocket', 'setPtyAttached', 'setError', 'setBooting', 'startupTimeouts',
      'paintedSession', 'refreshTimer', 'handshakeReceived', 'taskId', 'setIsMobileKeyboardActive',
      'setAttachedSession',
      `${code}; return callback`,
    )(
      false, socket, ws, () => {}, true, (c) => connections.push(c), { current: () => {} },
      { current: null }, () => {}, { current: false }, { current: isTaskActive }, () => {}, { current: { options: {} } },
      { current: null }, () => {}, () => 0, (s) => s, () => {}, async () => null,
      { current: 0 }, { current: false }, { current: retryCount }, { current: null }, { current: () => {} },
      { current: null }, () => {}, () => {}, (e) => errors.push(e), () => {}, { current: 0 },
      { current: 'project-term-proj--task-1' }, { current: null }, true, 'task-1', () => {},
      (updater) => { attached = typeof updater === 'function' ? updater(attached) : updater },
    )
    return { callback, errors, connections, getAttached: () => attached }
  }

  const clean = createOnClose({ isTaskActive: true })
  await clean.callback({ code: 1000 })
  assert.deepEqual(clean.errors, [])
  assert.equal(clean.connections.at(-1), 'disconnected')
  assert.equal(clean.getAttached().id, '')

  const inactive = createOnClose({ isTaskActive: false })
  await inactive.callback({ code: 1000 })
  assert.deepEqual(inactive.errors, [])
  assert.equal(inactive.connections.at(-1), 'saved')
  assert.equal(inactive.getAttached().id, '')

  const retry = createOnClose({ isTaskActive: true, retryCount: 0 })
  await retry.callback({ code: 1012 })
  assert.deepEqual(retry.errors, [])
  assert.equal(retry.connections.at(-1), 'streaming')
  assert.equal(retry.getAttached().id, 'project-term-proj--task-1')
})
