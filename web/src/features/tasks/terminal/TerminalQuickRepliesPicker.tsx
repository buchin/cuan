import { useCallback, useEffect, useRef, useState } from 'react'
import { Edit2, Plus, Search, Settings2, Trash2, Zap } from 'lucide-react'
import { ActionDialog } from '../../../components/dialogs/ActionDialog'
import { Button } from '../../../components/ui/button'
import { FormField, FormGrid, Input, Textarea } from '../../../components/ui/forms'
import { useLanguage } from '../../../context/LanguageContext'
import {
  createTerminalQuickReply,
  deleteTerminalQuickReply,
  filterTerminalQuickReplies,
  loadTerminalQuickReplies,
  notifyTerminalQuickRepliesChanged,
  saveTerminalQuickReplies,
  syncTerminalQuickRepliesWithServer,
  TERMINAL_QUICK_REPLIES_CHANGED_EVENT,
  updateTerminalQuickReply,
  type TerminalQuickReply,
} from './terminalQuickReplies'

export interface TerminalQuickRepliesPickerProps {
  onSelect: (content: string) => void
  disabled?: boolean
}

export function TerminalQuickRepliesPicker({
  onSelect,
  disabled = false,
}: TerminalQuickRepliesPickerProps) {
  const { t } = useLanguage()
  const [isOpen, setIsOpen] = useState(false)
  const [manageOpen, setManageOpen] = useState(false)
  const [items, setItems] = useState<TerminalQuickReply[]>(() => loadTerminalQuickReplies())
  const [search, setSearch] = useState('')
  const [manageSearch, setManageSearch] = useState('')
  const [editingItem, setEditingItem] = useState<TerminalQuickReply | null>(null)
  const [isCreating, setIsCreating] = useState(false)
  const [formTitle, setFormTitle] = useState('')
  const [formShortcut, setFormShortcut] = useState('')
  const [formContent, setFormContent] = useState('')
  const [formError, setFormError] = useState('')
  const [saving, setSaving] = useState(false)
  const [deletingId, setDeletingId] = useState<string | null>(null)
  const popoverRef = useRef<HTMLDivElement>(null)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const refreshFromServer = useCallback(async () => {
    try {
      const synced = await syncTerminalQuickRepliesWithServer()
      if (mountedRef.current) {
        setItems(synced)
      }
    } catch {
      // Keep cached quick replies visible when offline or temporarily unreachable.
    }
  }, [])

  // Load from server on mount and keep synced across devices/tabs on focus, visibility, and local mutations
  useEffect(() => {
    void refreshFromServer()
    const handleRefresh = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      void refreshFromServer()
    }
    window.addEventListener('focus', handleRefresh)
    document.addEventListener('visibilitychange', handleRefresh)
    window.addEventListener(TERMINAL_QUICK_REPLIES_CHANGED_EVENT, handleRefresh)
    return () => {
      window.removeEventListener('focus', handleRefresh)
      document.removeEventListener('visibilitychange', handleRefresh)
      window.removeEventListener(TERMINAL_QUICK_REPLIES_CHANGED_EVENT, handleRefresh)
    }
  }, [refreshFromServer])

  useEffect(() => {
    if (!isOpen) return
    void refreshFromServer()
    const handleClickOutside = (e: MouseEvent) => {
      if (popoverRef.current && !popoverRef.current.contains(e.target as Node)) {
        setIsOpen(false)
      }
    }
    const handleEscape = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setIsOpen(false)
      }
    }
    document.addEventListener('mousedown', handleClickOutside)
    document.addEventListener('keydown', handleEscape)
    return () => {
      document.removeEventListener('mousedown', handleClickOutside)
      document.removeEventListener('keydown', handleEscape)
    }
  }, [isOpen, refreshFromServer])

  useEffect(() => {
    if (manageOpen) {
      void refreshFromServer()
    }
  }, [manageOpen, refreshFromServer])

  const filteredItems = filterTerminalQuickReplies(items, search)
  const filteredManageItems = filterTerminalQuickReplies(items, manageSearch)

  const handleApply = (content: string) => {
    onSelect(content)
    setIsOpen(false)
    setSearch('')
    // The clicked item unmounts with the popover, so focus would otherwise fall
    // back to <body> and the composer would look inert right after inserting.
    // The composer owns the real insert target; ask it to take focus.
    requestAnimationFrame(() => {
      const input = document.getElementById('terminal_composer_input') as HTMLTextAreaElement | null
      input?.focus({ preventScroll: true })
    })
  }

  const openManageDialog = () => {
    setIsOpen(false)
    setItems(loadTerminalQuickReplies())
    setIsCreating(false)
    setEditingItem(null)
    setFormError('')
    setManageOpen(true)
  }

  const handleStartCreate = () => {
    setFormTitle('')
    setFormShortcut('')
    setFormContent('')
    setFormError('')
    setEditingItem(null)
    setIsCreating(true)
  }

  const handleStartEdit = (item: TerminalQuickReply) => {
    setFormTitle(item.title)
    setFormShortcut(item.shortcut || '')
    setFormContent(item.content)
    setFormError('')
    setIsCreating(false)
    setEditingItem(item)
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    if (saving) return
    const cleanTitle = formTitle.trim()
    const cleanShortcut = formShortcut.trim().replace(/^\/+/, '')
    const cleanContent = formContent.trim()

    if (!cleanTitle) {
      setFormError(t('Title is required.'))
      return
    }
    if (!cleanContent) {
      setFormError(t('Content is required.'))
      return
    }

    setSaving(true)
    setFormError('')
    try {
      let next: TerminalQuickReply[]
      if (editingItem) {
        const updated = await updateTerminalQuickReply(editingItem.id, {
          title: cleanTitle,
          content: cleanContent,
          shortcut: cleanShortcut,
        })
        next = items.map((it) => (it.id === editingItem.id ? updated : it))
      } else {
        const created = await createTerminalQuickReply({
          title: cleanTitle,
          content: cleanContent,
          shortcut: cleanShortcut,
        })
        next = [created, ...items.filter((it) => it.id !== created.id)]
      }

      saveTerminalQuickReplies(next)
      if (mountedRef.current) {
        setItems(next)
        setIsCreating(false)
        setEditingItem(null)
        setFormError('')
      }
      notifyTerminalQuickRepliesChanged()
    } catch (err: unknown) {
      if (mountedRef.current) {
        const message = err instanceof Error ? err.message : ''
        setFormError(message || t('Could not save template. Please try again.'))
      }
    } finally {
      if (mountedRef.current) {
        setSaving(false)
      }
    }
  }

  const handleDelete = async (id: string) => {
    if (deletingId) return
    setDeletingId(id)
    setFormError('')
    try {
      await deleteTerminalQuickReply(id)
      const next = items.filter((it) => it.id !== id)
      saveTerminalQuickReplies(next)
      if (mountedRef.current) {
        setItems(next)
      }
      notifyTerminalQuickRepliesChanged()
    } catch (err: unknown) {
      if (mountedRef.current) {
        const message = err instanceof Error ? err.message : ''
        setFormError(message || t('Could not delete template. Please try again.'))
      }
    } finally {
      if (mountedRef.current) {
        setDeletingId(null)
      }
    }
  }

  return (
    <div className="sm:relative inline-block" ref={popoverRef}>
      <button
        type="button"
        disabled={disabled}
        onClick={() => setIsOpen((prev) => !prev)}
        className="wa-action-btn flex h-9 w-9 sm:h-9.5 sm:w-9.5 items-center justify-center rounded-full active:scale-95 disabled:pointer-events-none disabled:opacity-40 shrink-0 cursor-pointer"
        title={t('Quick replies')}
        aria-label={t('Quick replies')}
        aria-haspopup="dialog"
        aria-expanded={isOpen}
        data-testid="terminal-quick-reply-trigger"
      >
        <Zap className="h-[18px] w-[18px]" />
      </button>

      {isOpen && (
        <div
          role="dialog"
          aria-label={t('Quick replies')}
          className="absolute left-0 right-0 bottom-full mb-2 z-50 sm:left-auto sm:right-0 sm:bottom-12 sm:mb-0 sm:w-80 rounded-2xl border border-border/60 bg-card/95 backdrop-blur-md p-3 text-card-foreground shadow-xl animate-in fade-in slide-in-from-bottom-2 duration-150"
          data-testid="terminal-quick-reply-popover"
        >
          <div className="flex items-center justify-between px-0.5 pb-2.5 border-b border-border/40 mb-2.5">
            <span className="font-semibold text-xs flex items-center gap-1.5 text-foreground">
              <Zap className="h-3.5 w-3.5 text-primary" />
              <span>{t('Quick replies')}</span>
            </span>
            <button
              type="button"
              onClick={openManageDialog}
              className="text-[11px] font-medium text-muted-foreground hover:text-foreground flex items-center gap-1 px-1.5 py-1 rounded-md hover:bg-muted/70 transition-colors cursor-pointer"
              title={t('Manage templates')}
              data-testid="terminal-quick-reply-manage"
            >
              <Settings2 className="h-3 w-3" />
              <span>{t('Manage')}</span>
            </button>
          </div>

          <div className="relative mb-2">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-muted-foreground/70" />
            <input
              type="text"
              autoFocus
              placeholder={t('Search templates')}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className="w-full rounded-lg border border-transparent bg-muted/55 pl-8 pr-3 py-2 text-xs text-foreground placeholder:text-muted-foreground/70 outline-none transition-colors focus:bg-muted/80 focus:border-border/50"
              data-testid="terminal-quick-reply-search"
            />
          </div>

          <div className="max-h-64 sm:max-h-60 overflow-y-auto space-y-0.5 pr-0.5">
            {filteredItems.length === 0 ? (
              <div className="py-5 text-center text-xs text-muted-foreground">
                <p>{t('No templates found')}</p>
                <button
                  type="button"
                  onClick={() => {
                    openManageDialog()
                    handleStartCreate()
                  }}
                  className="mt-1.5 text-primary hover:underline text-xs cursor-pointer"
                >
                  + {t('New template')}
                </button>
              </div>
            ) : (
              filteredItems.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => handleApply(item.content)}
                  className="w-full text-left px-2.5 py-2.5 sm:py-2 rounded-lg hover:bg-muted/60 active:bg-muted transition-colors flex flex-col gap-1 group cursor-pointer"
                  data-testid="terminal-quick-reply-item"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[13px] sm:text-xs font-medium text-foreground truncate flex-1">
                      {item.title}
                    </span>
                    {item.shortcut && (
                      <span className="font-mono text-[11px] font-medium text-muted-foreground/80 shrink-0">
                        {item.shortcut}
                      </span>
                    )}
                  </div>
                  <p className="text-xs sm:text-[11px] text-muted-foreground/85 line-clamp-1 leading-relaxed">
                    {item.content}
                  </p>
                </button>
              ))
            )}
          </div>
        </div>
      )}

      <ActionDialog
        open={manageOpen}
        title={t('Quick replies')}
        onClose={() => {
          setManageOpen(false)
          setIsCreating(false)
          setEditingItem(null)
        }}
      >
        <div className="space-y-4 text-foreground">
          {formError && (
            <p className="rounded-lg bg-destructive/15 px-3 py-2 text-xs text-destructive border border-destructive/20">
              {formError}
            </p>
          )}

          {isCreating || editingItem ? (
            <form onSubmit={handleSave} className="space-y-3.5">
              <div className="flex items-center justify-between border-b border-border pb-2">
                <h3 className="font-semibold text-sm">
                  {editingItem ? t('Edit template') : t('New template')}
                </h3>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setIsCreating(false)
                    setEditingItem(null)
                    setFormError('')
                  }}
                >
                  {t('Cancel')}
                </Button>
              </div>

              <FormGrid cols={2}>
                <FormField label={t('Title')}>
                  <Input
                    type="text"
                    required
                    maxLength={80}
                    value={formTitle}
                    onChange={(e) => setFormTitle(e.target.value)}
                    placeholder="e.g. Jalankan test"
                  />
                </FormField>

                <FormField label={`${t('Shortcut')} (opsional)`}>
                  <Input
                    type="text"
                    maxLength={32}
                    mono
                    value={formShortcut}
                    onChange={(e) => setFormShortcut(e.target.value.replace(/\s+/g, ''))}
                    placeholder="test"
                  />
                </FormField>
              </FormGrid>

              <FormField label={t('Content')}>
                <Textarea
                  required
                  rows={3}
                  maxLength={4000}
                  value={formContent}
                  onChange={(e) => setFormContent(e.target.value)}
                  placeholder="Tulis perintah atau prompt yang sering dipakai…"
                  className="min-h-[84px]"
                />
              </FormField>

              <div className="flex justify-end gap-2 pt-2 border-t border-border">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={saving}
                  onClick={() => {
                    setIsCreating(false)
                    setEditingItem(null)
                    setFormError('')
                  }}
                >
                  {t('Cancel')}
                </Button>
                <Button type="submit" size="sm" disabled={saving}>
                  {saving ? t('Saving...') : t('Save')}
                </Button>
              </div>
            </form>
          ) : (
            <>
              <div className="flex flex-col sm:flex-row gap-2 items-stretch sm:items-center justify-between">
                <div className="relative flex-1">
                  <Search className="absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
                  <Input
                    type="text"
                    placeholder={t('Search templates')}
                    value={manageSearch}
                    onChange={(e) => setManageSearch(e.target.value)}
                    className="pl-9 h-9 text-sm"
                  />
                </div>
                <Button size="sm" onClick={handleStartCreate} className="gap-1.5 h-9 shrink-0">
                  <Plus className="h-4 w-4" />
                  <span>{t('New template')}</span>
                </Button>
              </div>

              <div className="max-h-72 overflow-y-auto space-y-1.5 pr-0.5">
                {filteredManageItems.length === 0 ? (
                  <p className="py-6 text-center text-xs text-muted-foreground">
                    {t('No templates found')}
                  </p>
                ) : (
                  filteredManageItems.map((item) => (
                    <div
                      key={item.id}
                      className="flex items-start justify-between gap-2 rounded-lg border border-border/70 bg-muted/20 p-2.5"
                    >
                      <button
                        type="button"
                        onClick={() => {
                          onSelect(item.content)
                          setManageOpen(false)
                        }}
                        className="min-w-0 flex-1 text-left cursor-pointer"
                      >
                        <div className="flex items-center gap-2">
                          <span className="text-xs font-semibold text-foreground truncate">
                            {item.title}
                          </span>
                          {item.shortcut && (
                            <span className="font-mono text-[10px] text-muted-foreground shrink-0">
                              {item.shortcut}
                            </span>
                          )}
                        </div>
                        <p className="mt-0.5 text-xs text-muted-foreground line-clamp-2">
                          {item.content}
                        </p>
                      </button>
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          onClick={() => handleStartEdit(item)}
                          className="p-1.5 rounded text-muted-foreground hover:text-foreground hover:bg-muted transition-colors cursor-pointer"
                          title={t('Edit template')}
                          aria-label={t('Edit template')}
                        >
                          <Edit2 className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={deletingId === item.id}
                          onClick={() => void handleDelete(item.id)}
                          className="p-1.5 rounded text-muted-foreground hover:text-destructive hover:bg-destructive/10 transition-colors cursor-pointer disabled:opacity-40"
                          title={t('Delete')}
                          aria-label={t('Delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))
                )}
              </div>
            </>
          )}
        </div>
      </ActionDialog>
    </div>
  )
}
