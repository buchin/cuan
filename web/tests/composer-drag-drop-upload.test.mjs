import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(__dirname, '..')

test('Attachments.tsx sets copy dropEffect and enforces disableImages before upload', () => {
  const content = fs.readFileSync(
    path.join(rootDir, 'src/features/inbox/Attachments.tsx'),
    'utf8',
  )
  assert.match(content, /e\.dataTransfer\.dropEffect\s*=\s*'copy'/)
  assert.match(content, /if\s*\(disableImages\s*&&\s*\(.*image\//)
  assert.match(content, /onPaste:\s*\(e:\s*React\.ClipboardEvent\)/)
  assert.match(content, /onDrop:\s*\(e:\s*React\.DragEvent\)/)
})

test('InboxView.tsx enables drag-drop/paste for customer and agent composers with scoped vision guard', () => {
  const content = fs.readFileSync(
    path.join(rootDir, 'src/features/inbox/InboxView.tsx'),
    'utf8',
  )
  assert.doesNotMatch(
    content,
    /onDrop=\{\(e\)\s*=>\s*\{[\s\S]{0,120}activeContact\.type\s*===\s*'agent'/,
  )
  assert.doesNotMatch(
    content,
    /onPaste=\{\(e\)\s*=>\s*\{[\s\S]{0,120}activeContact\.type\s*===\s*'agent'/,
  )
  assert.match(
    content,
    /disableImages:\s*activeContact\?\.type\s*===\s*'agent'\s*&&\s*!contactSupportsVision/,
  )
  assert.match(
    content,
    /const activeAgent\s*=\s*activeContact\?\.type\s*===\s*'agent'/,
  )
  assert.match(content, /e\.dataTransfer\.dropEffect\s*=\s*'none'/)
})

test('StudioView.tsx wires drag-drop and paste to uploads', () => {
  const content = fs.readFileSync(
    path.join(rootDir, 'src/features/inbox/StudioView.tsx'),
    'utf8',
  )
  assert.match(content, /onPaste=\{\(e\)\s*=>\s*\{\s*if\s*\(!busy\)\s*uploads\.onPaste\(e\)/)
  assert.match(content, /onDrop=\{\(e\)\s*=>\s*\{\s*e\.preventDefault\(\)\s*if\s*\(!busy\)\s*uploads\.onDrop\(e\)/)
  assert.match(content, /onDragOver=\{uploads\.onDragOver\}/)
})

test('TerminalComposer.tsx handles drag-drop with copy dropEffect, stopPropagation on drag/paste, drag overlay reset, and space-quoted paths', () => {
  const content = fs.readFileSync(
    path.join(rootDir, 'src/features/tasks/terminal/TerminalComposer.tsx'),
    'utf8',
  )
  assert.match(content, /e\.dataTransfer\.dropEffect\s*=\s*'copy'/)
  assert.match(content, /\/\\s\/\.test\(f\.path\)\s*\?\s*`"\$\{f\.path\}"`\s*:\s*f\.path/)
  assert.match(content, /const handleTextareaPaste\s*=[\s\S]{0,650}e\.stopPropagation\(\)/)
  assert.match(content, /onDragEnter=\{\(e\)\s*=>\s*\{[\s\S]{0,200}e\.stopPropagation\(\)/)
  assert.match(content, /onDragLeave=\{\(e\)\s*=>\s*\{[\s\S]{0,200}e\.stopPropagation\(\)/)
  assert.match(content, /onDrop=\{\(e\)\s*=>\s*\{[\s\S]{0,220}onDragReset\?\.\(\)/)
  const taskTerminal = fs.readFileSync(
    path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx'),
    'utf8',
  )
  assert.match(taskTerminal, /handleContainerPaste[\s\S]{0,120}if\s*\(e\.defaultPrevented\)\s*return/)
  assert.match(taskTerminal, /onDragReset=\{resetDragOverlay\}/)
  assert.match(taskTerminal, /addEventListener\('dragend',\s*resetDragOverlay\)/)
})

test('Visitor widget (web/public/chat/widget.js) supports drag-drop, paste, previews, and WebP', () => {
  const content = fs.readFileSync(
    path.join(rootDir, 'public/chat/widget.js'),
    'utf8',
  )
  assert.match(content, /addEventListener\('dragenter'/)
  assert.match(content, /addEventListener\('dragover'/)
  assert.match(content, /addEventListener\('dragleave'/)
  assert.match(content, /addEventListener\('drop'/)
  assert.match(content, /addEventListener\('paste'/)
  assert.match(content, /e\.dataTransfer\.dropEffect\s*=\s*\(isUploading\s*\|\|\s*isSending\)\s*\?\s*'none'\s*:\s*'copy'/)
  assert.match(content, /id="attachment-previews"/)
  assert.match(content, /data-preview-item/)
  assert.match(content, /image\/webp/)
  assert.match(content, /pendingAttachments/)
})
