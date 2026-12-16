import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import ts from 'typescript'

// Execute the real terminal.onData callback from TaskTerminal. Typing directly
// in the terminal body must reach stdin even when the session is still in
// watch mode: it has to promote the socket to interactive, exactly like the
// composer's sendKey. The regression this guards: onData returned early when
// interactive was false, so keystrokes vanished while the composer worked.
const source = fs.readFileSync(new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url), 'utf8')
const ast = ts.createSourceFile('TaskTerminal.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
let onData = null
function visit(node) {
  if (ts.isCallExpression(node) && node.expression.getText(ast) === 'terminal.onData' && node.arguments.length === 1) {
    onData = node.arguments[0].getText(ast)
  }
  ts.forEachChild(node, visit)
}
visit(ast)

test('terminal onData is present', () => {
  assert.ok(onData, 'terminal.onData callback must exist')
})

function run({ interactive, stdinChunks, readOnly = false }) {
  const sent = []
  const ws = { readyState: 1, send: (value) => sent.push(value) }
  const term = { current: { options: { disableStdin: true } } }
  const inputQueue = { current: { write: (_gen, data, send) => { stdinChunks.push(data); send?.(data); return true } } }
  const code = ts.transpileModule(`const cb = (${onData})`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText
  const factory = new Function(
    'disposed', 'socket', 'term', 'interactive', 'readOnlyRef', 'isXtermJsAutoResponse',
    'mobileInputFilter', 'inputQueue', 'inputGenerationRef', 'setError', 'setInput', 't',
    'encodeTerminalDataFrame',
    `${code}; return cb`,
  )
  const cb = factory(
    false,
    { current: ws },
    term,
    { current: interactive },
    { current: readOnly },
    () => false,
    { current: null },
    inputQueue,
    { current: 'task-1' },
    () => {},
    () => {},
    (s) => s,
    (data) => ({ encoded: data }),
  )
  cb('e')
  return { sent, term, ws }
}

test('typing while in watch mode promotes to interactive and sends the key', () => {
  const chunks = []
  const { sent, term, ws } = run({ interactive: false, stdinChunks: chunks })
  assert.equal(sent.length, 2, 'must send a mode frame plus the stdin frame')
  const mode = JSON.parse(String(sent[0]))
  assert.deepEqual(mode, { type: 'mode', mode: 'interactive' })
  assert.equal(term.current.options.disableStdin, false, 'stdin must be re-enabled')
  assert.equal(chunks.at(-1), 'e', 'the keystroke must reach the input queue')
  assert.equal(ws.readyState, 1)
})

test('typing in a remote watch session leaves stdin disabled', () => {
  const chunks = []
  const { sent, term } = run({ interactive: false, stdinChunks: chunks, readOnly: true })
  assert.deepEqual(sent, [])
  assert.deepEqual(chunks, [])
  assert.equal(term.current.options.disableStdin, true)
})

test('typing while already interactive sends only the key', () => {
  const chunks = []
  const { sent } = run({ interactive: true, stdinChunks: chunks })
  let modeFrames = 0
  for (const frame of sent) {
    if (typeof frame === 'string' && frame.trim().startsWith('{') && frame.includes('"mode"')) modeFrames++
  }
  assert.equal(modeFrames, 0, 'no redundant mode frame when already interactive')
  assert.equal(chunks.at(-1), 'e')
})
