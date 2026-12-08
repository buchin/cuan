import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const subPanelPath = path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx')
const appShellPath = path.resolve(__dirname, '../src/components/layout/AppShell.tsx')

const subPanelSource = fs.readFileSync(subPanelPath, 'utf8')
const appShellSource = fs.readFileSync(appShellPath, 'utf8')

test('1. Inbox header uses shared PageTitle matching main pages (Project, Contacts, Settings)', () => {
  assert.ok(
    subPanelSource.includes("import { PageHeader, PageHeaderBrand, PageTitle } from '../../components/layout/PageHeader'"),
    'InboxSubPanel must import PageTitle from PageHeader',
  )
  assert.ok(
    subPanelSource.includes('<PageTitle>{t(\'Inbox\')}</PageTitle>'),
    'InboxSubPanel must render Inbox heading with PageTitle',
  )
  assert.ok(
    !subPanelSource.includes('<h2 className="min-w-0 truncate text-sm font-semibold tracking-tight text-foreground">{t(\'Inbox\')}</h2>'),
    'InboxSubPanel must not use small text-sm h2 for Inbox heading',
  )
  assert.ok(
    appShellSource.includes('<PageTitle>'),
    'AppShell must use PageTitle for main pages',
  )
})

test('2. Top-right + button is removed from Inbox navbar while New work (Kerja baru) remains in navigation', () => {
  assert.ok(
    !subPanelSource.includes('<Plus className="h-4 w-4" />') &&
    !subPanelSource.includes("label={t('New message')}"),
    'InboxSubPanel must not render the + New message button in top-right navbar',
  )
  assert.ok(
    appShellSource.includes("id: 'studio', label: 'New work'") &&
    appShellSource.includes("to: '/studio'"),
    'AppShell must retain New work (Kerja baru) navigation to /studio',
  )
})

test('3. Search and filter toolbar is collapsed by default and toggled by top-right Search button', () => {
  assert.ok(
    subPanelSource.includes('const [searchOpen, setSearchOpen] = useState(false)'),
    'InboxSubPanel must initialize searchOpen to false for idle state',
  )
  assert.ok(
    subPanelSource.includes('aria-expanded={searchOpen}') &&
    subPanelSource.includes('aria-pressed={searchOpen}') &&
    subPanelSource.includes('aria-controls="inbox-search-toolbar"') &&
    subPanelSource.includes("searchOpen && 'rounded-md bg-muted'") &&
    subPanelSource.includes('<Search className="h-4 w-4" />'),
    'InboxSubPanel must render a Search toggle button with clear active state in the top-right navbar',
  )
  assert.ok(
    subPanelSource.includes('{searchOpen && (') &&
    subPanelSource.includes('id="inbox-search-toolbar"'),
    'InboxSubPanel must conditionally render search & filter toolbar only when searchOpen is true',
  )
  assert.ok(
    subPanelSource.includes('searchInputRef.current?.focus()') &&
    !subPanelSource.includes("label={t('Close')}"),
    'InboxSubPanel must auto-focus search input and omit redundant outer Close button',
  )
  assert.ok(
    subPanelSource.includes("aria-label={t('Clear search')}") &&
    subPanelSource.includes("event.key === 'Escape'"),
    'InboxSubPanel must provide an in-input clear button when text is entered and support Escape to close',
  )
  assert.ok(
    subPanelSource.includes('hasActiveSearchOrFilter') &&
    subPanelSource.includes('active={searchOpen || hasActiveSearchOrFilter}'),
    'InboxSubPanel must show an active visual indicator when search or project filter is active',
  )
})
