// Isolated Playwright assertions for TaskSessionPage, TaskTerminal,
// reconnect/handshake recovery, popout window, and TaskSidePeek.
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runSessionChecks({
  page,
  output,
  origin,
  width,
  setupTimeoutMs,
  errors,
  baseTask,
  interruptedTerminalId,
  restartError,
  terminalSurfaces,
  verifyProjectTerminalFirstOpen,
  state,
}) {
  state.workTaskOverride=null
  state.sessionStatus='running'
  state.sessionLoading=false
  state.terminalReadOnly=true
  state.terminalHandshakeMode='watch'
  const priorTakeovers=state.terminalTakeovers
  const priorInputs=state.receivedTerminalInputs.length
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  const remoteStatus=page.locator('[data-terminal-readonly-reason]')
  await remoteStatus.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await remoteStatus.textContent(),'Terminal hanya baca')
  const remoteOutput=page.locator('.xterm-screen').getByText('Instabox runner connected',{exact:false})
  await remoteOutput.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await page.locator('#terminal_composer_input').count(),0,'The remote terminal must not offer a command composer')
  await page.locator('.xterm-screen').click()
  await page.keyboard.type('unwanted input')
  assert.equal(state.terminalTakeovers,priorTakeovers,'The remote terminal must stay in watch mode after a click')
  assert.equal(state.receivedTerminalInputs.length,priorInputs,'The remote terminal must not send keyboard input')
  await page.screenshot({path:path.join(output,`remote-terminal-watch-${width}.png`)})
  state.terminalReadOnly=false
  state.terminalHandshakeMode='interactive'
  state.sessionLoading=true
  state.releaseSession=null
  // Exercise the actual session component across the state transition which
  // exposes conditional hook errors. No Owner credentials or backend writes.
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('[role="status"] h3').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(typeof state.releaseSession,'function')
  const rendered=Promise.race([page.locator('[aria-label="Task session"]').waitFor({state:'visible',timeout:setupTimeoutMs}),new Promise((_,reject)=>page.once('pageerror',reject))])
  state.releaseSession()
  await rendered
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor()
  const fullTaskFetchesBeforePoll=state.taskDetailRequests.get('work')||0
  const compactStateFetchesBeforePoll=state.taskRefreshStateRequests.filter(id=>id==='work').length
  await page.waitForTimeout(4300)
  assert.ok(state.taskRefreshStateRequests.filter(id=>id==='work').length>compactStateFetchesBeforePoll,'Active task refresh must poll its compact change state')
  assert.equal(state.taskDetailRequests.get('work')||0,fullTaskFetchesBeforePoll,'Unchanged task state must not reload the full attempt and activity history')
  // The PTY grid must fit the drawable surface. xterm 6 overlays its vertical
  // scrollbar lane on the canvas's right edge without shrinking the layout box,
  // so a grid computed from the raw container width hides the last columns under
  // the scrollbar: separators lose their right edge, `[ctrl+o to expand]` is
  // clipped, and a TUI that redraws its status in place leaves stale lines while
  // it re-wraps. Assert the real canvas plus that lane stays inside the mount.
  const terminalFit=await page.locator('.task-terminal-container').evaluate(el=>{
    const mount=el.querySelector('.task-terminal-viewport')
    const screen=el.querySelector('.xterm-screen')
    const lane=el.querySelector('.xterm-scrollable-element > .scrollbar.vertical')
    const mountBox=mount.getBoundingClientRect(),screenBox=screen.getBoundingClientRect()
    const laneWidth=lane&&getComputedStyle(lane).display!=='none'?lane.getBoundingClientRect().width:0
    return {
      mountWidth:mountBox.width,screenWidth:screenBox.width,laneWidth,
      mountOverflow:mount.scrollWidth-mount.clientWidth,
      rootOverflow:el.scrollWidth-el.clientWidth,
    }
  })
  assert.ok(terminalFit.screenWidth+terminalFit.laneWidth<=terminalFit.mountWidth+0.5,
    `Terminal canvas plus its scrollbar lane must fit the mount (screen=${terminalFit.screenWidth}, lane=${terminalFit.laneWidth}, mount=${terminalFit.mountWidth}) at ${width}px`)
  assert.ok(terminalFit.mountOverflow<=1&&terminalFit.rootOverflow<=1,
    `Terminal must not overflow horizontally (mount=${terminalFit.mountOverflow}, root=${terminalFit.rootOverflow}) at ${width}px`)
  console.log('TERMINAL_FIT',width,JSON.stringify({...terminalFit,reportedCols:state.receivedTerminalGrids.map(g=>g.cols),resizedCols:state.receivedTerminalResizes.map(g=>g.cols)}))

  await page.screenshot({path:path.join(output,`session-running-${width}.png`)})
  // Terminal actions belong to the one header row. A second, half-empty toolbar
  // under the header is exactly the mobile clutter the owner reported.
  const sessionHeader=page.locator('[aria-label="Task session"] header')
  assert.equal(await sessionHeader.locator('svg.lucide-terminal').count(),0,`Full session header must not render decorative terminal icon (${width}px)`)
  assert.equal(await sessionHeader.locator('[data-terminal-status-badge]').count(),0,`Full session header must hide Berjalan/Live badge while running normally (${width}px)`)
  assert.equal(await sessionHeader.locator('[data-terminal-controls]').count(),1,`Terminal controls must live in the single header (${width}px)`)
  assert.equal(await page.locator('[aria-label="Session terminal"] [data-terminal-controls]').count(),0,`No secondary terminal toolbar row beneath the header (${width}px)`)
  assert.equal(await page.getByRole('button',{name:/Toggle mobile keyboard/i}).count(),0,'The space-consuming manual keyboard toggle must be gone')
  const headerControls=sessionHeader.locator('[data-terminal-controls]')
  assert.ok(await headerControls.locator('button, summary').count()>=2,`Header must keep the essential terminal actions (${width}px)`)
  await headerControls.locator('summary').waitFor({state:'visible'})
  const sessionHeaderActionBoxes=await sessionHeader.locator('[data-terminal-controls] > div > button, [data-terminal-controls] > details > summary').evaluateAll(els=>els.filter(el=>el.getBoundingClientRect().width>0).map(el=>el.getBoundingClientRect().width))
  assert.ok(sessionHeaderActionBoxes.length>=1&&sessionHeaderActionBoxes.every(w=>w<=36),`Session header right-side buttons must be compact (<=36px, got ${JSON.stringify(sessionHeaderActionBoxes)}) (${width}px)`)
  // Active terminal switcher: must stay hidden when no other active terminals exist,
  // and render cleanly in both standard and popout modes when multiple terminals are running.
  assert.equal(await sessionHeader.locator('[data-terminal-switcher-trigger]').count(),0,`Header must stay free of switcher clutter when no other active terminals exist (${width}px)`)
  state.activeTerminalSessionsFixture=[
    {id:'sess-work',task_id:'work',attempt_id:'attempt',title:baseTask.title,project_id:'project',project_name:'Website',agent_name:'agent_cuan',status:'running',is_dedicated:false},
    {id:'project-term-proj-website--term-website',task_id:'term-website',attempt_id:'att-website',title:'Terminal · Website Utama',project_id:'proj-website',project_name:'Website Utama',agent_name:'agent_cuan',status:'running',is_dedicated:true},
    {id:'runner-sess-att-backend',task_id:'term-backend',attempt_id:'att-backend',title:'Perbaiki API checkout & sinkronisasi stok',project_id:'proj-api',project_name:'Backend API',agent_name:'agent_cuan',status:'running',is_dedicated:false},
  ]
  await page.goto(new URL('/projects/project/tasks/work/sessions/attempt',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  const switcherTrigger=page.locator('[data-terminal-switcher-trigger]')
  await switcherTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
  const [trigBox,ctrlBox]=await Promise.all([switcherTrigger.boundingBox(),headerControls.boundingBox()])
  assert.ok(trigBox&&ctrlBox,`Switcher trigger and header controls must have bounding boxes (${width}px)`)
  assert.ok(trigBox.x+trigBox.width<=ctrlBox.x+1,`Switcher trigger (${trigBox.x+trigBox.width}) must not overlap controls (${ctrlBox.x}) at ${width}px`)
  await switcherTrigger.click()
  const switcherMenu=page.locator('[data-terminal-switcher-menu]')
  await switcherMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
  const menuBox=await switcherMenu.boundingBox()
  assert.ok(menuBox&&menuBox.x>=0&&menuBox.x+menuBox.width<=width,`Switcher menu must fit within ${width}px viewport (got x=${menuBox?.x}, w=${menuBox?.width})`)
  assert.equal(await switcherMenu.locator('[data-terminal-switcher-item="work"]').getAttribute('aria-checked'),'true','Current session must be marked active in switcher')
  assert.equal(await switcherMenu.locator('[data-terminal-switcher-item="term-website"]').getAttribute('aria-checked'),'false','Other session must not be marked current')
  await page.screenshot({path:path.join(output,`terminal-switcher-open-${width}.png`)})
  await switcherMenu.locator('[data-terminal-switcher-item="term-website"]').click()
  await page.waitForURL('**/projects/proj-website/tasks/term-website/sessions/att-website?terminal=open',{timeout:setupTimeoutMs})
  await switcherTrigger.locator('h2',{hasText:'Website Utama'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  // Cross-check the browser side of the native Codex project-terminal test.
  // Reuse the dedicated terminal selected through the real session switcher.
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor({timeout:setupTimeoutMs})
  const followup = 'Continue approved verification'
  const beforeFollowup = state.receivedTerminalInputs.length
  const projectTerminalScreen = page.locator('.xterm-screen')
  await projectTerminalScreen.click()
  const projectTerminalInput = page.locator('.xterm-helper-textarea')
  await projectTerminalInput.pressSequentially(followup)
  await projectTerminalInput.press('Enter')
  const followupFrames = () => state.receivedTerminalInputs.slice(beforeFollowup).join('')
  for(let elapsed=0;!followupFrames().includes(followup+'\r')&&elapsed<3000;elapsed+=50){
    await page.waitForTimeout(50)
  }
  assert.ok(followupFrames().includes(followup+'\r'), `Project Terminal must send follow-up text with Enter to the live PTY. Received ${JSON.stringify(followupFrames())}`)
  await page.screenshot({path:path.join(output,`terminal-switcher-switched-${width}.png`)})
  // Brain menu on the dedicated terminal: one quiet icon in the header (no
  // text label, no duplicate switch buttons), candidates ordered by
  // remaining quota largest first, active brain marked current. Picking a
  // brain hands the session off in the same workdir.
  const brainTrigger=page.locator('[data-brain-menu-trigger]')
  await brainTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal((await brainTrigger.innerText()).trim(),'','Brain menu trigger must be icon-only, blending with the other header icons')
  const brainTriggerBox=await brainTrigger.boundingBox()
  assert.ok(brainTriggerBox&&brainTriggerBox.width<=36,`Brain menu trigger must stay compact (<=36px, got ${brainTriggerBox?.width}) (${width}px)`)
  assert.equal(await page.getByText('Ganti Brain',{exact:true}).count(),0,`Duplicate switch-brain text buttons must be gone (${width}px)`)
  await brainTrigger.click()
  const brainMenu=page.locator('[data-brain-menu]')
  await brainMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
  const brainMenuBox=await brainMenu.boundingBox()
  assert.ok(brainMenuBox&&brainMenuBox.x>=0&&brainMenuBox.x+brainMenuBox.width<=width,`Brain menu must fit inside ${width}px viewport (got x=${brainMenuBox?.x}, w=${brainMenuBox?.width})`)
  await brainMenu.locator('[data-brain-item]').first().waitFor({state:'visible',timeout:setupTimeoutMs})
  const brainItemIds=await brainMenu.locator('[data-brain-item]').evaluateAll(els=>els.map(el=>el.getAttribute('data-brain-item')))
  assert.deepEqual(brainItemIds,['acct_codex','acct_agy','byok_opencode','acct_commandcode'],`Brains must sort by remaining quota desc, hide non-active 0% brains, and keep active 0% brain visible (${width}px)`)
  assert.equal(await brainMenu.locator('[data-brain-item="acct_exhausted_backup"]').count(),0,`Non-active 0% brain must be hidden from handoff options (${width}px)`)
  assert.equal(await brainMenu.locator('[data-brain-item="acct_commandcode"]').getAttribute('aria-current'),'true',`Active brain must be marked current (${width}px)`)
  assert.ok((await brainMenu.locator('[data-brain-item="acct_codex"]').innerText()).includes('37%'),`Known quota percent must render (${width}px)`)
  const agyText=await brainMenu.locator('[data-brain-item="acct_agy"]').innerText()
  assert.ok(agyText.includes('17%')&&agyText.includes('agy · auto'),`Antigravity auto brain must render rounded quota and auto label (${width}px): ${agyText}`)
  const byokText=await brainMenu.locator('[data-brain-item="byok_opencode"]').innerText()
  assert.ok(byokText.includes('API key')&&!byokText.includes('tidak terbaca'),`API-key brain must render API key instead of tidak terbaca (${width}px): ${byokText}`)
  assert.ok((await brainMenu.locator('[data-brain-item="acct_commandcode"]').innerText()).includes('0%'),`Exhausted quota percent must render (${width}px)`)
  await page.screenshot({path:path.join(output,`brain-menu-${width}.png`)})
  await page.keyboard.press('Escape')
  await brainMenu.waitFor({state:'detached',timeout:setupTimeoutMs})
  await switcherTrigger.click()
  await switcherMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await switcherMenu.locator('[data-terminal-switcher-item="term-website"]').getAttribute('aria-checked'),'true','Switched session must become marked current')
  await page.keyboard.press('Escape')
  await switcherMenu.waitFor({state:'detached',timeout:setupTimeoutMs})
  // Popout mode switching must stay in popout mode
  await page.goto(new URL('/projects/project/tasks/work/sessions/attempt?terminal=open&popout=true',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(new URL(page.url()).pathname,'/projects/project/tasks/work/sessions/attempt','Popout must open the canonical project session route')
  assert.equal(await page.locator('nav.primary-navigation, nav.bottom-navigation').count(),0,'Popout terminal must render without app chrome')
  await switcherTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
  await switcherTrigger.click()
  await switcherMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
  await switcherMenu.locator('[data-terminal-switcher-item="term-website"]').click()
  await page.waitForURL('**/projects/proj-website/tasks/term-website/sessions/att-website?*popout=true*',{timeout:setupTimeoutMs})
  await switcherTrigger.locator('h2',{hasText:'Website Utama'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`terminal-switcher-popout-${width}.png`)})
  // Canonical task destinations: bare /tasks is a compatibility redirect to
  // Projects, and the canonical project task page renders in place.
  await page.goto(new URL('/tasks',origin).href,{waitUntil:'domcontentloaded'})
  await page.waitForURL('**/projects',{timeout:setupTimeoutMs})
  assert.equal(new URL(page.url()).pathname,'/projects','Bare /tasks must redirect to /projects')
  // Saved legacy task links are compatibility redirects only: a project task
  // lands on its canonical project page (session subpath preserved), and a
  // room-only task lands on the Inbox work panel for its source room.
  await page.goto(new URL('/tasks/work',origin).href,{waitUntil:'domcontentloaded'})
  await page.waitForURL('**/projects/project/tasks/work',{timeout:setupTimeoutMs})
  assert.equal(new URL(page.url()).pathname,'/projects/project/tasks/work','Saved /tasks/:id link must redirect to the canonical project task page')
  // Follow the saved session link through client-side routing, the same
  // navigation a clicked legacy [View work] link performs in the app.
  await page.evaluate(()=>{history.pushState({},'',"/tasks/work/sessions/attempt?terminal=open");dispatchEvent(new PopStateEvent('popstate'))})
  await page.waitForURL(url=>url.pathname==='/projects/project/tasks/work/sessions/attempt',{timeout:setupTimeoutMs})
  assert.equal(new URL(page.url()).pathname,'/projects/project/tasks/work/sessions/attempt','Saved /tasks/:id/sessions link must preserve the session subpath')
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.evaluate(()=>{history.pushState({},'',"/tasks/room-only");dispatchEvent(new PopStateEvent('popstate'))})
  await page.waitForURL(url=>url.pathname.startsWith('/inbox/')&&url.searchParams.get('work')==='room-only',{timeout:setupTimeoutMs})
  assert.ok(new URL(page.url()).pathname.startsWith('/inbox/'),'Saved room-only /tasks/:id link must redirect to the Inbox work panel')
  await page.goto(new URL('/projects/project/tasks/work',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('[aria-label="Task session"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.ok(new URL(page.url()).pathname.startsWith('/projects/project/tasks/work'),'Project task page must stay on the canonical route, got '+new URL(page.url()).pathname)
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor({timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`canonical-project-task-${width}.png`)})
  await verifyProjectTerminalFirstOpen()
  state.activeTerminalSessionsFixture=[]
  await page.goto(new URL('/projects/project/tasks/work/sessions/attempt',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  // A live PTY in watch mode is fully writable after the first keystroke. Opening
  // the session must show a calm loader until it attaches, and the composer must
  // never claim there is no live terminal when there is one.
  state.terminalHandshakeMode='watch'
  state.terminalHandshakeDelayMs=3500
  state.pendingTerminalHandshake=null
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('[aria-label="Task session"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  const bootLoader=page.locator('[data-terminal-booting]')
  await bootLoader.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await page.locator('[data-terminal-readonly-reason]').count(),0,`A still-attaching session must not be described as log-only (${width}px)`)
  await page.screenshot({path:path.join(output,`session-loading-${width}.png`)})
  for(let waited=0;typeof state.pendingTerminalHandshake!=='function'&&waited<15000;waited+=100)await page.waitForTimeout(100)
  assert.equal(typeof state.pendingTerminalHandshake,'function','Fixture must hold the handshake so the boot state is inspected')
  state.pendingTerminalHandshake()
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor({timeout:setupTimeoutMs})
  await bootLoader.waitFor({state:'detached',timeout:setupTimeoutMs})
  assert.equal(await page.locator('[data-terminal-readonly-reason]').count(),0,`A live watch-mode terminal must not claim there is no terminal (${width}px)`)
  await page.screenshot({path:path.join(output,`session-watch-live-${width}.png`)})
  state.terminalHandshakeMode='interactive'
  state.terminalHandshakeDelayMs=0
  state.pendingTerminalHandshake=null
  const qrTrigger = page.locator('[data-testid="terminal-quick-reply-trigger"]')
  await qrTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
  const qrInput = page.locator('#terminal_composer_input')
  const qrSendBtn = page.locator('[aria-label="Terminal input composer"] button.composer-send')
  const [qrTriggerBox, qrInputBox, qrSendBox] = await Promise.all([
    qrTrigger.boundingBox(),
    qrInput.boundingBox(),
    qrSendBtn.boundingBox(),
  ])
  assert.ok(qrTriggerBox && qrInputBox && qrSendBox, 'TerminalComposer controls must have bounding boxes')
  assert.ok(qrInputBox.width >= 150, `Terminal input width (${qrInputBox.width}px) must stay comfortable on ${width}px`)
  assert.ok(qrInputBox.x + qrInputBox.width <= qrTriggerBox.x + 2, 'Quick reply button must be to the right of input')
  assert.ok(qrTriggerBox.x + qrTriggerBox.width <= qrSendBox.x + 2, 'Quick reply button must be immediately beside Mic/Send button without overlap')
  if(width===390){
    // Typing is the trigger: focusing the command composer must bring the
    // terminal accessory keys up on its own, with no manual toolbar toggle.
    await qrInput.click()
    const accessory=page.locator('[role="toolbar"][aria-label="Terminal Mobile Toolbar"]')
    await accessory.waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await page.getByRole('button',{name:/Toggle mobile keyboard/i}).count(),0,'Accessory keys must open from typing, not a toolbar toggle')
    await page.screenshot({path:path.join(output,`session-keyboard-${width}.png`)})
    // The bar is only useful if its keys actually reach the PTY: press ESC and
    // require the encoded MSG_DATA frame (0x1b) on the terminal socket.
    const inputsBefore=(await Promise.resolve(state.receivedTerminalInputs.length))
    await accessory.getByRole('button',{name:'ESC',exact:true}).click()
    await page.waitForTimeout(200)
    assert.ok(state.receivedTerminalInputs.slice(inputsBefore).includes('\x1b'),'ESC key must inject the ESC byte into the PTY')
    await qrInput.evaluate(el=>el.blur())
    await accessory.waitFor({state:'detached',timeout:setupTimeoutMs})
  } else {
    // A non-touch desktop must never surface the accessory keys: not at full
    // width, and not when the owner narrows the browser below the old mobile
    // breakpoint. Width used to be mistaken for a touch device here.
    const accessory=page.locator('[role="toolbar"][aria-label="Terminal Mobile Toolbar"]')
    await qrInput.click()
    await page.waitForTimeout(300)
    assert.equal(await accessory.count(),0,`Accessory keys must stay hidden on a non-touch desktop (${width}px)`)
    await page.screenshot({path:path.join(output,`session-keyboard-desktop-full-${width}.png`)})
    await qrInput.evaluate(el=>el.blur())
    await page.setViewportSize({width:700,height:1000})
    await page.waitForTimeout(300)
    await qrInput.click()
    await page.waitForTimeout(300)
    assert.equal(await accessory.count(),0,'A narrowed non-touch desktop window must not show accessory keys')
    await page.screenshot({path:path.join(output,`session-keyboard-narrow-desktop-${width}.png`)})
    await qrInput.evaluate(el=>el.blur())
    await page.setViewportSize({width,height:1000})
    await page.waitForTimeout(300)
  }
  await qrTrigger.click()
  const qrPopover = page.locator('[data-testid="terminal-quick-reply-popover"]')
  await qrPopover.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`terminal-quick-reply-popover-${width}.png`)})
  await page.locator('[data-testid="terminal-quick-reply-search"]').fill('test')
  const beforeQrText = await qrInput.inputValue()
  const qrFirstItem = page.locator('[data-testid="terminal-quick-reply-item"]').first()
  await qrFirstItem.waitFor({state:'visible',timeout:setupTimeoutMs})
  const expectedText = await qrFirstItem.locator('p').innerText()
  await qrFirstItem.click()
  await qrPopover.waitFor({state:'hidden',timeout:setupTimeoutMs})
  const expectedAfterQr = beforeQrText.trim() ? `${beforeQrText.trimEnd()} ${expectedText}` : expectedText
  assert.equal(await qrInput.inputValue(), expectedAfterQr, 'Selecting a quick reply must insert its text without auto-sending')
  const isFocused = await qrInput.evaluate((el) => document.activeElement === el)
  assert.equal(isFocused, true, 'Selecting a quick reply must focus the terminal input')
  // Verify creating a quick reply persists via the server API so other devices see it
  if(width===1440){
    const title=`Cek build ${width}`
    await qrTrigger.click()
    await qrPopover.waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.locator('[data-testid="terminal-quick-reply-manage"]').click()
    const manageDialog=page.getByRole('dialog',{name:/Quick replies|Balasan cepat/i})
    await manageDialog.waitFor({state:'visible',timeout:setupTimeoutMs})
    await manageDialog.getByRole('button',{name:/New template|Template baru/i}).click()
    await manageDialog.getByPlaceholder(/Jalankan test/i).fill(title)
    await manageDialog.getByPlaceholder(/Tulis perintah/i).fill('Cek build dan laporkan error.')
    const createReq=page.waitForResponse(res=>res.url().includes('/api/v1/terminal/quick-replies')&&res.request().method()==='POST')
    await manageDialog.getByRole('button',{name:/Save|Simpan/i}).click()
    assert.equal((await createReq).status(),201,'Creating a quick reply must persist via POST /api/v1/terminal/quick-replies')
    await manageDialog.getByText(title).waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.keyboard.press('Escape')
  }
  // Verify `/` slash commands still open without conflict, then restore
  await qrInput.fill('/')
  await page.getByText('Slash Commands', {exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await qrInput.fill(beforeQrText)
  // The terminal canvas is permanently dark (bg-[#141414]) in both app themes,
  // so its composer must resolve the dark palette too. In a light app theme the
  // composer used to paint a bright band under the terminal.
  {
    const terminalComposer=page.locator('[data-terminal-composer]')
    await terminalComposer.waitFor({state:'visible',timeout:setupTimeoutMs})
    const surfaces=()=>terminalComposer.evaluate(root=>{
      const read=el=>{
        if(!el)return null
        const style=getComputedStyle(el)
        return {color:style.color,background:style.backgroundColor}
      }
      const channels=value=>(value.match(/[\d.]+/g)||[]).slice(0,3).map(Number)
      const luminance=value=>{
        const c=channels(value).map(v=>{v/=255;return v<=0.03928?v/12.92:((v+0.055)/1.055)**2.4})
        return 0.2126*c[0]+0.7152*c[1]+0.0722*c[2]
      }
      const rootStyle=getComputedStyle(root)
      return {
        root:read(root),
        capsule:read(root.querySelector('.wa-input-capsule')),
        input:read(root.querySelector('#terminal_composer_input')),
        placeholder:getComputedStyle(root.querySelector('#terminal_composer_input')).getPropertyValue('--wa-meta').trim(),
        accessory:read(root.querySelector('.wa-action-btn')),
        send:read(root.querySelector('button.composer-send')),
        background:rootStyle.backgroundColor,
        rootLuminance:luminance(rootStyle.backgroundColor),
        capsuleLuminance:luminance((root.querySelector('.wa-input-capsule')&&getComputedStyle(root.querySelector('.wa-input-capsule')).backgroundColor)||'rgb(0,0,0)'),
        inputLuminance:luminance(getComputedStyle(root.querySelector('#terminal_composer_input')).color),
      }
    })
    for(const theme of ['light','dark']){
      await page.evaluate(name=>document.documentElement.classList.toggle('dark',name==='dark'),theme)
      await page.waitForTimeout(150)
      const seen=await surfaces()
      assert.ok(seen.background==='rgb(20, 20, 20)',`Terminal composer wrapper must stay #141414 in ${theme} app theme (got ${seen.background}) at ${width}px`)
      assert.ok(seen.rootLuminance<0.05,`Terminal composer must not paint a bright band in ${theme} app theme (luminance ${seen.rootLuminance.toFixed(3)}) at ${width}px`)
      assert.ok(seen.capsuleLuminance>seen.rootLuminance,`Input capsule must stay a shade brighter than the terminal canvas (${theme}, ${width}px)`)
      assert.ok(seen.capsuleLuminance<0.15,`Input capsule must stay dark, not become a light band (${theme}, ${width}px)`)
      assert.ok(seen.inputLuminance>0.6,`Composer text must keep readable light contrast in ${theme} app theme (${width}px)`)
      assert.ok(seen.accessory&&seen.accessory.color!=='rgb(20, 20, 20)',`Attachment icon must stay readable in ${theme} app theme (${width}px)`)
      assert.ok(seen.send&&seen.send.color!=='rgb(20, 20, 20)',`Send/mic control must stay readable in ${theme} app theme (${width}px)`)
      terminalSurfaces[theme]={background:seen.background,capsule:seen.capsule.background,text:seen.input.color,rootLuminance:Number(seen.rootLuminance.toFixed(4)),capsuleLuminance:Number(seen.capsuleLuminance.toFixed(4)),textLuminance:Number(seen.inputLuminance.toFixed(4))}
      await page.screenshot({path:path.join(output,`terminal-composer-${theme}-${width}.png`)})
    }
    await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  }
  // Test Stop/Cancel session modal
  const cancelButton = page.locator("button[aria-label=\"Stop session\"], button[aria-label=\"Cancel session\"], button[aria-label=\"Hentikan sesi\"]")
  await cancelButton.waitFor({state: "visible", timeout:setupTimeoutMs})
  await cancelButton.click()
  const dialog = page.locator("dialog[open]")
  await dialog.waitFor({state: "visible", timeout:setupTimeoutMs})
  const modalHeading = dialog.locator("h2")
  await modalHeading.waitFor({state: "visible", timeout:setupTimeoutMs})
  const keepRunning = dialog.locator("button.action-secondary")
  const confirmCancel = dialog.locator("button.action-primary")
  assert.ok(await keepRunning.isVisible(), "Keep running button must be visible")
  assert.ok(await confirmCancel.isVisible(), "Stop/Cancel session button must be visible")
  const artifactName = width === 390 ? "mobile.png" : "desktop.png"
  await page.screenshot({path: path.join(output, artifactName)})
  await page.screenshot({path: path.join(output, `cancel-modal-${width}.png`)})
  await keepRunning.click()
  await dialog.waitFor({state: "hidden", timeout:setupTimeoutMs})
  state.sessionStatus='succeeded'
  await page.locator('[aria-label="Session result"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`session-result-${width}.png`)})
  await page.goto(new URL(`/projects/project/tasks/${interruptedTerminalId}/sessions/latest`,origin).href,{waitUntil:'domcontentloaded'})
  const session=page.getByRole('region',{name:'Task session'})
  await session.locator('.xterm-screen').getByText('go test ./internal/server — running',{exact:false}).waitFor({state:'visible'})
  const stoppedBanner=session.getByText(/^(Sesi terminal dihentikan|Terminal session stopped)$/)
  assert.equal(await stoppedBanner.count(),0,'The live PTY overrides the stale cancelled task')
  assert.equal(await session.getByText(restartError,{exact:true}).count(),0)
  assert.equal(await session.getByText('Session needs attention · View detail',{exact:true}).count(),0)
  await session.locator('#terminal_composer_input').waitFor({state:'visible'})
  state.interruptedTerminalSocket.close({code:1012})
  // Prove the second socket painted output while the attempt history stayed unchanged.
  await session.locator('.xterm-screen').getByText('go test ./internal/server — still running',{exact:false}).waitFor({state:'visible'})
  assert.equal(state.interruptedTerminalDials,2)
  assert.equal(await stoppedBanner.count(),0)
  await session.locator('#terminal_composer_input').waitFor({state:'visible'})
  await page.screenshot({path:path.join(output,`terminal-reconnected-${width}.png`)})
  state.interruptedTerminalLive=false
  state.interruptedTerminalSocket.close({code:1000})
  await stoppedBanner.waitFor({state:'visible'})
  await session.getByRole('button',{name:/Mulai Sesi Baru|Start new session/}).waitFor({state:'visible'})
  await session.locator('#terminal_composer_input').waitFor({state:'hidden'})
  assert.equal(await session.locator('#terminal_composer_input').count(),0,`Dedicated terminal command input must be hidden when session stopped (${width}px)`)
  assert.equal(await session.getByPlaceholder(/Ketik perintah atau input\.\.\.|Type command or input\.\.\./).count(),0,`Dedicated terminal composer placeholder must be hidden when session stopped (${width}px)`)
  assert.equal(await session.getByText(/^(Gagal membuka terminal proyek\. Coba lagi\.|Could not load project terminal\. Try again\.)$/).count(),0,'Clean stop must not show a load failure error')
  await page.screenshot({path:path.join(output,`terminal-stopped-${width}.png`)})

  assert.equal(await page.getByText('Something went wrong',{exact:true}).count(),0)
  assert.deepEqual(errors,[])
}
