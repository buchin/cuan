import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { getDistIndexPath } from './helpers/dist-assets.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(__dirname, '..')

test('Navigation menu order: New work, Inbox, Project, Account (Tasks removed from primary nav)', async (t) => {
  const appShellContent = fs.readFileSync(
    path.join(webDir, 'src/components/layout/AppShell.tsx'),
    'utf-8',
  )

  // Verify NAV_ITEMS contains New work, Inbox, Projects (no Tasks, no Contacts)
  const navItemsMatch = appShellContent.match(/const NAV_ITEMS = \[([\s\S]*?)\] as const/)
  assert.ok(navItemsMatch, 'NAV_ITEMS must be defined in AppShell.tsx')

  const navItemsText = navItemsMatch[1]
  const items = [...navItemsText.matchAll(/id:\s*'([^']+)',\s*label:\s*'([^']+)'/g)].map(
    (m) => ({ id: m[1], label: m[2] }),
  )

  // 1. New work (studio)
  // 2. Inbox
  // 3. Projects (Project)
  assert.deepEqual(
    items.map((i) => i.id),
    ['studio', 'inbox', 'projects'],
    'Main rail items must be studio, inbox, projects in exact order without tasks',
  )

  // Tasks must NOT be in NAV_ITEMS or NAV_GROUPS
  assert.ok(
    !items.some((i) => i.id === 'tasks'),
    'Tasks must no longer be in NAV_ITEMS',
  )
  assert.ok(
    !appShellContent.includes("to: '/tasks'"),
    'Tasks must no longer be in NAV_GROUPS',
  )

  // Contacts must NOT be in NAV_ITEMS top rail
  assert.ok(
    !items.some((i) => i.id === 'contacts'),
    'Contacts must no longer be in the top-level main NAV_ITEMS',
  )

  // Verify Settings sits in the bottom-left desktop sidebar footer instead of NavUser profile card
  assert.ok(
    !appShellContent.includes('<NavUser'),
    'AppShell must not render NavUser profile card in desktop sidebar footer',
  )
  assert.ok(
    appShellContent.includes("navButton('settings', 'Settings', Settings)"),
    'AppShell must render Settings navButton in desktop sidebar footer',
  )
  assert.ok(
    appShellContent.includes("currentTab === 'account'"),
    'AppShell must handle active state for account tab',
  )
})

test('Contacts is promoted to Operations navigation group in AppShell (S59-T3)', async (t) => {
  const appShellContent = fs.readFileSync(
    path.join(webDir, 'src/components/layout/AppShell.tsx'),
    'utf-8',
  )

  // Verify AppShell has Contacts entry routing to /contacts in Operations
  assert.ok(
    appShellContent.includes('/contacts'),
    'AppShell must contain link/action navigating to /contacts',
  )
  assert.ok(
    appShellContent.includes("Contacts"),
    'AppShell must display Contacts label',
  )

  // Verify NavUser identity header routes to /account
  const navUserContent = fs.readFileSync(
    path.join(webDir, 'src/components/layout/NavUser.tsx'),
    'utf-8',
  )
  assert.ok(
    navUserContent.includes("navigate('/account')"),
    'NavUser identity header must navigate to /account',
  )

  // Contacts belongs in primary navigation, not a duplicate hidden settings tab.
  const settingsContent = fs.readFileSync(path.join(webDir, 'src/features/settings/SettingsView.tsx'),'utf8')
  assert.ok(settingsContent.includes('<SettingsMasterNav'), 'Settings must retain the shared category navigation')
  assert.ok(!settingsContent.includes("['contacts', t('Contacts')]"), 'Contacts must not be duplicated as a hidden settings tab')

})

test('App.tsx routing for /account, /account/contacts, and backward compatibility', async (t) => {
  const appContent = fs.readFileSync(
    path.join(webDir, 'src/App.tsx'),
    'utf-8',
  )

  // Verify root segment 'account' maps to currentTab 'account'
  assert.ok(
    appContent.includes("case 'account':\n        return 'account'"),
    'App.tsx must resolve root segment account to currentTab account',
  )

  // Verify /account/contacts renders ContactsView
  assert.ok(
    appContent.includes(
      "currentTab === 'account') &&\n            subParam === 'contacts'",
    ) ||
      appContent.includes(
        "currentTab === 'account' && subParam === 'contacts'",
      ),
    'App.tsx must render ContactsView when currentTab is account and subParam is contacts',
  )

  // Verify /account renders SettingsView
  assert.ok(
    appContent.includes(
      "(currentTab === 'settings' || currentTab === 'account') &&\n          subParam !== 'contacts'",
    ) ||
      appContent.includes(
        "currentTab === 'account' && subParam !== 'contacts'",
      ),
    'App.tsx must render SettingsView for /account when subParam is not contacts',
  )

  // Verify existing /contacts route still renders ContactsView (no broken links)
  assert.ok(
    appContent.includes("currentTab === 'contacts'"),
    'App.tsx must support legacy /contacts without broken links',
  )
})

test('All navigation routes have valid targets and no broken links', async (t) => {
  const appContent = fs.readFileSync(path.join(webDir, 'src/App.tsx'), 'utf-8')
  const validTabs = ['chat', 'studio', 'inbox', 'tasks', 'projects', 'account', 'contacts', 'settings']

  for (const tab of validTabs) {
    assert.ok(
      appContent.includes(`case '${tab}':`),
      `Route handler for /${tab} must be present in App.tsx`,
    )
  }

  // Check built html dist exists (enforced when CUAN_REQUIRE_DIST=1)
  const distIndexPath = getDistIndexPath()
  if (distIndexPath !== null) {
    assert.ok(
      fs.existsSync(distIndexPath),
      'Build dist/index.html must exist after build',
    )
  }
})

test('Mobile bottom navigation labels use t() and Indonesian translations match desktop sidebar', () => {
  const appShellContent = fs.readFileSync(
    path.join(webDir, 'src/components/layout/AppShell.tsx'),
    'utf-8',
  )
  const idJson = JSON.parse(
    fs.readFileSync(path.join(webDir, 'src/locales/id.json'), 'utf-8'),
  )

  for (const label of ['Inbox', 'Projects', 'New work', 'Contacts', 'Settings']) {
    assert.ok(
      appShellContent.includes(`aria-label={t('${label}')}`),
      `Mobile bottom nav must localize aria-label for ${label}`,
    )
    assert.ok(
      appShellContent.includes(`{t('${label}')}</span>`),
      `Mobile bottom nav must localize visible label for ${label}`,
    )
  }

  assert.equal(idJson['Projects'], 'Project')
  assert.equal(idJson['Contacts'], 'Kontak')
  assert.equal(idJson['Settings'], 'Pengaturan')
  assert.equal(idJson['New work'], 'Kerja baru')
  assert.equal(idJson['Inbox'], 'Inbox')
})
