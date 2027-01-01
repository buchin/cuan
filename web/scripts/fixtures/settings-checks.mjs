// Isolated Playwright assertions for Settings, Apps & Skills, Integrations,
// Instabox runner controls, Account, and Personal Access Tokens.
import fs from 'node:fs/promises'
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runSettingsAndAccountChecks({
  page,
  output,
  origin,
  width,
  checks,
  shouldCapture,
  setupTimeoutMs,
  wantsArea,
  settingsNav,
  settingsSignOut,
  agents,
  state,
}) {
  if(wantsArea('settings')){
  await page.goto(new URL('/settings', origin).href, { waitUntil: 'domcontentloaded' })
  await settingsNav.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await settingsSignOut.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const categoryTitles = await settingsNav.locator('h3').allInnerTexts()
  assert.equal(categoryTitles.length, 4, `Settings must render 4 categories, got ${JSON.stringify(categoryTitles)}`)
  assert.ok(/WORKSPACE\s*&\s*(SISTEM|SYSTEM)/i.test(categoryTitles[0]), `First Settings category must be Workspace & System, got "${categoryTitles[0]}"`)
  assert.ok(/AI/i.test(categoryTitles[1]), `Second Settings category must be AI Intelligence & Memory, got "${categoryTitles[1]}"`)
  assert.ok(/KONEKTIVITAS|CONNECTIVITY/i.test(categoryTitles[2]), `Third Settings category must be Connectivity & Relations, got "${categoryTitles[2]}"`)
  assert.ok(/AKUN\s*PERSONAL|PERSONAL\s*ACCOUNT/i.test(categoryTitles[3]), `Last Settings category must be Personal Account, got "${categoryTitles[3]}"`)
  const lastCategoryHasSignOut = await settingsNav.locator('> div').last().getByTestId('settings-sign-out').count()
  assert.equal(lastCategoryHasSignOut, 1, 'Sign out button must live inside the last (Personal Account) Settings category')
  const lastNavLinkBox = await settingsNav.locator('a').last().boundingBox()
  const signOutBox = await settingsSignOut.boundingBox()
  assert.ok(lastNavLinkBox && signOutBox && signOutBox.y > lastNavLinkBox.y, 'Sign out button must appear below the last Settings link')
  if (width >= 1200) {
    const desktopNav = page.locator('nav.primary-navigation')
    const activeSettings = desktopNav.locator('> .border-t .nav-action[data-nav-tone="settings"][aria-current="page"]')
    await activeSettings.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const activeSettingsItem = settingsNav.locator('a[aria-current="page"]')
    await activeSettingsItem.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    assert.equal(await activeSettingsItem.getAttribute('href'), '/settings/general', 'Desktop /settings must activate General (Umum) by default')
  }
  await page.screenshot({ path: path.join(output, `settings-${width}.png`), fullPage: true })
  if (width < 1200) {
    await settingsSignOut.evaluate((el) => {
      let scroller = el.parentElement
      while (scroller && scroller !== document.documentElement) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight) {
          scroller.scrollTop = scroller.scrollHeight
          break
        }
        scroller = scroller.parentElement
      }
    })
    const bottomNavBox = await page.locator('nav.bottom-navigation').boundingBox()
    const signOutAfterScrollBox = await settingsSignOut.boundingBox()
    assert.ok(
      bottomNavBox && signOutAfterScrollBox && signOutAfterScrollBox.y + signOutAfterScrollBox.height <= bottomNavBox.y + 1,
      `Mobile Sign out button must scroll completely clear above the bottom navigation bar (signOut=${JSON.stringify(signOutAfterScrollBox)}, bottomNav=${JSON.stringify(bottomNavBox)})`,
    )
    await page.screenshot({ path: path.join(output, `settings-bottom-${width}.png`), fullPage: true })
  }

  if(shouldCapture(path.join(output,`apps-skills-${width}.png`))){
    await page.goto(new URL('/settings/apps-skills', origin).href, { waitUntil: 'domcontentloaded' })
    const setupNotice=page.getByTestId('google-oauth-setup-required')
    await setupNotice.waitFor({state:'visible'})
    await setupNotice.getByText('Google Workspace perlu disiapkan sekali sebelum bisa disambungkan.',{exact:true}).waitFor({state:'visible'})
    const googleAdminSetup=page.getByTestId('google-oauth-admin-setup')
    const googleAdminSummary=googleAdminSetup.locator('summary')
    await googleAdminSummary.waitFor({state:'visible'})
    assert.equal(await googleAdminSummary.innerText(),'Pengaturan OAuth Google Workspace','Google setup should be one calm progressive disclosure')
    assert.equal(await googleAdminSetup.locator('form').count(),1,'Owner setup must expose a real saved-configuration form')
    await googleAdminSetup.getByText('Buat klien OAuth aplikasi Web di Google Cloud, lalu masukkan ID dan rahasianya di sini. Cuan mengenkripsi rahasia dan tidak akan menampilkannya lagi.',{exact:true}).waitFor({state:'visible'})
    const googleRedirectURI=new URL('/api/v1/integrations/google-workspace/oauth/callback',origin).href
    assert.equal(await googleAdminSetup.getByTestId('google-oauth-redirect-url').inputValue(),googleRedirectURI,'Google callback must be generated from the active Cuan origin')
    for (const appId of ['google_sheets','google_drive','google_tasks','google_gmail','google_calendar','google_docs','google_chat','google_slides','google_people']) {
      assert.equal(await page.getByTestId(`connect-btn-${appId}`).count(),0,`${appId} must not offer a dead-end connect action before Google setup is saved`)
    }
    checks.push({width,apps_skills_google_oauth_setup_details:true})
    if (shouldCapture(path.join(output,`apps-skills-${width}.png`))) {
      await page.screenshot({path:path.join(output,`apps-skills-${width}.png`),fullPage:true})
    }
    await googleAdminSetup.getByTestId('google-oauth-client-id').fill('fixture-google-client.apps.googleusercontent.com')
    await googleAdminSetup.getByTestId('google-oauth-client-secret').fill('fixture-google-client-secret')
    const saveGoogleOAuthResponse=page.waitForResponse(response=>response.url().includes('/api/v1/integrations/google-workspace/oauth/config')&&response.request().method()==='PUT')
    await googleAdminSetup.getByTestId('save-google-oauth-setup').click()
    const savedGoogleOAuthResponse=await saveGoogleOAuthResponse
    assert.equal(savedGoogleOAuthResponse.status(),200,'Google OAuth settings must save through the owner settings API')
    assert.deepEqual(state.lastGoogleOAuthConfigPayload,{
      client_id:'fixture-google-client.apps.googleusercontent.com',
      client_secret:'fixture-google-client-secret',
      redirect_url:googleRedirectURI,
    },'Google setup must save its client values and canonical callback URL')
    assert.equal(await googleAdminSetup.getByTestId('google-oauth-client-secret').inputValue(),'','Saved client secret must be cleared from the form')
    assert.equal((await page.locator('body').innerText()).includes('fixture-google-client-secret'),false,'Client secret must not be echoed by the page after saving')
    for (const appId of ['google_sheets','google_drive','google_tasks','google_gmail','google_calendar','google_docs','google_chat','google_slides','google_people']) {
      assert.equal(await page.getByTestId(`connect-btn-${appId}`).count(),1,`${appId} must become connectable after shared setup is saved`)
    }
    await page.getByText('Google Sheets',{exact:true}).first().waitFor({state:'visible'})
    await page.getByTestId('app-card-google_sheets').evaluate((el) => {
      let scroller = el.parentElement
      while (scroller && scroller !== document.documentElement) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight) {
          scroller.scrollTop = 0
          break
        }
        scroller = scroller.parentElement
      }
    })
    const addMCPConnector = page.getByRole('button', { name: 'Hubungkan alat', exact: true })
    await addMCPConnector.waitFor({ state: 'visible' })
    await addMCPConnector.click()
    const mcpModal = page.getByTestId('remote-mcp-modal')
    await mcpModal.waitFor({ state: 'visible' })
    await mcpModal.getByRole('heading', { name: 'Hubungkan alat dari layanan lain', exact: true }).waitFor({ state: 'visible' })
    const advancedMCPSettings = mcpModal.getByTestId('remote-mcp-advanced-toggle')
    assert.equal(await advancedMCPSettings.getAttribute('aria-expanded'), 'false', 'New MCP connectors must open with advanced settings collapsed')
    const mcpName = mcpModal.locator('#remote-mcp-name')
    const mcpURL = mcpModal.locator('#remote-mcp-url')
    assert.equal(await mcpURL.count(), 1, 'The endpoint URL must stay visible in the simple setup')
    assert.equal(await mcpModal.locator('#remote-mcp-project').count(), 1, 'Project scope must stay visible in the simple setup')
    assert.equal(await mcpModal.locator('#remote-mcp-transport').count(), 0, 'Transport details must be hidden until advanced settings are opened')
    assert.equal(await mcpModal.locator('#remote-mcp-apikey').count(), 0, 'Credentials must be hidden until advanced settings are opened')
    await mcpModal.getByText('Hubungkan server MCP, lalu pilih proyek Cuan yang dapat memakai alatnya. Opsi masuk dan akses jaringan privat ada di pengaturan lanjutan.', { exact: true }).waitFor({ state: 'visible' })
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-connection-${width}.png`), fullPage: true })
    await advancedMCPSettings.click()
    assert.equal(await advancedMCPSettings.getAttribute('aria-expanded'), 'true', 'The advanced disclosure must expose its open state')
    await mcpModal.locator('#remote-mcp-transport').waitFor({ state: 'visible' })
    const privateNetworkToggle = mcpModal.locator('#remote-mcp-private-network')
    await privateNetworkToggle.waitFor({ state: 'visible' })
    await mcpModal.getByText('Konektor ini dapat menjangkau alamat privat di host Cuan. Aktifkan hanya untuk server MCP tepercaya.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await privateNetworkToggle.isChecked(), false, 'Private network access must remain off by default for a new connector')
    await privateNetworkToggle.check()
    const headerName = mcpModal.locator('#remote-mcp-header-name-0')
    const headerValue = mcpModal.locator('#remote-mcp-header-value-0')
    await mcpName.fill('Catatan proyek')
    await mcpURL.fill('https://mcp.example.test/mcp')
    await headerName.fill('X-API-Key')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await mcpModal.getByRole('alert').getByText('Isi nama dan nilai untuk setiap header tambahan.').waitFor({ state: 'visible' })
    await headerValue.fill('fixture-secret-value')
    assert.equal(await mcpModal.getByRole('alert').count(), 0, 'Correcting the custom header must clear the stale validation message')
    await mcpModal.getByRole('button', { name: 'Tambah header lain', exact: true }).click()
    const secondHeaderName = mcpModal.locator('#remote-mcp-header-name-1')
    await secondHeaderName.fill('X-API-Key')
    await mcpModal.locator('#remote-mcp-header-value-1').fill('fixture-tenant-value')
    assert.equal(await mcpModal.getByTestId('remote-mcp-header-row').count(), 2, 'MCP connector form must support multiple custom headers')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await mcpModal.getByRole('alert').getByText('Setiap header autentikasi harus memiliki nama yang unik.').waitFor({ state: 'visible' })
    await secondHeaderName.fill('X-Tenant-ID')
    assert.equal(await mcpModal.getByRole('alert').count(), 0, 'Correcting duplicate header names must clear the validation message')
    await mcpModal.getByRole('button', { name: 'Tambah header lain', exact: true }).waitFor({ state: 'visible' })
    await mcpModal.getByTestId('submit-remote-mcp-btn').waitFor({ state: 'visible' })
    await mcpModal.getByRole('button', { name: 'Batal', exact: true }).waitFor({ state: 'visible' })
    await mcpModal.getByText('Hubungkan server MCP, lalu pilih proyek Cuan yang dapat memakai alatnya. Opsi masuk dan akses jaringan privat ada di pengaturan lanjutan.', { exact: true }).waitFor({ state: 'visible' })
    await headerName.waitFor({ state: 'visible' })
    await headerValue.waitFor({ state: 'visible' })
    const modalBox = await mcpModal.boundingBox()
    assert.ok(modalBox && modalBox.x >= 0 && modalBox.y >= 0 && modalBox.x + modalBox.width <= width + 1,
      `MCP connection dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(modalBox)})`)
    const connectMCPResponse = page.waitForResponse(response => response.url().includes('/api/v1/apps/connect-remote') && response.request().method() === 'POST')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await connectMCPResponse
    await mcpModal.waitFor({ state: 'detached' })
    assert.deepEqual(state.lastRemoteMCPPayload?.headers, {'X-API-Key':'fixture-secret-value','X-Tenant-ID':'fixture-tenant-value'}, 'Connector request must submit every custom authentication header')
    assert.equal(state.lastRemoteMCPPayload?.allow_private_network, true, 'Manual MCP connections must submit the explicit per-connector network permission')
    await page.getByRole('status').getByText('Konektor MCP berhasil terhubung.', { exact: true }).waitFor({ state: 'visible' })
    const contextCard = page.getByTestId('app-card-remote-mcp-example')
    await contextCard.getByText('Catatan proyek', { exact: true }).waitFor({ state: 'visible' })
    await contextCard.getByText('Menyediakan sumber informasi atau prompt bagi agen.', { exact: true }).waitFor({ state: 'visible' })
    await contextCard.getByTestId('app-capabilities-btn-remote-mcp-example').click()
    const contextDrawer = page.getByTestId('app-detail-drawer')
    await contextDrawer.getByRole('heading', { name: 'Tool yang dapat dijalankan', exact: true }).waitFor({ state: 'visible' })
    await contextDrawer.getByText('Konektor ini menyediakan sumber informasi atau prompt.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await contextDrawer.getByTestId('app-detail-capabilities-list').count(), 0, 'Context-only MCP connector must not advertise an executable tool')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-context-${width}.png`), fullPage: true })
    await contextDrawer.getByTestId('app-detail-drawer-close').click()
    await contextDrawer.waitFor({ state: 'hidden' })
    state.connectedContextApp=null
    checks.push({width,apps_skills_mcp_context_only:true})
    checks.push({width,apps_skills_mcp_custom_header_form:true})
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const oauthMCPModal = page.getByTestId('remote-mcp-modal')
    await oauthMCPModal.waitFor({ state: 'visible' })
    await oauthMCPModal.locator('#remote-mcp-name').fill('OAuth connector')
    await oauthMCPModal.locator('#remote-mcp-url').fill('https://oauth-mcp.example.test/mcp')
    await oauthMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await oauthMCPModal.locator('#remote-mcp-auth-mode').selectOption('oauth')
    const oauthPrivateNetworkToggle = oauthMCPModal.locator('#remote-mcp-private-network')
    await oauthPrivateNetworkToggle.waitFor({ state: 'visible' })
    await oauthPrivateNetworkToggle.check()
    await oauthMCPModal.getByText('Cuan akan membuka halaman masuk penyedia. Akses disimpan dengan aman di instalasi Cuan ini.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await oauthMCPModal.locator('#remote-mcp-transport option[value="sse"]').isDisabled(), true, 'OAuth sign-in must keep the standard Streamable HTTP transport selected')
    assert.equal(await oauthMCPModal.locator('#remote-mcp-apikey').count(), 0, 'OAuth sign-in must not ask users to paste a token')
    assert.equal(await oauthMCPModal.getByTestId('remote-mcp-oauth-client-setup').locator('#remote-mcp-oauth-client-id').isVisible(), false, 'Pre-registered OAuth client details must stay collapsed by default')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').waitFor({ state: 'visible' })
    const oauthModalBox = await oauthMCPModal.boundingBox()
    assert.ok(oauthModalBox && oauthModalBox.x >= 0 && oauthModalBox.y >= 0 && oauthModalBox.x + oauthModalBox.width <= width + 1,
      `MCP OAuth dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(oauthModalBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-oauth-connection-${width}.png`), fullPage: true })
    const oauthClientSetup = oauthMCPModal.getByTestId('remote-mcp-oauth-client-setup')
    await oauthClientSetup.locator('summary').click()
    const oauthCallbackURL = oauthClientSetup.getByTestId('remote-mcp-oauth-callback-url')
    await oauthCallbackURL.waitFor({ state: 'visible' })
    assert.equal(await oauthCallbackURL.inputValue(), new URL('/api/v1/apps/connect-remote/oauth/callback', origin).href, 'The OAuth setup must show the callback URL owned by this Cuan installation')
    const oauthClientSecret = oauthClientSetup.getByTestId('remote-mcp-oauth-client-secret')
    await oauthClientSecret.fill('fixture-mcp-client-secret')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').click()
    await oauthMCPModal.getByRole('alert').getByText('Isi client ID OAuth sebelum secret-nya.', { exact: true }).waitFor({ state: 'visible' })
    await oauthClientSetup.getByTestId('remote-mcp-oauth-client-id').fill('fixture-mcp-client-id')
    assert.equal(await oauthMCPModal.getByRole('alert').count(), 0, 'Providing the client ID must clear the incomplete credential message')
    assert.equal(await oauthClientSecret.getAttribute('type'), 'password', 'Pre-registered OAuth client secrets must be masked')
    assert.equal((await page.locator('body').innerText()).includes('fixture-mcp-client-secret'), false, 'Pre-registered OAuth client secrets must not appear in page text')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-oauth-client-setup-${width}.png`), fullPage: true })
    const signInPopupPromise = page.waitForEvent('popup')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').click()
    const signInPopup = await signInPopupPromise
    await oauthMCPModal.waitFor({ state: 'detached' })
    assert.deepEqual(state.lastRemoteMCPOAuthPayload, {
      name: 'OAuth connector', base_url: 'https://oauth-mcp.example.test/mcp', transport: 'http', allow_private_network: true,
      oauth_client_id: 'fixture-mcp-client-id', oauth_client_secret: 'fixture-mcp-client-secret',
    }, 'OAuth flow must submit only the generic MCP server configuration')
    await signInPopup.close().catch(() => undefined)
    checks.push({width,apps_skills_mcp_oauth_sign_in:true})
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const stdioMCPModal = page.getByTestId('remote-mcp-modal')
    await stdioMCPModal.waitFor({ state: 'visible' })
    await stdioMCPModal.getByRole('heading', { name: 'Hubungkan alat dari layanan lain', exact: true }).waitFor({ state: 'visible' })
    await stdioMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await stdioMCPModal.locator('#remote-mcp-transport').selectOption('stdio')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-private-network').count(), 0, 'Local stdio connections must not expose a remote-network permission')
    await stdioMCPModal.getByText('Jalankan layanan alat yang sudah terpasang di server Cuan.', { exact: true }).waitFor({ state: 'visible' })
    const stdioScopeAtTop = await stdioMCPModal.locator('#remote-mcp-project').boundingBox()
    const stdioModalAtTop = await stdioMCPModal.boundingBox()
    assert.ok(stdioScopeAtTop && stdioModalAtTop && stdioScopeAtTop.y >= stdioModalAtTop.y && stdioScopeAtTop.y + stdioScopeAtTop.height <= stdioModalAtTop.y + stdioModalAtTop.height,
      `Project scope must be visible in the simple MCP setup (scope=${JSON.stringify(stdioScopeAtTop)}, modal=${JSON.stringify(stdioModalAtTop)})`)
    await stdioMCPModal.locator('#remote-mcp-name').fill('Local MCP fixture')
    await stdioMCPModal.locator('#remote-mcp-command').fill('npx')
    await stdioMCPModal.locator('#remote-mcp-args').fill('-y\n@fixture/example-mcp')
    await stdioMCPModal.locator('#stdio-mcp-env-name-0').fill('API_KEY')
    await stdioMCPModal.locator('#stdio-mcp-env-value-0').fill('fixture-private-value')
    const secretFixtureFile = path.join(output, 'fixture-private-signing-key.pem')
    await fs.writeFile(secretFixtureFile, 'fixture-private-signing-key-content\n', {mode:0o600})
    await stdioMCPModal.locator('#stdio-mcp-secret-file-name-0').fill('SIGNING_KEY_FILE')
    const secretFileInput = stdioMCPModal.locator('#stdio-mcp-secret-file-value-0')
    await secretFileInput.setInputFiles(secretFixtureFile)
    await stdioMCPModal.getByRole('button', { name: 'Hapus file privat yang dipilih', exact: true }).waitFor({ state: 'visible' })
    assert.equal(await secretFileInput.evaluate(input => input.files?.[0]?.name), 'fixture-private-signing-key.pem', 'Selected private file must remain visible in the native file control')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-auth-mode').count(), 0, 'Local stdio connections must not show remote HTTP authentication')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-url').count(), 0, 'Local stdio connections must not ask for a remote URL')
    assert.equal(await stdioMCPModal.locator('#stdio-mcp-env-value-0').getAttribute('type'), 'password', 'Local MCP environment values must be masked')
    assert.equal(await stdioMCPModal.getByTestId('stdio-mcp-env-row').count(), 1, 'Local MCP form must expose environment variable rows')
    assert.equal(await stdioMCPModal.getByTestId('stdio-mcp-secret-files').count(), 1, 'Local MCP form must expose private credential file setup')
    assert.equal(await page.getByText('fixture-private-signing-key-content', { exact: true }).count(), 0, 'Private file contents must never be rendered into the settings UI')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-project').count(), 1, 'Local MCP connectors must keep project scoping')
    const stdioModalBox = await stdioMCPModal.boundingBox()
    assert.ok(stdioModalBox && stdioModalBox.x >= 0 && stdioModalBox.y >= 0 && stdioModalBox.x + stdioModalBox.width <= width + 1,
      `Local MCP dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(stdioModalBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-stdio-${width}.png`), fullPage: true })
    await stdioMCPModal.getByTestId('stdio-mcp-secret-files').scrollIntoViewIfNeeded()
    await secretFileInput.waitFor({ state: 'visible' })
    const secretFileBox = await secretFileInput.boundingBox()
    assert.ok(secretFileBox && secretFileBox.width > 0 && secretFileBox.height > 0, 'Private file picker must be visible in the local MCP setup')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-secret-files-${width}.png`), fullPage: true })
    if (width === 390) {
      await stdioMCPModal.getByTestId('remote-mcp-modal-content').evaluate((el) => { el.scrollTop = el.scrollHeight })
      const modalAfterScrollBox = await stdioMCPModal.boundingBox()
      const submitAfterScroll = stdioMCPModal.getByTestId('submit-remote-mcp-btn')
      await submitAfterScroll.waitFor({ state: 'visible' })
      const submitAfterScrollBox = await submitAfterScroll.boundingBox()
      assert.ok(submitAfterScrollBox && modalAfterScrollBox && submitAfterScrollBox.y + submitAfterScrollBox.height <= modalAfterScrollBox.y + modalAfterScrollBox.height,
        `The connect action must stay visible while the mobile stdio form is scrolled (button=${JSON.stringify(submitAfterScrollBox)}, modal=${JSON.stringify(modalAfterScrollBox)})`)
      if (shouldCapture(path.join(output, 'apps-skills-mcp-stdio-bottom-390.png'))) {
        await page.screenshot({ path: path.join(output, 'apps-skills-mcp-stdio-bottom-390.png'), fullPage: true })
      }
    }
    const connectStdioMCPResponse = page.waitForResponse(response => response.url().includes('/api/v1/apps/connect-remote') && response.request().method() === 'POST')
    await stdioMCPModal.getByTestId('submit-remote-mcp-btn').click()
    await connectStdioMCPResponse
    await stdioMCPModal.waitFor({ state: 'detached' })
    assert.equal(state.lastRemoteMCPPayload?.transport, 'stdio', 'Local process connector must select the stdio transport')
    assert.equal(state.lastRemoteMCPPayload?.allow_private_network, false, 'Local stdio connections must not submit remote-network access')
    assert.equal(state.lastRemoteMCPPayload?.command, 'npx', 'Local process connector must pass a command separately')
    assert.deepEqual(state.lastRemoteMCPPayload?.args, ['-y', '@fixture/example-mcp'], 'Local process connector must preserve one argument per line')
    assert.deepEqual(state.lastRemoteMCPPayload?.env, { API_KEY: 'fixture-private-value' }, 'Local process credentials must be passed as environment variables')
    assert.deepEqual(state.lastRemoteMCPPayload?.secret_files, { SIGNING_KEY_FILE: 'fixture-private-signing-key-content\n' }, 'Local MCP private file contents must be submitted through the encrypted connector setup')
    const stdioEndpoint = new URL(state.lastRemoteMCPPayload.base_url)
    assert.equal(stdioEndpoint.protocol, 'stdio:', 'Local stdio connector must use the encoded local-process endpoint scheme')
    assert.equal(stdioEndpoint.searchParams.get('cmd'), 'npx', 'Local stdio endpoint must persist the selected command')
    assert.deepEqual(stdioEndpoint.searchParams.getAll('arg'), ['-y', '@fixture/example-mcp'], 'Local stdio endpoint must persist every argument')
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const freshStdioMCPModal = page.getByTestId('remote-mcp-modal')
    await freshStdioMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await freshStdioMCPModal.locator('#remote-mcp-transport').selectOption('stdio')
    assert.equal(await freshStdioMCPModal.locator('#stdio-mcp-secret-file-value-0').evaluate(input => input.files?.length || 0), 0, 'Closing a local MCP setup must clear selected credential file state')
    assert.equal(await freshStdioMCPModal.getByRole('button', { name: 'Hapus file privat yang dipilih', exact: true }).count(), 0, 'A new MCP setup must not retain the previous credential filename')
    await freshStdioMCPModal.getByRole('button', { name: 'Batal', exact: true }).click()
    await freshStdioMCPModal.waitFor({ state: 'detached' })
    checks.push({width,apps_skills_mcp_private_credential_file:true})
    await page.getByTestId('subtab-skills').click()
    await page.getByTestId('install-skill-btn').click()
    const installSkillModal = page.getByRole('dialog').filter({ has: page.getByRole('heading', { name: 'Pasang Skill Kustom', exact: true }) })
    await installSkillModal.waitFor({ state: 'visible' })
    await installSkillModal.locator('#skill-url').fill('https://skills.example.test/research/SKILL.md')
    const skillConnector = installSkillModal.locator('#skill-mcp-app')
    await skillConnector.waitFor({ state: 'visible' })
    await skillConnector.selectOption('remote-mcp-existing')
    assert.equal(await skillConnector.locator('option').count(), 2, 'Install Skill must offer only instructions-only and connected MCP choices')
    assert.equal(await installSkillModal.getByText('Skill ini akan memakai tool dari konektor tersebut. Endpoint dan kredensial tetap tersimpan di konektor.', { exact: true }).isVisible(), true, 'Connector attachment must explain endpoint and credential ownership')
    const skillInstallBox = await installSkillModal.boundingBox()
    assert.ok(skillInstallBox && skillInstallBox.x >= 0 && skillInstallBox.y >= 0 && skillInstallBox.x + skillInstallBox.width <= width + 1 && skillInstallBox.y + skillInstallBox.height <= width * 2.5,
      `Skill install dialog must remain reachable at ${width}px viewport (modal=${JSON.stringify(skillInstallBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-install-with-mcp-${width}.png`), fullPage: true })
    state.lastSkillInstallPayload = null
    const installSkillResponse = page.waitForResponse(response => response.url().includes('/api/v1/skills/install') && response.request().method() === 'POST')
    await installSkillModal.getByTestId('submit-install-skill-btn').click()
    await installSkillResponse
    assert.deepEqual(state.lastSkillInstallPayload?.mcp_connector, { app_id: 'remote-mcp-existing' }, 'Skill install must attach only the existing connector ID, never duplicate its endpoint or credentials')
    checks.push({width,apps_skills_install_skill_attach_connected_mcp:true})
    await page.getByTestId('subtab-apps').click()
    checks.push({width,apps_skills_mcp_stdio_configuration:true})
    checks.push({width,apps_skills_google_sheets_oauth_setup_state:true})
    checks.push({width,apps_skills_google_drive_oauth_setup_state:true})
    checks.push({width,apps_skills_google_tasks_oauth_setup_state:true})
    checks.push({width,apps_skills_google_gmail_oauth_setup_state:true})
    checks.push({width,apps_skills_google_calendar_oauth_setup_state:true})
    checks.push({width,apps_skills_google_docs_oauth_setup_state:true})
    checks.push({width,apps_skills_google_chat_oauth_setup_state:true})
    checks.push({width,apps_skills_google_slides_oauth_setup_state:true})
    checks.push({width,apps_skills_google_people_oauth_setup_state:true})
    const chatCard=page.getByTestId('app-card-google_chat')
    await chatCard.scrollIntoViewIfNeeded()
    await chatCard.waitFor({state:'visible'})
    await page.getByTestId('app-card-google_chat').getByText('Google Chat',{exact:true}).waitFor({state:'visible'})
    const docsCard=page.getByTestId('app-card-google_docs')
    await docsCard.scrollIntoViewIfNeeded()
    await docsCard.waitFor({state:'visible'})
    await page.getByTestId('app-card-google_docs').getByText('Google Docs',{exact:true}).waitFor({state:'visible'})
    const slidesCard=page.getByTestId('app-card-google_slides')
    await slidesCard.scrollIntoViewIfNeeded()
    await slidesCard.waitFor({state:'visible'})
    await slidesCard.getByText('Google Slides',{exact:true}).waitFor({state:'visible'})
    const peopleCard=page.getByTestId('app-card-google_people')
    await peopleCard.scrollIntoViewIfNeeded()
    await peopleCard.waitFor({state:'visible'})
    await peopleCard.getByText('Google Contacts',{exact:true}).waitFor({state:'visible'})
    await page.screenshot({path:path.join(output,`apps-skills-workspace-${width}.png`),fullPage:true})
    await page.goto(new URL('/settings/apps-skills?google_chat_status=connected', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Chat berhasil terhubung dan siap dipakai Cuan.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_docs_status=connected_skill_disabled', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Docs berhasil terhubung. Skill-nya tetap nonaktif sesuai pengaturan Anda.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_slides_status=connected', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Slides berhasil terhubung dan siap dipakai Cuan.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_people_status=connected_skill_disabled', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Contacts berhasil terhubung. Skill-nya tetap nonaktif sesuai pengaturan Anda.',{exact:true}).waitFor({state:'visible'})
    checks.push({width,apps_skills_google_oauth_skill_handoff:true})
    await page.goto(new URL('/settings', origin).href, { waitUntil: 'domcontentloaded' })
  }

  if(wantsArea('account')){
  const agentSettingsLink = settingsNav.getByRole('link', { name: /Asisten & Otak AI/ })
  const agentSettingsHref=await agentSettingsLink.getAttribute('href')
  assert.equal(agentSettingsHref,'/settings/agent','Settings navigation must link to the assistant and AI brain page')
  await page.goto(new URL(agentSettingsHref,origin).href,{waitUntil:'domcontentloaded'})
  const brainTab = page.getByRole('tab', { name: 'AI Brain', exact: true })
  const assistantTab = page.getByRole('tab', { name: 'Asisten', exact: true })
  const brainPanel = page.getByRole('tabpanel', { name: 'AI Brain', exact: true })
  const assistantPanel = page.getByRole('tabpanel', { name: 'Asisten', exact: true })
  const addBrain = page.locator('header').first().getByRole('button', { name: 'Tambah otak AI', exact: true })
  const redundantAddBrain = brainPanel.getByRole('button', { name: 'Tambah otak AI', exact: true })
  const assistantInput = assistantPanel.getByRole('textbox', { name: 'Nama asisten' })
  const saveAssistant = assistantPanel.getByRole('button', { name: 'Simpan perubahan' })
  const settingsTabs = page.getByRole('tablist', { name: 'Asisten & Otak AI' })
  const assertAgentTab = async (tab, panel) => {
    await settingsTabs.waitFor({ state: 'visible' })
    assert.deepEqual(await settingsTabs.getByRole('tab').allTextContents(), ['AI Brain', 'Asisten'])
    await page.locator('header').getByText('Asisten & Otak AI', { exact: true }).waitFor({ state: 'visible' })
    await panel.waitFor({ state: 'visible' })
    assert.equal(await tab.getAttribute('aria-selected'), 'true')
    assert.equal(await page.getByRole('tabpanel').count(), 1)
    const headerBox = await page.locator('header').first().boundingBox()
    const tabsBox = await settingsTabs.boundingBox()
    assert.ok(headerBox && tabsBox && tabsBox.y >= headerBox.y + headerBox.height - 1, `Tabs must sit unobstructed below header (tabs=${JSON.stringify(tabsBox)}, header=${JSON.stringify(headerBox)})`)
  }
  await assertAgentTab(brainTab, brainPanel)
  await addBrain.waitFor({ state: 'visible' })
  assert.equal(await addBrain.getAttribute('title'), 'Tambah otak AI')
  assert.equal(await addBrain.getAttribute('aria-label'), 'Tambah otak AI')
  assert.equal(await redundantAddBrain.count(), 0, 'Redundant Add brain button in content area must be removed when brains exist')
  const codexBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): Codex Personal$/ })
  const commandCodeBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): CommandCode Team$/ })
  const apiBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): OpenCode API$/ })
  await codexBrain.getByText('codex@example.test', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await codexBrain.getByText('workspace-fixture').count(), 0, 'Codex should prefer email')
  await commandCodeBrain.getByText('cc-user-fixture', { exact: true }).waitFor({ state: 'visible' })
  await apiBrain.getByText(/Koneksi kunci API|API key connection/i).waitFor({ state: 'visible' })
  await page.screenshot({ path: path.join(output, `brain-identities-${width}.png`) })
  await page.evaluate(() => document.documentElement.classList.add('dark'))
  await page.waitForTimeout(120)
  await page.screenshot({ path: path.join(output, `brain-identities-dark-${width}.png`) })
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.waitForTimeout(60)
  await codexBrain.click()
  const codexUsageDialog = page.locator('dialog[open]')
  await codexUsageDialog.getByRole('meter', { name: /7 (hari|days)/ }).waitFor({ state: 'visible' })
  assert.equal(await codexUsageDialog.getByRole('meter', { name: /7 (hari|days)/ }).getAttribute('aria-valuenow'), '37')
  assert.equal(await codexUsageDialog.getByRole('meter', { name: /5 (jam|hours)/ }).getAttribute('aria-valuenow'), '82')
  await codexUsageDialog.getByText(/Terakhir diperiksa|Last checked/i).scrollIntoViewIfNeeded()
  await page.screenshot({ path: path.join(output, `codex-subscription-usage-${width}.png`) })
  await codexUsageDialog.getByRole('button', { name: 'Close drawer' }).click()
  await codexUsageDialog.waitFor({ state: 'hidden' })
  await commandCodeBrain.click()
  const brainDialog = page.locator('dialog[open]')
  await brainDialog.getByText('cc-user-fixture', { exact: true }).waitFor({ state: 'visible' })
  await page.screenshot({ path: path.join(output, `brain-identity-drawer-${width}.png`) })

  await brainDialog.getByRole('button', { name: 'Close drawer' }).click()
  await brainDialog.waitFor({ state: 'hidden' })

  await addBrain.click()
  const addDrawer = page.getByTestId('add-brain-drawer')
  for (const provider of ['OpenAI (Codex)', 'Google Gemini', 'Claude Code', 'CommandCode', 'OpenCode']) {
    await addDrawer.getByRole('button', { name: provider, exact: true }).waitFor({ state: 'visible' })
  }
  await addDrawer.getByRole('button', { name: 'Close drawer' }).click()
  await addDrawer.waitFor({ state: 'hidden' })

  await codexBrain.click()
  await codexUsageDialog.getByRole('button', { name: 'Uji balasan', exact: true }).waitFor({ state: 'visible' })
  await codexUsageDialog.getByRole('button', { name: 'Uji coba di terminal', exact: true }).waitFor({ state: 'visible' })
  const connectionCheck = page.waitForResponse(response => response.url().endsWith('/acct_codex/verify') && response.ok())
  await codexUsageDialog.getByRole('button', { name: 'Periksa koneksi', exact: true }).click()
  await connectionCheck
  const preferredModel = codexUsageDialog.getByLabel('Model pilihan', { exact: true })
  assert.equal(await preferredModel.locator('option[value=""]').textContent(), 'Otomatis')
  await preferredModel.selectOption('gpt-6.2-sol')
  const saveBrain = codexUsageDialog.getByRole('button', { name: 'Simpan perubahan', exact: true })
  await saveBrain.click()
  await saveBrain.and(page.locator(':disabled')).waitFor({ state: 'visible' })
  assert.equal(await preferredModel.inputValue(), 'gpt-6.2-sol')
  const failover = codexUsageDialog.getByRole('checkbox', { name: /Gunakan sebagai cadangan/ })
  const failoverSave = page.waitForResponse(response => response.url().endsWith('/acct_codex/failover') && response.ok())
  await failover.click()
  await failoverSave
  await failover.and(page.locator(':checked:enabled')).waitFor({ state: 'visible' })
  assert.equal(await failover.isChecked(), true)
  await codexUsageDialog.getByRole('button', { name: 'Close drawer' }).click()

  // Deep links exercise App.tsx redirects and the real settings detail branch.
  for (const [route, target] of [
    ['/agent', '/settings/agent'],
    ['/agents', '/settings/agent'],
    ['/settings/agents', '/settings/agents'],
    ['/settings/ai-providers', '/settings/ai-providers'],
    ['/account/agent', '/settings/agent'],
  ]) {
    await page.goto(new URL(route + '?tab=assistant', origin).href)
    await assertAgentTab(assistantTab, assistantPanel)
    assert.equal(new URL(page.url()).pathname, target)
    assert.equal(new URL(page.url()).searchParams.get('tab'), 'assistant')
  }
  await page.goto(new URL('/settings/agent?tab=unknown&keep=1', origin).href)
  await assertAgentTab(brainTab, brainPanel)
  await brainTab.press('ArrowRight')
  await assertAgentTab(assistantTab, assistantPanel)
  assert.equal(new URL(page.url()).search, '?tab=assistant&keep=1')
  await page.reload()
  await assertAgentTab(assistantTab, assistantPanel)
  await assistantInput.and(page.locator(':enabled')).waitFor({ state: 'visible' })
  await assistantPanel.getByText('4 terhubung · 0 menunggu kapasitas', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await assistantInput.inputValue(), 'cuan')
  assert.equal(await codexBrain.count(), 0)
  assert.equal(await addBrain.count(), 0, 'Header Add brain button must be hidden on Assistant tab')
  await page.screenshot({ path: path.join(output, `assistant-settings-${width}.png`) })
  await assistantInput.fill('Cuan Demo')
  await saveAssistant.click()
  await assistantPanel.getByRole('heading', { name: '@Cuan Demo', exact: true }).waitFor({ state: 'visible' })
  await page.reload()
  await assistantPanel.getByRole('heading', { name: '@Cuan Demo', exact: true }).waitFor({ state: 'visible' })
  assert.equal(await assistantInput.inputValue(), 'Cuan Demo')
  await page.goBack()
  await assertAgentTab(brainTab, brainPanel)
  assert.equal(new URL(page.url()).search, '?tab=unknown&keep=1')
  await apiBrain.click()
  await brainDialog.getByRole('button', { name: 'Putuskan koneksi', exact: true }).click()
  const disconnectDialog = page.getByRole('dialog', { name: 'Putuskan koneksi', exact: true })
  await disconnectDialog.getByRole('button', { name: 'Putuskan koneksi', exact: true }).click()
  await apiBrain.waitFor({ state: 'hidden' })

  // Fresh app load under an isolated Member identity.
  state.settingsRole = 'member'
  await page.goto(new URL('/settings/agent', origin).href)
  await assertAgentTab(brainTab, brainPanel)
  await codexBrain.waitFor({ state: 'visible' })
  assert.equal(await addBrain.count(), 0)
  await page.screenshot({ path: path.join(output, `brain-member-${width}.png`) })
  await codexBrain.click()
  await brainDialog.getByText('Cadangan & pengalihan', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await preferredModel.isDisabled(), true)
  assert.equal(await failover.isDisabled(), true)
  for (const name of ['Uji balasan', 'Simpan perubahan', 'Putuskan koneksi']) {
    assert.equal(await brainDialog.getByRole('button', { name, exact: true }).count(), 0)
  }
  await brainDialog.getByRole('button', { name: 'Close drawer' }).click()
  await assistantTab.click()
  await assertAgentTab(assistantTab, assistantPanel)
  assert.equal(await assistantInput.inputValue(), 'Cuan Demo')
  assert.equal(await assistantInput.isDisabled(), true)
  assert.equal(await saveAssistant.isDisabled(), true)
  await page.screenshot({ path: path.join(output, `assistant-settings-member-${width}.png`) })
  state.settingsRole = 'owner'
  state.assistantName = agents[0].name
  console.log(`Assistant & AI Brain: Owner/Member, aliases and tab history verified at ${width}px`)
  }

  // Verify project notification settings: channel list, event toggle, and test action
  await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  await page.goto(new URL('/projects/project/settings', origin).href, { waitUntil: 'domcontentloaded' })
  const notifyCard = page.getByTestId('notification-channels')
  await notifyCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await notifyCard.locator('h2').filter({ hasText: /Notifikasi|Notifications/ }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const notifyToggle = page.getByTestId('notify-events-toggle')
  await notifyToggle.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await notifyToggle.isChecked(), true, 'Task & deploy event toggle must reflect the persisted enabled state')
  const notifyRows = page.getByTestId('notification-channel-list').locator('li')
  await notifyRows.first().waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await notifyRows.count(), 1, 'Fixture channel must render as one row')
  assert.ok((await notifyRows.first().innerText()).includes('Telegram'), 'Channel row must name the selected channel')
  const notifyTest = notifyRows.first().getByRole('button', { name: /^(Test|Tes)$/ })
  await notifyTest.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await notifyCard.scrollIntoViewIfNeeded()
  await page.screenshot({ path: path.join(output, `settings-notify-light-${width}.png`) })
  const notifyCardBox = await notifyCard.boundingBox()
  assert.ok(notifyCardBox && notifyCardBox.height > 80, 'Notification section must occupy visible space, not collapse')
  await page.evaluate(()=>document.documentElement.classList.add('dark'))
  await page.waitForTimeout(120)
  await notifyCard.locator('h2').filter({ hasText: /Notifikasi|Notifications/ }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `settings-notify-dark-${width}.png`) })
  await page.getByTestId('notify-events-toggle').click()
  assert.equal(await page.getByTestId('notify-events-toggle').isChecked(), false, 'Toggle must switch off event delivery')
  await page.getByTestId('notify-events-toggle').click()
  assert.equal(await page.getByTestId('notify-events-toggle').isChecked(), true, 'Toggle must restore event delivery')
  await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  }

  // Verify standalone /account route continues to show Personal Account without regression
  if(wantsArea('settings')){
    await page.goto(new URL('/settings/secrets', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByRole('heading', { level: 3, name: 'Secrets', exact: true }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await page.screenshot({ path: path.join(output, `settings-secrets-${width}.png`), fullPage: true })
    await page.goto(new URL('/settings/integrations', origin).href, { waitUntil: 'domcontentloaded' })
    const customTools = page.getByRole('region', { name: 'Tool tambahan untuk proyek' })
    await customTools.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await customTools.getByText('Hubungkan server MCP saat proyek membutuhkan tool dari layanan lain. Setiap instalasi Cuan mengatur server dan aksesnya sendiri.', { exact: true }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
    const manageTools = customTools.getByRole('link', { name: 'Atur aplikasi & skill' })
    assert.equal(new URL(await manageTools.getAttribute('href'), origin).pathname, '/settings/apps-skills', 'Generic MCP tools must lead to the shared Apps & Skills settings')
    await page.screenshot({ path: path.join(output, `settings-integrations-mcp-${width}.png`), fullPage: true })
    await manageTools.click()
    await page.getByTestId('add-remote-mcp-btn').waitFor({ state: 'visible', timeout: setupTimeoutMs })

    const instaboxRoute=new URL('/settings/integrations/instabox',origin).href
    const statusEndpoint=(res)=>new URL(res.url()).pathname==='/api/v1/settings/instabox/runner'
    const unconfigured=page.waitForResponse(statusEndpoint)
    await page.goto(instaboxRoute,{waitUntil:'domcontentloaded'})
    await unconfigured
    const controls=page.getByRole('region',{name:'Runner build Instabox'})
    await page.getByRole('heading',{name:'Instabox / Remote Browser'}).waitFor({state:'visible'})
    assert.equal(await controls.count(),0,'Unconfigured installations hide lifecycle controls')

    state.instaboxConfigured=true
    state.instaboxBusy=true
    await page.reload({waitUntil:'domcontentloaded'})
    await controls.waitFor({state:'visible'})
    await controls.getByText('Sedang bekerja',{exact:true}).waitFor({state:'visible'})
    const pause=controls.getByRole('button',{name:'Jeda',exact:true})
    assert.ok(await pause.isDisabled(),'A busy runner cannot be paused')
    state.instaboxBusy=false
    await controls.getByRole('button',{name:'Cek status'}).click()
    await controls.getByText('Siap menerima pekerjaan',{exact:true}).waitFor({state:'visible'})
    assert.ok(await pause.isEnabled())
    assert.ok((await pause.boundingBox()).height>=44)
    await page.screenshot({path:path.join(output,`settings-instabox-running-${width}.png`),fullPage:true})

    await pause.click()
    const wake=controls.getByRole('button',{name:'Bangunkan',exact:true})
    await wake.waitFor({state:'visible'})
    await controls.getByText('cuan-runner · Dijeda',{exact:true}).waitFor({state:'visible'})
    await page.screenshot({path:path.join(output,`settings-instabox-paused-${width}.png`),fullPage:true})
    await wake.click()
    await controls.getByText('Siap menerima pekerjaan',{exact:true}).waitFor({state:'visible'})
    assert.deepEqual(state.instaboxActions,['pause','wake'])
  }

  if(wantsArea('account')){
  await page.goto(new URL('/account', origin).href, { waitUntil: 'domcontentloaded' })
  await settingsNav.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await settingsSignOut.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const accountCategoryTitles = await settingsNav.locator('h3').allInnerTexts()
  assert.equal(accountCategoryTitles.length, 1, `/account must render only 1 category, got ${JSON.stringify(accountCategoryTitles)}`)
  assert.ok(/AKUN\s*PERSONAL|PERSONAL\s*ACCOUNT/i.test(accountCategoryTitles[0]), `/account category must be Personal Account, got "${accountCategoryTitles[0]}"`)
  if (width >= 1200) {
    const activeAccountItem = settingsNav.locator('a[aria-current="page"]')
    await activeAccountItem.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    assert.equal(await activeAccountItem.getAttribute('href'), '/account/profile', 'Desktop /account must activate Profile by default')
  }
  await page.screenshot({ path: path.join(output, `account-${width}.png`), fullPage: true })
  // Verify PersonalAccessTokensSection calm summary (2 active tokens and 0 active tokens)
  const savedPatTokens = state.patFixtureTokens
  try {
    await page.goto(new URL('/account/profile', origin).href, { waitUntil: 'domcontentloaded' })
    const patSection = page.getByTestId('personal-access-tokens-section')
    await patSection.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const patSummary = patSection.getByTestId('pat-active-count')
    await patSummary.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const twoText = (await patSummary.innerText()).trim()
    assert.ok(/2 token aktif|2 active tokens/i.test(twoText), `Expected 2 active tokens summary, got "${twoText}"`)
    await patSummary.scrollIntoViewIfNeeded()
    await patSection.screenshot({ path: path.join(output, `pat-summary-2-${width}.png`) })
    state.patFixtureTokens = []
    await page.goto(new URL('/account/profile', origin).href, { waitUntil: 'domcontentloaded' })
    await patSection.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    await patSummary.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const zeroText = (await patSummary.innerText()).trim()
    assert.ok(/Tidak ada token aktif|No active tokens/i.test(zeroText), `Expected empty token summary, got "${zeroText}"`)
    await patSummary.scrollIntoViewIfNeeded()
    await patSection.screenshot({ path: path.join(output, `pat-summary-0-${width}.png`) })
  } finally {
    state.patFixtureTokens = savedPatTokens
  }
  }

}
