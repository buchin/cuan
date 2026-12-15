import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const contactsViewPath = path.resolve(__dirname, '../src/features/contacts/ContactsView.tsx')
const contactsSource = fs.readFileSync(contactsViewPath, 'utf8')

test('1. Contacts search is collapsed by default and toggled by a Search icon button with active indicator', () => {
  assert.ok(
    contactsSource.includes('const [searchOpen, setSearchOpen] = useState(false)'),
    'ContactsView must initialize searchOpen to false',
  )
  assert.ok(
    contactsSource.includes('aria-expanded={searchOpen}') &&
      contactsSource.includes('aria-pressed={searchOpen}') &&
      contactsSource.includes('aria-controls="contacts-search-toolbar"') &&
      contactsSource.includes("searchOpen && 'bg-muted'") &&
      contactsSource.includes('<Search className="h-4 w-4" />'),
    'ContactsView must render a Search toggle button with clear active styling',
  )
  assert.ok(
    contactsSource.includes('hasActiveSearchOrFilter') &&
      contactsSource.includes('active={searchOpen || hasActiveSearchOrFilter}'),
    'ContactsView must show an active indicator when search is open or query/filter/archive is active',
  )
  assert.ok(
    contactsSource.includes('<PageHeader className="relative">') &&
      contactsSource.includes('<PageTitle>{t(\'Contacts\')}</PageTitle>'),
    'ContactsView must render controls in unified PageHeader',
  )
  assert.ok(
    contactsSource.includes('{!loading && hasActiveSearchOrFilter && (') &&
      contactsSource.includes('aria-controls="contact-filters"') &&
      contactsSource.includes("t('Archived contacts')"),
    'ContactsView must only show contact count when search/filter/archive is active and place Archive inside Filter menu',
  )
})

test('2. Contacts search renders in a dedicated full-row container when open and supports Escape and in-input clear', () => {
  assert.ok(
    contactsSource.includes('{searchOpen && (') &&
      contactsSource.includes('id="contacts-search-toolbar"'),
    'ContactsView must render #contacts-search-toolbar only when searchOpen is true',
  )
  assert.ok(
    contactsSource.includes('searchInputRef.current?.focus()') &&
      contactsSource.includes("event.key === 'Escape'") &&
      contactsSource.includes('setSearchOpen(false)'),
    'ContactsView must focus search input on open and close on Escape',
  )
  assert.ok(
    contactsSource.includes("aria-label={t('Clear search')}") &&
      contactsSource.includes('[&::-webkit-search-cancel-button]:hidden'),
    'ContactsView must render an in-input clear button only when query is non-empty',
  )
  assert.ok(
    contactsSource.includes("aria-label={t('Search contacts and notes')}"),
    'ContactsView must preserve the Search contacts and notes aria-label',
  )
  assert.ok(
    contactsSource.includes('{!loading && hasActiveSearchOrFilter && (') &&
      contactsSource.includes('aria-controls="contact-filters"') &&
      contactsSource.includes("t('Archived contacts')"),
    'ContactsView must only show contact count when search/filter/archive is active and place Archive inside Filter menu',
  )
})
