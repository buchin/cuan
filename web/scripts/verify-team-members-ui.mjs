import fs from 'node:fs/promises'
import path from 'node:path'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const chromium = loadChromium()
const output = path.resolve(process.argv[2])
if (!process.argv[2]) throw new Error('Provide a private output directory')
await fs.mkdir(output, { recursive: true })

const entry = `
import React from 'react';
import { createRoot } from 'react-dom/client';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { DetailLayout } from '/src/components/layout/DetailLayout.tsx';
import { TeamMembersView } from '/src/features/team/TeamMembersView.tsx';
import '/src/index.css';
createRoot(document.getElementById('root')).render(
  React.createElement(AuthProvider, null,
    React.createElement(LanguageProvider, null,
      React.createElement('main', { className: 'p-4 md:p-6' },
        React.createElement(DetailLayout, null,
          React.createElement(TeamMembersView, { showHeading: false })
        )
      )
    )
  )
);
`

const initialMembers = [
  { id: 'owner_admin', name: 'Alya Workspace', email: 'alya@example.com', role: 'owner', is_active: true, status: 'active', created_at: '2026-01-12T00:00:00Z' },
  { id: 'staff_1', name: 'Bima Santoso', email: 'bima@example.com', role: 'member', is_active: true, status: 'active', created_at: '2026-02-10T00:00:00Z' },
  { id: 'staff_2', name: 'Citra Lestari', email: 'citra@example.com', role: 'member', is_active: true, status: 'active', created_at: '2026-03-04T00:00:00Z' },
]
const initialInvitations = [
  { id: 'invite_1', email: 'dani@example.com', role: 'member', expires_at: '2027-01-01T00:00:00Z', accepted_at: null, created_at: '2026-12-20T00:00:00Z' },
]
let members = structuredClone(initialMembers)
let invitations = structuredClone(initialInvitations)

const webRoot = path.resolve('web')
const distAssets = path.join(webRoot, 'dist/assets')
const cssName = (await fs.readdir(distAssets)).find((name) => name.startsWith('style-') && name.endsWith('.css'))
if (!cssName) throw new Error('Build the frontend before capturing team member UI screenshots')
const compiledCss = await fs.readFile(path.join(distAssets, cssName), 'utf8')
const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'team-members-real-component-fixture',
    enforce: 'pre',
    resolveId(id) {
      if (id === '/__team_members_fixture.jsx') return '\0team-members-fixture-entry.jsx'
    },
    load(id) {
      if (id === '\0team-members-fixture-entry.jsx') return entry
    },
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        const json = (body) => {
          res.statusCode = 200
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify(body))
        }
        if (req.url === '/api/v1/auth/status') return json({ setup_required: false })
        if (req.url === '/api/v1/auth/me') return json({ user: { id: 'owner_admin', email: 'alya@example.com', role: 'owner' } })
        if (req.url === '/api/v1/team/members') return json({ members, invitations })
        if (req.url === '/api/v1/team/invites' && req.method === 'POST') {
          let raw = ''
          for await (const chunk of req) raw += chunk
          const body = JSON.parse(raw)
          const invitation = {
            id: 'invite_new', email: body.email, role: body.role,
            expires_at: '2027-01-01T00:00:00Z', accepted_at: null,
            created_at: '2026-12-27T00:00:00Z',
          }
          invitations.push(invitation)
          return json({ status: 'created', invitation, token: 'fixture-token', invite_url: '/invite/accept?token=fixture-token' })
        }
        const deleteMember = req.url?.match(/^\/api\/v1\/team\/members\/([^/]+)$/)
        if (deleteMember && req.method === 'DELETE') {
          const index = members.findIndex((member) => member.id === decodeURIComponent(deleteMember[1]))
          if (index >= 0) members.splice(index, 1)
          return json({ status: 'ok', message: 'Member removed' })
        }
        const deleteInvite = req.url?.match(/^\/api\/v1\/team\/invites\/([^/]+)$/)
        if (deleteInvite && req.method === 'DELETE') {
          const index = invitations.findIndex((invite) => invite.id === decodeURIComponent(deleteInvite[1]))
          if (index >= 0) invitations.splice(index, 1)
          return json({ status: 'ok', message: 'Invite revoked' })
        }
        if (req.url === '/') {
          res.setHeader('Content-Type', 'text/html')
          res.end(await server.transformIndexHtml('/', `<html><head><meta name="viewport" content="width=device-width, initial-scale=1.0"><style>${compiledCss}</style></head><body><div id="root"></div><script type="module" src="/__team_members_fixture.jsx"></script></body></html>`))
          return
        }
        next()
      })
    },
  }],
  logLevel: 'error',
})

const checks = []
function check(name, actual, expected) {
  const ok = actual === expected
  checks.push(ok)
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}: ${String(actual)}${ok ? '' : ` (expected ${String(expected)})`}`)
  if (!ok) throw new Error(name)
}

await server.listen()
const address = server.httpServer.address()
const origin = `http://127.0.0.1:${address.port}/`
let browser
try {
  browser = await chromium.launch(chromiumLaunchOptions())
  for (const width of [390, 1440]) {
    members = structuredClone(initialMembers)
    invitations = structuredClone(initialInvitations)
    const context = await browser.newContext({ viewport: { width, height: 1000 }, isMobile: width === 390 })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'light')
      localStorage.setItem('cuan_token', 'fixture-owner-token')
    })
    const page = await context.newPage()
    page.on('pageerror', (error) => console.error(`Browser error at ${width}px: ${error.message}`))
    await page.goto(origin)
    const count = page.getByText('Menampilkan 4 item', { exact: true })
    try {
      await count.waitFor({ state: 'visible', timeout: 15000 })
    } catch (error) {
      console.error(`Rendered page at ${width}px: ${(await page.locator('body').innerText()).slice(0, 500)}`)
      throw error
    }
    await page.getByRole('group', { name: 'Saring anggota tim' }).waitFor({ state: 'visible' })
    check(`All filter starts active at ${width}px`, await page.getByRole('button', { name: 'Semua', exact: true }).getAttribute('aria-pressed'), 'true')
    check(`Default count includes members and invitations at ${width}px`, await count.isVisible(), true)
    for (const label of ['Semua', 'Pemilik', 'Anggota', 'Undangan menunggu']) {
      check(`${label} filter visible at ${width}px`, await page.getByRole('button', { name: label, exact: true }).isVisible(), true)
    }
    const inviteRow = page.getByRole('listitem').filter({ hasText: 'dani@example.com' })
    const inviteLayout = await inviteRow.evaluate((row) => {
      const email = Array.from(row.querySelectorAll('span')).find((el) => el.textContent?.trim() === 'dani@example.com')
      const pendingBadge = Array.from(row.querySelectorAll('[data-badge="true"]')).find((el) => el.textContent?.trim() === 'Menunggu Konfirmasi')
      const roleBadge = Array.from(row.querySelectorAll('[data-badge="true"]')).find((el) => el.textContent?.trim().toLowerCase() === 'member')
      const emailRect = email?.getBoundingClientRect()
      const pendingRect = pendingBadge?.getBoundingClientRect()
      const roleRect = roleBadge?.getBoundingClientRect()
      return {
        emailFits: Boolean(email && email.scrollWidth <= email.clientWidth + 1),
        pendingSingleLine: Boolean(pendingRect && pendingRect.height <= 28),
        roleSingleLine: Boolean(roleRect && roleRect.height <= 28),
        badgesBelowEmail: Boolean(emailRect && pendingRect && pendingRect.top >= emailRect.bottom - 1),
        withinRow: Boolean(pendingRect && roleRect && pendingRect.right <= row.getBoundingClientRect().right + 1 && roleRect.right <= row.getBoundingClientRect().right + 1),
      }
    })
    check(`Pending invitation email is not truncated at ${width}px`, inviteLayout.emailFits, true)
    check(`Pending invitation status badge stays single-line at ${width}px`, inviteLayout.pendingSingleLine, true)
    check(`Pending invitation role badge stays single-line at ${width}px`, inviteLayout.roleSingleLine, true)
    check(`Pending invitation badges stay within row bounds at ${width}px`, inviteLayout.withinRow, true)
    if (width === 390) {
      check(`Pending invitation badges stack below email at ${width}px`, inviteLayout.badgesBelowEmail, true)
      const memberDotVisible = await page.getByRole('listitem').filter({ hasText: 'alya@example.com' }).evaluate((row) => {
        const dot = Array.from(row.querySelectorAll('span[aria-hidden="true"]')).find((el) => el.textContent?.trim() === '·')
        return dot ? getComputedStyle(dot).display !== 'none' : false
      })
      check(`Active member separator dot is hidden on mobile at ${width}px`, memberDotVisible, false)
    }
    const activeBorderColor = await page.getByRole('button', { name: 'Semua', exact: true }).evaluate((el) => getComputedStyle(el).borderBottomColor)
    await page.screenshot({ path: path.join(output, `team-members-default-${width}.png`), fullPage: true })

    const filters = [
      ['Pemilik', 1],
      ['Anggota', 2],
      ['Undangan menunggu', 1],
      ['Semua', 4],
    ]
    for (const [label, expected] of filters) {
      await page.getByRole('button', { name: label, exact: true }).click()
      check(`${label} filter count at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), `Menampilkan ${expected} item`)
    }
    await page.getByRole('button', { name: 'Pemilik', exact: true }).click()
    await page.waitForFunction((expectedColor) => {
      const buttons = Array.from(document.querySelectorAll('[role="group"] button'))
      const selected = buttons.find((button) => button.textContent?.trim() === 'Pemilik')
      const all = buttons.find((button) => button.textContent?.trim() === 'Semua')
      return selected?.getAttribute('aria-pressed') === 'true' &&
        all?.getAttribute('aria-pressed') === 'false' &&
        selected !== undefined && getComputedStyle(selected).borderBottomColor === expectedColor &&
        all !== undefined && getComputedStyle(all).borderBottomColor === 'rgba(0, 0, 0, 0)'
    }, activeBorderColor)
    check(`Owner filter is active before screenshot at ${width}px`, await page.getByRole('button', { name: 'Pemilik', exact: true }).getAttribute('aria-pressed'), 'true')
    check(`All filter is inactive before owner screenshot at ${width}px`, await page.getByRole('button', { name: 'Semua', exact: true }).getAttribute('aria-pressed'), 'false')
    check(`Owner filter underline settled at ${width}px`, await page.getByRole('button', { name: 'Pemilik', exact: true }).evaluate((el) => getComputedStyle(el).borderBottomColor), activeBorderColor)
    check(`All filter underline cleared at ${width}px`, await page.getByRole('button', { name: 'Semua', exact: true }).evaluate((el) => getComputedStyle(el).borderBottomColor), 'rgba(0, 0, 0, 0)')
    check(`Owner filter shows only owner at ${width}px`, await page.getByRole('listitem').count(), 1)
    await page.screenshot({ path: path.join(output, `team-members-filtered-${width}.png`), fullPage: true })

    await page.getByRole('button', { name: 'Anggota', exact: true }).click()
    await page.getByPlaceholder('Cari nama atau email staf…').fill('bima')
    const matchingMember = page.getByRole('listitem').filter({ hasText: 'Bima Santoso' })
    check(`Combined member filter and matching search keeps Bima at ${width}px`, await matchingMember.count(), 1)
    check(`Combined member filter and matching search count is one at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 1 item')
    await page.getByPlaceholder('Cari nama atau email staf…').fill('tidak-ada')
    await page.getByText('Tidak ada anggota atau undangan yang cocok dengan pencarian atau saringan ini.', { exact: true }).waitFor({ state: 'visible' })
    check(`Combined member filter and search reaches zero at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 0 item')
    const filterGroup = page.getByRole('group', { name: 'Saring anggota tim' })
    for (const label of ['Semua', 'Pemilik', 'Anggota', 'Undangan menunggu']) {
      const control = filterGroup.getByRole('button', { name: label, exact: true })
      const bounds = await control.boundingBox()
      check(`${label} filter remains visible in empty state at ${width}px`, await control.isVisible(), true)
      check(`${label} filter stays within viewport at ${width}px`, bounds !== null && bounds.x >= 0 && bounds.x + bounds.width <= width, true)
    }
    check(`Empty state has one reset action at ${width}px`, await page.getByRole('button', { name: 'Tampilkan semua anggota', exact: true }).count(), 1)
    await page.getByRole('button', { name: 'Anggota', exact: true }).click()
    check(`Member filter remains active in empty screenshot at ${width}px`, await page.getByRole('button', { name: 'Anggota', exact: true }).getAttribute('aria-pressed'), 'true')
    await page.getByText('Menampilkan 0 item', { exact: true }).click()
    await page.screenshot({ path: path.join(output, `team-members-empty-${width}.png`), fullPage: true })
    await page.getByRole('button', { name: 'Tampilkan semua anggota', exact: true }).click()
    check(`Reset clears search and restores All at ${width}px`, await page.getByPlaceholder('Cari nama atau email staf…').inputValue(), '')
    check(`Reset restores all visible items at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 4 item')
    check(`Reset restores All selected at ${width}px`, await page.getByRole('button', { name: 'Semua', exact: true }).getAttribute('aria-pressed'), 'true')

    await page.getByRole('button', { name: 'Undang Anggota', exact: true }).click()
    const inviteDialog = page.getByRole('dialog', { name: 'Undang Anggota Tim' })
    await inviteDialog.waitFor({ state: 'visible' })
    await inviteDialog.locator('#invite-email').fill('erika@example.com')
    await inviteDialog.locator('input[name="invite-role"][value="owner"]').check()
    await inviteDialog.getByRole('button', { name: 'Buat Tautan Undangan' }).click()
    await page.getByRole('dialog', { name: 'Tautan Undangan Siap' }).waitFor({ state: 'visible' })
    const createdInviteRow = page.getByRole('listitem').filter({ hasText: 'erika@example.com' })
    check(`Invite creation flow completes at ${width}px`, await createdInviteRow.count(), 1)
    check(`Invite role selection persists as owner at ${width}px`, await createdInviteRow.getByText('owner', { exact: true }).isVisible(), true)
    await page.getByRole('dialog', { name: 'Tautan Undangan Siap' }).getByRole('button', { name: 'Selesai' }).click()
    check(`Invite creation updates visible count at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 5 item')

    const bimaRow = page.getByRole('listitem').filter({ hasText: 'Bima Santoso' })
    page.once('dialog', (dialog) => dialog.accept())
    await bimaRow.getByRole('button', { name: 'Hapus Akses' }).click()
    await bimaRow.waitFor({ state: 'detached' })
    await page.getByText('Menampilkan 4 item', { exact: true }).waitFor({ state: 'visible' })
    check(`Member removal flow updates visible count at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 4 item')

    const daniRow = page.getByRole('listitem').filter({ hasText: 'dani@example.com' })
    page.once('dialog', (dialog) => dialog.accept())
    await daniRow.getByRole('button', { name: 'Cabut' }).click()
    await daniRow.waitFor({ state: 'detached' })
    await page.getByText('Menampilkan 3 item', { exact: true }).waitFor({ state: 'visible' })
    check(`Invitation revoke flow updates visible count at ${width}px`, await page.locator('[aria-live="polite"]').innerText(), 'Menampilkan 3 item')
    await context.close()
  }
} finally {
  await browser?.close()
  server.httpServer.closeAllConnections()
  await server.close()
}

console.log(`Verified ${checks.length} team member UI assertions with the real TeamMembersView component.`)
