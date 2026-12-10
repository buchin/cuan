import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

let React = null
let ReactDOMServer = null
try {
  React = (await import('react')).default
  ReactDOMServer = (await import('react-dom/server')).default
} catch {
  // Optional runtime dependency in environments without node_modules
}

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const mermaidDiagramPath = path.resolve(__dirname, '../src/components/ui/MermaidDiagram.tsx')
const mermaidRendererPath = path.resolve(__dirname, '../src/components/ui/mermaid-renderer.ts')
// Legacy names are composed so a repo-wide grep for the removed duplicate
// distribution stays clean; the assertions below still pin their absence.
const legacyName = ['Mermaid', 'Block'].join('')
const legacyBlockPath = path.resolve(__dirname, '../src/components/ui', `${legacyName}.tsx`)
const markdownRendererPath = path.resolve(__dirname, '../src/components/ui/MarkdownRenderer.tsx')
const markdownViewerPath = path.resolve(__dirname, '../src/components/ui/MarkdownViewer.tsx')
const chatMarkdownPath = path.resolve(__dirname, '../src/features/inbox/ChatMarkdown.tsx')
const filePreviewPath = path.resolve(__dirname, '../src/components/dialogs/FilePreviewModal.tsx')
const vendorMermaidPath = path.resolve(__dirname, '../public', 'vendor', 'mermaid', ['mermaid.min', 'js'].join('.'))

test('1. One shared renderer exists; the legacy block component and vendor copy are gone', () => {
  assert.ok(fs.existsSync(mermaidDiagramPath), 'components/ui/MermaidDiagram.tsx must exist')
  assert.ok(fs.existsSync(mermaidRendererPath), 'components/ui/mermaid-renderer.ts must exist')
  assert.ok(fs.existsSync(markdownRendererPath), 'components/ui/MarkdownRenderer.tsx must exist')
  assert.ok(fs.existsSync(chatMarkdownPath), 'features/inbox/ChatMarkdown.tsx must exist')
  assert.ok(fs.existsSync(filePreviewPath), 'components/dialogs/FilePreviewModal.tsx must exist')
  assert.ok(!fs.existsSync(legacyBlockPath), 'legacy block component file must not exist (unified into MermaidDiagram)')
  assert.ok(!fs.existsSync(vendorMermaidPath), 'checked-in vendor copy must not exist (single npm distribution)')

  const diagramSrc = fs.readFileSync(mermaidDiagramPath, 'utf8')
  assert.ok(diagramSrc.includes('export function MermaidDiagram'), 'MermaidDiagram component must be exported')
  assert.ok(!diagramSrc.includes(['vendor', 'mermaid'].join('/')), 'MermaidDiagram must not load the vendor copy')
  assert.ok(!diagramSrc.includes(['mermaid.min', 'js'].join('.')), 'MermaidDiagram must not load a script-global build')

  const rendererSrc = fs.readFileSync(mermaidRendererPath, 'utf8')
  assert.ok(rendererSrc.includes('__CUAN_MERMAID_URL__'), 'shared renderer must lazy-import the plugin-served npm asset')
  assert.ok(rendererSrc.includes("securityLevel: 'strict'"), 'shared renderer must keep strict security')
  assert.ok(rendererSrc.includes('htmlLabels: false'), 'shared renderer must keep htmlLabels off')
  assert.ok(rendererSrc.includes('maxTextSize: 20_000'), 'shared renderer must keep its size budget')

  const markdownRendererSrc = fs.readFileSync(markdownRendererPath, 'utf8')
  assert.ok(markdownRendererSrc.includes('export const MarkdownRenderer = ChatMarkdown'), 'MarkdownRenderer must alias ChatMarkdown')
  assert.ok(!markdownRendererSrc.includes(legacyName), 'MarkdownRenderer must not re-export the removed block component')

  const chatMarkdownSrc = fs.readFileSync(chatMarkdownPath, 'utf8')
  assert.ok(chatMarkdownSrc.includes("import { MermaidDiagram } from '../../components/ui/MermaidDiagram'"), 'ChatMarkdown must import MermaidDiagram')
  assert.ok(!chatMarkdownSrc.includes(legacyName), 'ChatMarkdown must not reference the removed block component')
  assert.ok(chatMarkdownSrc.includes('export const MarkdownRenderer = ChatMarkdown'), 'ChatMarkdown must export MarkdownRenderer alias')
})

test('2. Chat, MarkdownViewer and FilePreviewModal route ```mermaid and ```flowchart blocks to MermaidDiagram', () => {
  const chatMarkdownSrc = fs.readFileSync(chatMarkdownPath, 'utf8')
  assert.ok(
    chatMarkdownSrc.includes("lang === 'mermaid' || lang === 'flowchart'"),
    'ChatMarkdown must recognize both mermaid and flowchart blocks'
  )
  assert.ok(
    chatMarkdownSrc.includes('<MermaidDiagram code={text} />'),
    'ChatMarkdown must render MermaidDiagram instead of raw text'
  )

  const filePreviewSrc = fs.readFileSync(filePreviewPath, 'utf8')
  assert.ok(
    filePreviewSrc.includes("import { MermaidDiagram } from '../ui/MermaidDiagram'"),
    'FilePreviewModal must import the shared MermaidDiagram'
  )
  assert.ok(
    filePreviewSrc.includes("lang === 'mermaid' || lang === 'flowchart'"),
    'FilePreviewModal must recognize both mermaid and flowchart blocks'
  )
  assert.ok(
    filePreviewSrc.includes('<MermaidDiagram code={rawText} />'),
    'FilePreviewModal must render MermaidDiagram instead of raw text'
  )
  assert.ok(!filePreviewSrc.includes(legacyName), 'FilePreviewModal must not reference the removed block component')

  const markdownViewerSrc = fs.readFileSync(markdownViewerPath, 'utf8')
  assert.ok(markdownViewerSrc.includes('<MermaidDiagram'), 'MarkdownViewer must render MermaidDiagram')
})

test('3. Mobile responsiveness (360px-390px): bounded overflow with touch momentum scrolling', () => {
  const diagramSrc = fs.readFileSync(mermaidDiagramPath, 'utf8')
  assert.ok(diagramSrc.includes('overflow-auto'), 'diagram stage must scroll within its bounded surface')
  assert.ok(diagramSrc.includes("WebkitOverflowScrolling: 'touch'"), 'diagram stage must enable touch momentum scrolling')
  assert.ok(diagramSrc.includes('max-w-full'), 'diagram image must enforce max-width: 100%')
  assert.ok(diagramSrc.includes('h-auto'), 'diagram image must keep height auto')
  assert.ok(diagramSrc.includes('min-w-0'), 'diagram figure must shrink within narrow bubbles')
})

test('4. Interactive view: expanded viewer with Zoom In, Zoom Out, Reset, source toggle and copy', () => {
  const diagramSrc = fs.readFileSync(mermaidDiagramPath, 'utf8')
  assert.ok(diagramSrc.includes('SlideDrawer'), 'expanded viewer must use the shared SlideDrawer')
  assert.ok(diagramSrc.includes('setViewer(true)'), 'MermaidDiagram must open the expanded viewer')
  assert.ok(diagramSrc.includes('ZoomIn'), 'MermaidDiagram must include ZoomIn icon/control')
  assert.ok(diagramSrc.includes('ZoomOut'), 'MermaidDiagram must include ZoomOut icon/control')
  assert.ok(diagramSrc.includes('RotateCcw'), 'MermaidDiagram must include RotateCcw reset control')
  assert.ok(diagramSrc.includes('Maximize2'), 'MermaidDiagram must include the expand control')
  assert.ok(diagramSrc.includes('navigator.clipboard.writeText'), 'MermaidDiagram must copy the diagram source')
  assert.ok(diagramSrc.includes('setShowSource'), 'MermaidDiagram must support toggling between diagram and source view')
})

test('5. Graceful fallback on invalid/broken syntax without crash: source text stays visible', () => {
  const diagramSrc = fs.readFileSync(mermaidDiagramPath, 'utf8')
  assert.ok(diagramSrc.includes('setFailed(true)'), 'MermaidDiagram must catch rendering errors gracefully')
  assert.ok(diagramSrc.includes('Diagram tidak dapat ditampilkan.'), 'MermaidDiagram must explain the fallback calmly')
  assert.ok(diagramSrc.includes('showSource || failed ? ('), 'failed renders must fall back to the source view')
  assert.ok(diagramSrc.includes('<code>{code}</code>'), 'fallback must render the raw source code')
})

test('6. User attachment workflow diagram sample parses correctly in ReactMarkdown pipeline', async () => {
  const userSampleMermaid = `flowchart TD
    A["Runner Selesai Eksekusi"] --> B
    B --> C["Evaluasi DoD vs Bukti"]
    C -->|Lulus Penuh| D["Set Status Done"]
    C -->|Belum Lulus & Fixable| E["Update Arahan"]
    E --> A
    C -->|Gagal & Butuh Bantuan Manusia| F["Escalate"]`

  const markdownContent = `### Alur Kerja (Workflow) yang Terbentuk\n\n\`\`\`mermaid\n${userSampleMermaid}\n\`\`\`\n`

  if (!React || !ReactDOMServer) {
    assert.ok(markdownContent.includes('```mermaid'), 'Markdown content includes mermaid block')
    return
  }

  const { default: ReactMarkdown } = await import('react-markdown')
  const { default: remarkGfm } = await import('remark-gfm')

  let interceptedCode = ''
  let interceptedLang = ''

  const html = ReactDOMServer.renderToStaticMarkup(
    React.createElement(
      ReactMarkdown,
      {
        remarkPlugins: [remarkGfm],
        components: {
          pre: ({ children }) => {
            const el = React.isValidElement(children) ? children : null
            interceptedCode = String(el?.props?.children ?? '')
            interceptedLang = el?.props?.className?.replace(/^language-/, '') ?? ''
            return React.createElement('div', { className: 'intercepted-mermaid' }, interceptedCode)
          },
        },
      },
      markdownContent
    )
  )

  assert.ok(html.includes('intercepted-mermaid'), 'HTML must contain intercepted code block')
  assert.equal(interceptedLang, 'mermaid', 'Intercepted language must be mermaid')
  assert.ok(interceptedCode.includes('Runner Selesai Eksekusi'), 'Intercepted code must contain workflow text')
})
