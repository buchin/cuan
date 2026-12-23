import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import ts from 'typescript'
import { fileURLToPath } from 'node:url'

const testsDir = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(testsDir, '..')
const appPath = path.join(webDir, 'src/App.tsx')
const hookPath = path.join(webDir, 'src/hooks/useInboxContactsRefresh.ts')

function parseTypeScript(filePath) {
  return ts.createSourceFile(filePath, fs.readFileSync(filePath, 'utf8'), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
}

function visit(node, callback) {
  callback(node)
  ts.forEachChild(node, child => visit(child, callback))
}

test('Inbox contacts use one polling schedule and still refresh on return', () => {
  const app = parseTypeScript(appPath)
  const hook = parseTypeScript(hookPath)
  const appCalls = []
  const appIntervals = []
  const hookIntervals = []
  const eventListeners = []

  visit(app, node => {
    if (!ts.isCallExpression(node)) return
    if (ts.isIdentifier(node.expression) && node.expression.text === 'useInboxContactsRefresh') appCalls.push(node)
    const isIntervalCall = ts.isIdentifier(node.expression)
      ? node.expression.text === 'setInterval'
      : ts.isPropertyAccessExpression(node.expression) && node.expression.name.text === 'setInterval'
    if (isIntervalCall) {
      const delay = node.arguments[1]
      if (delay && ts.isNumericLiteral(delay)) appIntervals.push(Number(delay.text))
    }
  })
  visit(hook, node => {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return
    if (node.expression.name.text === 'setInterval') {
      const delay = node.arguments[1]
      if (delay && ts.isNumericLiteral(delay)) hookIntervals.push(Number(delay.text))
    }
    if (node.expression.name.text === 'addEventListener' && node.arguments[0] && ts.isStringLiteral(node.arguments[0])) {
      eventListeners.push(node.arguments[0].text)
    }
  })

  assert.equal(appCalls.length, 1, 'App mounts one Inbox contacts refresh scheduler')
  assert.equal(appIntervals.includes(15000) || appIntervals.includes(30000), false, 'App must not add a second contacts polling interval')
  assert.deepEqual(hookIntervals, [15000], 'the shared scheduler polls once every 15 seconds while visible')
  assert.ok(eventListeners.includes('focus'), 'the list refreshes when the window regains focus')
  assert.ok(eventListeners.includes('visibilitychange'), 'the list refreshes when the tab becomes visible')
})
