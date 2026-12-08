export type TerminalGrid = { cols: number; rows: number }

// One geometry calculation for the PTY, as in Fural: fit whole measured cells.
//
// xterm paints every row onto a canvas that is exactly `cols * cellWidth` wide,
// and its own viewport reserves a scrollbar gutter on platforms that render
// classic (space-taking) scrollbars. Measuring only the container width asks
// the PTY for more columns than the visible canvas can show, so the right edge
// is clipped by one or two characters — a wrapped separator and a cut-off
// `[ctrl+o to expand]` hint are the visible symptoms. Reserve the gutter that
// the renderer actually loses before dividing into cells.
export function terminalGrid(
  width: number,
  height: number,
  cellWidth: number,
  cellHeight: number,
  gutter = 0,
): TerminalGrid | null {
  if (![width, height, cellWidth, cellHeight].every(value => Number.isFinite(value) && value > 0)) return null
  const usableWidth = width - (Number.isFinite(gutter) && gutter > 0 ? gutter : 0)
  const cols = Math.floor(usableWidth / cellWidth), rows = Math.floor(height / cellHeight)
  return cols >= 2 && rows >= 1 ? { cols, rows } : null
}

// The horizontal space the terminal canvas cannot use: the viewport's classic
// scrollbar, any padding on the xterm element itself, and the vertical scrollbar
// lane xterm overlays on top of the right edge. The overlay lane takes no layout
// space, so it cannot be derived from offset/client widths — it has to be
// measured or mirrored from the renderer. Hiding it (the mobile stylesheet)
// yields zero and restores the full width.
export function terminalGutter(
  mount: { clientWidth: number } | null | undefined,
  viewport: { offsetWidth: number; clientWidth: number } | null | undefined,
  padding: { left: number; right: number } | null | undefined,
  overlayScrollbar = 0,
): number {
  if (!mount) return 0
  const scrollbar = viewport ? Math.max(0, viewport.offsetWidth - viewport.clientWidth) : 0
  const inset = padding ? Math.max(0, padding.left) + Math.max(0, padding.right) : 0
  const overlay = Number.isFinite(overlayScrollbar) && overlayScrollbar > 0 ? overlayScrollbar : 0
  return scrollbar + inset + overlay
}

export class TerminalResizeGate {
  private socket: object | null = null
  private previous: TerminalGrid | null = null
  send(socket: object, grid: TerminalGrid, send: (grid: TerminalGrid) => void): boolean {
    if (this.socket === socket && this.previous?.cols === grid.cols && this.previous.rows === grid.rows) return false
    send(grid)
    this.socket = socket
    this.previous = grid
    return true
  }
}
