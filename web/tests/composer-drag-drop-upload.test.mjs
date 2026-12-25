import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import vm from 'node:vm'
import ts from 'typescript'

function readSource(relPath) {
  return fs.readFileSync(new URL(relPath, import.meta.url), 'utf8')
}

function findJsxElementByAttr(source, fileName, attrName) {
  const ast = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
  let found = null
  function visit(node) {
    if (found) return
    if (ts.isJsxOpeningElement(node)) {
      const attrs = node.attributes.properties
      if (attrs.some((p) => ts.isJsxAttribute(p) && p.name.getText(ast) === attrName)) {
        found = { node, ast }
        return
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(ast)
  return found
}

function getAttrExpressionText(found, attrName) {
  const attr = found.node.attributes.properties.find(
    (p) => ts.isJsxAttribute(p) && p.name.getText(found.ast) === attrName,
  )
  if (!attr || !attr.initializer || !ts.isJsxExpression(attr.initializer)) return null
  return attr.initializer.expression?.getText(found.ast) ?? null
}

test('InboxView composer enables onDrop and onPaste for both agent and customer conversations', () => {
  const source = readSource('../src/features/inbox/InboxView.tsx')
  const composer = findJsxElementByAttr(source, 'InboxView.tsx', 'data-inbox-composer')
  assert.ok(composer, 'InboxView must render a [data-inbox-composer] element')

  const onDropText = getAttrExpressionText(composer, 'onDrop')
  const onPasteText = getAttrExpressionText(composer, 'onPaste')
  const onDragOverText = getAttrExpressionText(composer, 'onDragOver')

  assert.ok(onDropText, 'InboxView composer must wire onDrop')
  assert.ok(onPasteText, 'InboxView composer must wire onPaste')
  assert.ok(onDragOverText, 'InboxView composer must wire onDragOver')

  assert.ok(onDropText.includes('uploads.onDrop(e)'), 'onDrop must invoke uploads.onDrop(e)')
  assert.ok(onPasteText.includes('uploads.onPaste(e)'), 'onPaste must invoke uploads.onPaste(e)')
  assert.ok(!onDropText.includes("type === 'agent'"), 'onDrop must not exclude customer conversations')
  assert.ok(!onPasteText.includes("type === 'agent'"), 'onPaste must not exclude customer conversations')
  assert.ok(onDragOverText.includes('uploads.onDragOver'), 'onDragOver must delegate to uploads.onDragOver')
})

test('InboxView passes disableImages to useAttachments for non-vision agent rooms', () => {
  const source = readSource('../src/features/inbox/InboxView.tsx')
  assert.match(
    source,
    /useAttachments\([\s\S]*?disableImages:\s*activeContact\?\.type\s*===\s*'agent'\s*&&\s*!contactSupportsVision/,
    'useAttachments must guard non-vision agent rooms against dropped/pasted images before upload',
  )
})

test('Attachments.tsx onDragOver prevents default and sets dropEffect=copy for Files', () => {
  const source = readSource('../src/features/inbox/Attachments.tsx')
  const match = source.match(/onDragOver:\s*\(e:\s*React\.DragEvent\)\s*=>\s*\{([\s\S]*?)\n\s*\},/)
  assert.ok(match, 'useAttachments must define onDragOver')
  const body = match[1]
  const code = ts.transpileModule(`const onDragOver = (e) => {${body}}`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText
  const onDragOver = new Function(`${code}; return onDragOver`)()

  let prevented = false
  const fileEvent = {
    dataTransfer: { types: ['Files'], dropEffect: 'none' },
    preventDefault: () => { prevented = true },
  }
  onDragOver(fileEvent)
  assert.equal(prevented, true, 'onDragOver must preventDefault for Files')
  assert.equal(fileEvent.dataTransfer.dropEffect, 'copy', 'onDragOver must set dropEffect to copy')

  let textPrevented = false
  const textEvent = {
    dataTransfer: { types: ['text/plain'], dropEffect: 'none' },
    preventDefault: () => { textPrevented = true },
  }
  onDragOver(textEvent)
  assert.equal(textPrevented, false, 'onDragOver must ignore non-file drags')
})

test('StudioView wires onDrop, onDragOver, and onPaste to uploads', () => {
  const source = readSource('../src/features/inbox/StudioView.tsx')
  assert.ok(source.includes('uploads.onDrop(e)'), 'StudioView must wire uploads.onDrop')
  assert.ok(source.includes('uploads.onPaste(e)'), 'StudioView must wire uploads.onPaste')
  assert.ok(source.includes('onDragOver={uploads.onDragOver}'), 'StudioView must wire uploads.onDragOver')
})

test('TerminalComposer wires onDrop with handleFileUpload, quotes paths with spaces, and stops paste propagation', () => {
  const source = readSource('../src/features/tasks/terminal/TerminalComposer.tsx')
  assert.ok(source.includes('handleFileUpload(files)'), 'TerminalComposer onDrop must upload files')
  assert.match(
    source,
    /\/\\s\/\.test\(f\.path\)\s*\?\s*`"\$\{f\.path\}"`\s*:\s*f\.path/,
    'TerminalComposer must quote uploaded file paths containing whitespace',
  )

  const match = source.match(/const handleTextareaPaste\s*=\s*\(e:\s*React\.ClipboardEvent<HTMLTextAreaElement>\)\s*=>\s*\{([\s\S]*?)\n  \}/)
  assert.ok(match, 'TerminalComposer must define handleTextareaPaste')
  const code = ts.transpileModule(`const handleTextareaPaste = (e) => {${match[1]}}`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022 },
  }).outputText
  const uploaded = []
  const handleTextareaPaste = new Function('handleFileUpload', `${code}; return handleTextareaPaste`)((files) => uploaded.push(files))

  let prevented = false
  let stopped = false
  const fakeFile = { name: 'paste.png', type: 'image/png' }
  handleTextareaPaste({
    clipboardData: { items: [{ kind: 'file', type: 'image/png', getAsFile: () => fakeFile }] },
    preventDefault: () => { prevented = true },
    stopPropagation: () => { stopped = true },
  })
  assert.equal(prevented, true, 'handleTextareaPaste must preventDefault for pasted files')
  assert.equal(stopped, true, 'handleTextareaPaste must stopPropagation so TaskTerminal does not double-upload')
  assert.equal(uploaded.length, 1)
  assert.deepEqual(uploaded[0], [fakeFile])
})

test('Visitor widget (web/public/chat/widget.js) parses cleanly and wires drag-drop, paste, and attachment preview', () => {
  const widgetSource = readSource('../public/chat/widget.js')
  assert.doesNotThrow(() => new vm.Script(widgetSource, { filename: 'widget.js' }), 'widget.js must have valid JS syntax')
  assert.ok(widgetSource.includes("addEventListener('dragenter'"), 'widget.js must listen for dragenter')
  assert.ok(widgetSource.includes("addEventListener('dragover'"), 'widget.js must listen for dragover')
  assert.ok(widgetSource.includes("addEventListener('drop'"), 'widget.js must listen for drop')
  assert.ok(widgetSource.includes("textareaEl.addEventListener('paste'"), 'widget.js must listen for paste on textarea')
  assert.ok(widgetSource.includes('attachment-preview'), 'widget.js must render attachment preview strip')
  assert.ok(widgetSource.includes('uploadVisitorFile'), 'widget.js must use shared uploadVisitorFile helper')
})
