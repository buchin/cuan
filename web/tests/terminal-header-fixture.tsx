import React from 'react'
import { createRoot } from 'react-dom/client'
import { TerminalSessionHeader } from '../src/features/tasks/terminal/TerminalSessionHeader'
import '../src/index.css'

function Fixture() {
  return (
    <main className="flex min-h-screen flex-col bg-[#141414] text-[#e8e8ea]">
      <TerminalSessionHeader
        taskId="task-visual-check"
        title="Inbox terminal visual check"
        activeTerminals={[]}
        onSelectTerminal={() => {}}
        onRefreshTerminals={() => {}}
        statusBadge={null}
        controlsRef={() => {}}
        t={(key) => key}
        language="en"
      />
      <div aria-label="Terminal canvas" data-testid="terminal-canvas" className="min-h-0 flex-1 bg-[#141414]" />
    </main>
  )
}

const rootEl = document.getElementById('root')
if (rootEl) createRoot(rootEl).render(<Fixture />)
