import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'

const source = fs.readFileSync(new URL('../src/components/ui/ItemActions.tsx', import.meta.url), 'utf8')
const compiled = ts.transpileModule(source, {
  compilerOptions: {
    module: ts.ModuleKind.CommonJS,
    target: ts.ScriptTarget.ES2022,
    jsx: ts.JsxEmit.React,
    esModuleInterop: true,
  },
}).outputText

const FALLBACK_MESSAGE = 'Could not complete this action. Try again.'

function createHarness() {
  const states = []
  const refs = []
  let stateIndex = 0
  let refIndex = 0
  const portals = []

  const IconButton = function IconButton() {}
  const ActionMenuItem = function ActionMenuItem() {}

  const React = {
    createElement(type, props, ...children) {
      return { type, props: { ...(props || {}), children: children.flat() } }
    },
    useState(initial) {
      const idx = stateIndex++
      if (!(idx in states)) states[idx] = typeof initial === 'function' ? initial() : initial
      const setState = (next) => {
        states[idx] = typeof next === 'function' ? next(states[idx]) : next
      }
      return [states[idx], setState]
    },
    useRef(initial) {
      const idx = refIndex++
      if (!(idx in refs)) refs[idx] = { current: initial }
      return refs[idx]
    },
    useEffect() {},
  }

  const reactDom = {
    createPortal(node, container) {
      portals.push({ node, container })
      return { type: '__PORTAL__', props: { children: [node] } }
    },
  }

  const mocks = {
    react: React,
    'react-dom': reactDom,
    'lucide-react': { MoreHorizontal: function MoreHorizontal() {} },
    './IconButton': { IconButton },
    './ActionMenuItem': { ActionMenuItem },
    '../../context/LanguageContext': { useLanguage: () => ({ t: (key) => key }) },
  }

  const mod = { exports: {} }
  const context = {
    React,
    Error,
    module: mod,
    exports: mod.exports,
    require: (id) => {
      if (id in mocks) return mocks[id]
      throw new Error(`Unexpected import: ${id}`)
    },
    setTimeout,
    clearTimeout,
    innerWidth: 1024,
    innerHeight: 768,
    window: { getSelection: () => null },
    document: { body: {} },
    URL,
    location: { origin: 'http://localhost' },
    navigator: { clipboard: { writeText: async () => {} } },
  }

  vm.runInNewContext(compiled, context, { filename: 'ItemActions.tsx' })
  const { ItemActions } = mod.exports

  function render(props) {
    stateIndex = 0
    refIndex = 0
    portals.length = 0
    return ItemActions(props)
  }

  function findNode(node, predicate) {
    if (!node || typeof node !== 'object') return null
    if (predicate(node)) return node
    const children = node.props?.children
    if (Array.isArray(children)) {
      for (const child of children) {
        const found = findNode(child, predicate)
        if (found) return found
      }
    }
    return null
  }

  async function flush() {
    await new Promise((resolve) => setImmediate(resolve))
    await new Promise((resolve) => setImmediate(resolve))
  }

  async function triggerAction(props) {
    let tree = render(props)
    const trigger = findNode(tree, (n) => n.type === IconButton)
    assert.ok(trigger, 'expected IconButton trigger to be rendered')
    trigger.props.onClick({
      stopPropagation() {},
      currentTarget: { getBoundingClientRect: () => ({ right: 300, bottom: 100 }) },
    })

    tree = render(props)
    const menuItem = findNode(tree, (n) => n.type === ActionMenuItem)
    assert.ok(menuItem, 'expected ActionMenuItem to be rendered in menu portal')
    menuItem.props.onClick()
    await flush()

    return render(props)
  }

  function getAlertText(tree) {
    const alert = findNode(tree, (n) => n.type === 'p' && n.props?.role === 'alert')
    if (!alert) return null
    return alert.props.children.join('')
  }

  return { triggerAction, getAlertText }
}

test('displays original err.message when action.run() throws an Error', async () => {
  const { triggerAction, getAlertText } = createHarness()
  const props = {
    label: 'Task',
    actions: [{ label: 'Delete', run: async () => { throw new Error('Permission denied by server') } }],
    children: null,
  }

  const tree = await triggerAction(props)
  assert.equal(getAlertText(tree), 'Permission denied by server')
})

test('trims whitespace around err.message for Error instances', async () => {
  const { triggerAction, getAlertText } = createHarness()
  const props = {
    label: 'Task',
    actions: [{ label: 'Delete', run: async () => { throw new Error('  Invalid task state  ') } }],
    children: null,
  }

  const tree = await triggerAction(props)
  assert.equal(getAlertText(tree), 'Invalid task state')
})

test('displays original err.message when action.run() throws synchronously', async () => {
  const { triggerAction, getAlertText } = createHarness()
  const props = {
    label: 'Task',
    actions: [{ label: 'Delete', run: () => { throw new Error('Sync failure occurred') } }],
    children: null,
  }

  const tree = await triggerAction(props)
  assert.equal(getAlertText(tree), 'Sync failure occurred')
})

test('falls back to generic message for empty or whitespace-only Error messages', async () => {
  for (const err of [new Error(''), new Error('   \n\t  ')]) {
    const { triggerAction, getAlertText } = createHarness()
    const props = {
      label: 'Task',
      actions: [{ label: 'Delete', run: async () => { throw err } }],
      children: null,
    }

    const tree = await triggerAction(props)
    assert.equal(getAlertText(tree), FALLBACK_MESSAGE)
  }
})

test('falls back to generic message for non-Error thrown values', async () => {
  for (const value of ['plain string error', { message: 'not an Error instance' }, null, undefined, 500]) {
    const { triggerAction, getAlertText } = createHarness()
    const props = {
      label: 'Task',
      actions: [{ label: 'Delete', run: async () => { throw value } }],
      children: null,
    }

    const tree = await triggerAction(props)
    assert.equal(getAlertText(tree), FALLBACK_MESSAGE)
  }
})

test('clears previous error message when a subsequent action succeeds', async () => {
  const { triggerAction, getAlertText } = createHarness()
  const failProps = {
    label: 'Task',
    actions: [{ label: 'Delete', run: async () => { throw new Error('Temporary failure') } }],
    children: null,
  }
  const failTree = await triggerAction(failProps)
  assert.equal(getAlertText(failTree), 'Temporary failure')

  const okProps = {
    label: 'Task',
    actions: [{ label: 'Delete', run: async () => {} }],
    children: null,
  }
  const okTree = await triggerAction(okProps)
  assert.equal(getAlertText(okTree), null)
})
