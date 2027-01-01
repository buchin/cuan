import { useState, useEffect, useMemo, useCallback } from 'react'
import { Link, useLocation } from 'react-router-dom'
import {
  Brain,
  Sparkles,
  Terminal,
  Plus,
  Pencil,
  Trash2,
  RotateCcw,
  Check,
  AlertTriangle,
  Info,
  X,
  ArrowLeft,
  ShieldCheck,
  FileText,
} from 'lucide-react'
import { ListSearch, ListTabs, ListTab } from '../../components/layout/ListControls'
import { useLanguage } from '../../context/LanguageContext'
import {
  tasteApi,
  type TasteItem,
  type TasteProfile,
  type TasteCategory,
} from '../../api/taste'
import { ActionDialog } from '../../components/dialogs/ActionDialog'
import { Badge } from '../../components/ui/badge'
import { FormField, Input, Textarea } from '../../components/ui/forms'

export interface AgentMemoryViewProps {
  showHeading?: boolean
  embedded?: boolean
  returnTo?: string
}

export function AgentMemoryView({
  showHeading = true,
  embedded = false,
  returnTo,
}: AgentMemoryViewProps) {
  const { t } = useLanguage()
  const location = useLocation()

  const query = new URLSearchParams(location.search)
  const resolvedReturnTo =
    returnTo ||
    (query.get('returnTo') === '/chat' || query.get('returnTo') === '/studio'
      ? '/chat'
      : query.get('returnTo') || '')

  const [profile, setProfile] = useState<TasteProfile | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [feedback, setFeedback] = useState<{
    type: 'success' | 'error'
    message: string
  } | null>(null)

  const [selectedCategory, setSelectedCategory] = useState<'all' | 'brand' | 'technical'>('all')
  const [searchQuery, setSearchQuery] = useState('')

  const [addModalOpen, setAddModalOpen] = useState(false)
  const [editingItem, setEditingItem] = useState<TasteItem | null>(null)
  const [deleteConfirmItem, setDeleteConfirmItem] = useState<TasteItem | null>(null)
  const [resetModalOpen, setResetModalOpen] = useState(false)

  const [formCategory, setFormCategory] = useState<TasteCategory>('brand')
  const [formTopic, setFormTopic] = useState('')
  const [formContent, setFormContent] = useState('')
  const [formSaving, setFormSaving] = useState(false)
  const [formError, setFormError] = useState<string | null>(null)
  const [actionBusy, setActionBusy] = useState(false)

  const loadProfile = useCallback(async () => {
    try {
      setLoading(true)
      setError(null)
      const data = await tasteApi.getProfile()
      setProfile(data)
    } catch (err: any) {
      setError(
        err?.message ||
          t('Failed to load agent memory profile. Please try again.'),
      )
    } finally {
      setLoading(false)
    }
  }, [t])

  useEffect(() => {
    void loadProfile()
  }, [loadProfile])

  useEffect(() => {
    if (!feedback) return
    const timer = setTimeout(() => setFeedback(null), 4000)
    return () => clearTimeout(timer)
  }, [feedback])

  const allItems = profile?.items ?? []
  const brandCount = profile?.brand_items?.length ?? 0
  const technicalCount = profile?.technical_items?.length ?? 0

  const categoryItems = useMemo(() => {
    if (selectedCategory === 'all') return allItems
    return allItems.filter((item) => item.category === selectedCategory)
  }, [allItems, selectedCategory])

  const filteredItems = useMemo(() => {
    const q = searchQuery.trim().toLowerCase()
    if (!q) return categoryItems
    return categoryItems.filter(
      (item) =>
        item.content.toLowerCase().includes(q) ||
        (item.topic || '').toLowerCase().includes(q),
    )
  }, [categoryItems, searchQuery])

  const hasActiveFilter = selectedCategory !== 'all' || searchQuery.trim().length > 0

  const clearFilters = () => {
    setSelectedCategory('all')
    setSearchQuery('')
  }

  const handleOpenAdd = (category?: TasteCategory) => {
    setFormCategory(category || (selectedCategory === 'technical' ? 'technical' : 'brand'))
    setFormTopic('')
    setFormContent('')
    setFormError(null)
    setAddModalOpen(true)
  }

  const handleOpenEdit = (item: TasteItem) => {
    setEditingItem(item)
    setFormCategory(item.category)
    setFormTopic(item.topic || '')
    setFormContent(item.content)
    setFormError(null)
  }

  const handleSaveNew = async (e: React.FormEvent) => {
    e.preventDefault()
    const content = formContent.trim()
    if (!content) {
      setFormError(t('Preference content is required.'))
      return
    }
    try {
      setFormSaving(true)
      setFormError(null)
      await tasteApi.createItem({
        category: formCategory,
        topic: formTopic.trim() || undefined,
        content,
      })
      setAddModalOpen(false)
      await loadProfile()
      setFeedback({ type: 'success', message: t('Preference added to agent memory.') })
    } catch (err: any) {
      setFormError(err?.message || t('Failed to save preference.'))
    } finally {
      setFormSaving(false)
    }
  }

  const handleSaveEdit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!editingItem) return
    const content = formContent.trim()
    if (!content) {
      setFormError(t('Preference content is required.'))
      return
    }
    try {
      setFormSaving(true)
      setFormError(null)
      await tasteApi.updateItem(editingItem.id, {
        category: formCategory,
        topic: formTopic.trim(),
        content,
      })
      setEditingItem(null)
      await loadProfile()
      setFeedback({ type: 'success', message: t('Preference updated.') })
    } catch (err: any) {
      setFormError(err?.message || t('Failed to update preference.'))
    } finally {
      setFormSaving(false)
    }
  }

  const handleConfirmDelete = async () => {
    if (!deleteConfirmItem) return
    try {
      setActionBusy(true)
      await tasteApi.deleteItem(deleteConfirmItem.id)
      setDeleteConfirmItem(null)
      await loadProfile()
      setFeedback({ type: 'success', message: t('Preference forgotten.') })
    } catch (err: any) {
      setFeedback({ type: 'error', message: err?.message || t('Failed to remove preference.') })
    } finally {
      setActionBusy(false)
    }
  }

  const handleConfirmReset = async () => {
    try {
      setActionBusy(true)
      const data = await tasteApi.resetProfile()
      setProfile(data)
      setResetModalOpen(false)
      clearFilters()
      setFeedback({ type: 'success', message: t('Agent memory reset to default templates.') })
    } catch (err: any) {
      setFeedback({ type: 'error', message: err?.message || t('Failed to reset agent memory.') })
    } finally {
      setActionBusy(false)
    }
  }

  const renderCategoryPicker = () => (
    <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
      <button
        type="button"
        onClick={() => setFormCategory('brand')}
        className={`min-h-11 flex items-center gap-2.5 rounded-lg border p-3 text-left text-sm transition-colors ${
          formCategory === 'brand'
            ? 'border-primary/60 bg-primary/5 text-foreground'
            : 'border-border/50 bg-transparent text-muted-foreground hover:bg-muted/40'
        }`}
      >
        <Sparkles className="h-4 w-4 shrink-0" />
        <span className="font-medium">{t('Brand & Voice')}</span>
      </button>
      <button
        type="button"
        onClick={() => setFormCategory('technical')}
        className={`min-h-11 flex items-center gap-2.5 rounded-lg border p-3 text-left text-sm transition-colors ${
          formCategory === 'technical'
            ? 'border-primary/60 bg-primary/5 text-foreground'
            : 'border-border/50 bg-transparent text-muted-foreground hover:bg-muted/40'
        }`}
      >
        <Terminal className="h-4 w-4 shrink-0" />
        <span className="font-medium">{t('Technical & Workflows')}</span>
      </button>
    </div>
  )

  return (
    <div className={`space-y-6 ${embedded ? '' : 'max-w-4xl'}`}>
      {resolvedReturnTo && (
        <Link
          to={resolvedReturnTo}
          className="inline-flex min-h-11 items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground transition-colors"
        >
          <ArrowLeft className="h-4 w-4" />
          <span>{t('Back')}</span>
        </Link>
      )}

      {/* Header */}
      <section className="space-y-4">
        <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
          {showHeading && (
            <div className="flex items-start gap-3.5">
              <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-primary/10 text-primary">
                <Brain className="h-6 w-6" />
              </div>
              <div>
                <h2 className="text-xl font-bold tracking-tight text-foreground">
                  {t('Agent Memory / Taste')}
                </h2>
                <p className="mt-1 text-sm text-muted-foreground leading-relaxed">
                  {t(
                    'Explicit brand guidelines and working preferences your agents remember. Ask in chat to save or edit directly here.',
                  )}
                </p>
              </div>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2.5 sm:self-center">
            <button
              type="button"
              onClick={() => handleOpenAdd()}
              className="action-primary min-h-11 inline-flex items-center gap-1.5 px-3.5 text-sm font-medium"
            >
              <Plus className="h-4 w-4" />
              <span>{t('Add Preference')}</span>
            </button>
          </div>
        </div>
      </section>

      {/* Secondary capacity & reset details */}
      <details className="border-y border-border/40 py-1">
        <summary className="min-h-11 cursor-pointer py-3 text-sm text-muted-foreground">
          {t('Memory capacity and reset')}
        </summary>
        <div className="space-y-4 pb-4 pt-1">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3 text-xs">
            <div className="flex items-center gap-2.5 rounded-lg bg-muted/40 p-2.5">
              <Sparkles className="h-4 w-4 text-muted-foreground shrink-0" />
              <div>
                <span className="font-semibold text-foreground">{t('Brand & Voice')}</span>
                <p className="text-muted-foreground">
                  {brandCount} / 15 {t('points active')}
                </p>
              </div>
            </div>
            <div className="flex items-center gap-2.5 rounded-lg bg-muted/40 p-2.5">
              <Terminal className="h-4 w-4 text-muted-foreground shrink-0" />
              <div>
                <span className="font-semibold text-foreground">{t('Technical & Workflows')}</span>
                <p className="text-muted-foreground">
                  {technicalCount} / 15 {t('points active')}
                </p>
              </div>
            </div>
            <div className="flex items-center gap-2.5 rounded-lg bg-muted/40 p-2.5">
              <ShieldCheck className="h-4 w-4 text-muted-foreground shrink-0" />
              <div>
                <span className="font-semibold text-foreground">{t('Context Window Guard')}</span>
                <p className="text-muted-foreground">
                  {t('15 item limit prevents token bloat')}
                </p>
              </div>
            </div>
          </div>

          <button
            type="button"
            onClick={() => setResetModalOpen(true)}
            className="action-secondary min-h-11 inline-flex items-center gap-1.5 px-3 text-sm text-muted-foreground hover:text-destructive"
            title={t('Reset all memory back to default templates')}
          >
            <RotateCcw className="h-4 w-4" />
            <span>{t('Reset All Memory')}</span>
          </button>
        </div>
      </details>

      {/* Feedback Banner */}
      {feedback && (
        <div
          role={feedback.type === 'error' ? 'alert' : 'status'}
          className={`flex items-center justify-between gap-3 rounded-lg border px-3.5 py-2.5 text-sm ${
            feedback.type === 'error'
              ? 'border-destructive/30 bg-destructive/5 text-destructive'
              : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
          }`}
        >
          <div className="flex items-center gap-2">
            {feedback.type === 'error' ? (
              <AlertTriangle className="h-4 w-4 shrink-0" />
            ) : (
              <Check className="h-4 w-4 shrink-0" />
            )}
            <span>{feedback.message}</span>
          </div>
          <button
            type="button"
            onClick={() => setFeedback(null)}
            aria-label={t('Dismiss')}
            className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-md opacity-70 hover:opacity-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      )}

      {/* Search & Category Tabs */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <ListTabs aria-label={t('Filter memory category')}>
          <ListTab
            selected={selectedCategory === 'all'}
            count={allItems.length}
            onClick={() => setSelectedCategory('all')}
          >
            {t('All Memory')}
          </ListTab>
          <ListTab
            selected={selectedCategory === 'brand'}
            count={brandCount}
            onClick={() => setSelectedCategory('brand')}
          >
            {t('Brand & Voice')}
          </ListTab>
          <ListTab
            selected={selectedCategory === 'technical'}
            count={technicalCount}
            onClick={() => setSelectedCategory('technical')}
          >
            {t('Technical & Workflows')}
          </ListTab>
        </ListTabs>

        <div className="w-full sm:w-64">
          <ListSearch
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder={t('Search memory…')}
          />
        </div>
      </div>

      <p
        data-testid="memory-visible-count"
        className="text-xs text-muted-foreground"
      >
        {filteredItems.length} {t('of')} {categoryItems.length} {t('preferences')}
      </p>

      {/* Loading */}
      {loading && (
        <div
          role="status"
          className="flex flex-col items-center justify-center p-12 text-center text-muted-foreground"
        >
          <Brain className="h-8 w-8 animate-pulse text-primary mb-3" />
          <p className="text-sm">{t('Loading agent memory preferences…')}</p>
        </div>
      )}

      {/* Error */}
      {!loading && error && (
        <div
          role="alert"
          className="rounded-xl border border-destructive/30 bg-destructive/5 p-5 text-center text-destructive"
        >
          <AlertTriangle className="mx-auto h-7 w-7 mb-2" />
          <p className="text-sm font-semibold">{error}</p>
          <button
            type="button"
            onClick={() => void loadProfile()}
            className="action-secondary mt-3 min-h-11 text-xs"
          >
            {t('Try again')}
          </button>
        </div>
      )}

      {/* Empty */}
      {!loading && !error && filteredItems.length === 0 && (
        <div className="rounded-xl border border-dashed border-border bg-card/50 p-8 text-center">
          <FileText className="mx-auto h-9 w-9 text-muted-foreground/60 mb-2" />
          <h3 className="text-base font-semibold text-foreground">
            {hasActiveFilter
              ? t('No preferences match these filters')
              : t('No memory preferences recorded yet')}
          </h3>
          <p className="mt-1 text-xs text-muted-foreground max-w-sm mx-auto leading-relaxed">
            {hasActiveFilter
              ? t('Clear the search and category filters to see all active memories.')
              : t(
                  'Add brand guidelines or technical rules to teach your agent how to work according to your taste.',
                )}
          </p>
          {hasActiveFilter ? (
            <button
              type="button"
              onClick={clearFilters}
              className="action-primary mt-4 min-h-11 px-4 text-xs font-medium"
              data-testid="memory-clear-filters"
            >
              {t('Show all active memories')}
            </button>
          ) : (
            <div className="mt-4 flex flex-wrap justify-center gap-2">
              <button
                type="button"
                onClick={() => handleOpenAdd()}
                className="action-primary min-h-11 inline-flex items-center gap-1.5 px-3.5 text-xs font-medium"
              >
                <Plus className="h-4 w-4" />
                <span>{t('Add First Preference')}</span>
              </button>
              <button
                type="button"
                onClick={() => setResetModalOpen(true)}
                className="action-secondary min-h-11 inline-flex items-center gap-1.5 px-3 text-xs"
              >
                <RotateCcw className="h-3.5 w-3.5" />
                <span>{t('Load Standard Defaults')}</span>
              </button>
            </div>
          )}
        </div>
      )}

      {/* Active Memory Items */}
      {!loading && !error && filteredItems.length > 0 && (
        <div className="divide-y divide-border/40">
          {filteredItems.map((item) => {
            const isBrand = item.category === 'brand'
            return (
              <article
                key={item.id}
                data-testid={`active-taste-card-${item.id}`}
                className="group relative flex flex-col justify-between py-5"
              >
                <div>
                  <div className="flex flex-wrap items-center gap-2 mb-2.5">
                    <Badge
                      variant="outline"
                      size="sm"
                      className="bg-transparent text-muted-foreground px-2.5 py-0.5 text-[11px] font-semibold"
                    >
                      {isBrand ? (
                        <Sparkles className="h-3 w-3 shrink-0" />
                      ) : (
                        <Terminal className="h-3 w-3 shrink-0" />
                      )}
                      <span>
                        {isBrand ? t('Brand & Voice') : t('Technical & Workflow')}
                      </span>
                    </Badge>
                    {item.topic && (
                      <span className="font-semibold text-xs text-foreground bg-muted/60 px-2 py-0.5 rounded-md line-clamp-1">
                        {item.topic}
                      </span>
                    )}
                  </div>

                  <p className="text-sm text-foreground/90 whitespace-pre-wrap leading-relaxed break-words">
                    {item.content}
                  </p>
                </div>

                <div className="mt-4 flex items-center justify-between border-t border-border/40 pt-3 text-xs text-muted-foreground">
                  <span className="text-[11px]">
                    {item.updated_at
                      ? new Date(item.updated_at).toLocaleDateString(undefined, {
                          month: 'short',
                          day: 'numeric',
                          year: 'numeric',
                        })
                      : t('Default template')}
                  </span>

                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      onClick={() => handleOpenEdit(item)}
                      aria-label={t('Edit preference')}
                      className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                      title={t('Edit preference')}
                    >
                      <Pencil className="h-4 w-4" />
                    </button>

                    <button
                      type="button"
                      onClick={() => setDeleteConfirmItem(item)}
                      aria-label={t('Lupakan poin ini')}
                      className="inline-flex min-h-11 items-center gap-1.5 rounded-lg px-2.5 text-muted-foreground hover:bg-destructive/10 hover:text-destructive transition-colors text-xs font-medium"
                      title={t('Lupakan poin ini')}
                    >
                      <Trash2 className="h-4 w-4 shrink-0" />
                      <span>{t('Lupakan poin ini')}</span>
                    </button>
                  </div>
                </div>
              </article>
            )
          })}
        </div>
      )}

      {/* ADD PREFERENCE DIALOG */}
      <ActionDialog
        open={addModalOpen}
        title={t('Add Preference')}
        onClose={() => {
          if (!formSaving) setAddModalOpen(false)
        }}
        busy={formSaving}
      >
        <form onSubmit={handleSaveNew} className="space-y-4">
          {renderCategoryPicker()}
          <FormField label={t('Topic (Optional)')}>
            <Input
              value={formTopic}
              onChange={(e) => setFormTopic(e.target.value)}
              placeholder={t('e.g., Tone of Voice, Git Workflow')}
              maxLength={100}
            />
          </FormField>
          <FormField label={t('Preference / Guideline')} required>
            <Textarea
              value={formContent}
              onChange={(e) => setFormContent(e.target.value)}
              placeholder={t('Write a clear rule or preference for your agent to follow.')}
              rows={4}
              maxLength={2000}
              required
            />
          </FormField>
          {formError && (
            <p className="text-xs text-destructive">{formError}</p>
          )}
          <div className="flex justify-end gap-2 pt-2 border-t border-border/40">
            <button
              type="button"
              onClick={() => setAddModalOpen(false)}
              disabled={formSaving}
              className="action-secondary min-h-11 px-4 text-sm"
            >
              {t('Cancel')}
            </button>
            <button
              type="submit"
              disabled={formSaving}
              className="action-primary min-h-11 px-4 text-sm"
            >
              {formSaving ? t('Saving…') : t('Save Preference')}
            </button>
          </div>
        </form>
      </ActionDialog>

      {/* EDIT PREFERENCE DIALOG */}
      <ActionDialog
        open={Boolean(editingItem)}
        title={t('Edit Preference')}
        onClose={() => {
          if (!formSaving) setEditingItem(null)
        }}
        busy={formSaving}
      >
        <form onSubmit={handleSaveEdit} className="space-y-4">
          {renderCategoryPicker()}
          <FormField label={t('Topic (Optional)')}>
            <Input
              value={formTopic}
              onChange={(e) => setFormTopic(e.target.value)}
              placeholder={t('e.g., Tone of Voice, Git Workflow')}
              maxLength={100}
            />
          </FormField>
          <FormField label={t('Preference / Guideline')} required>
            <Textarea
              value={formContent}
              onChange={(e) => setFormContent(e.target.value)}
              rows={4}
              maxLength={2000}
              required
            />
          </FormField>
          {formError && (
            <p className="text-xs text-destructive">{formError}</p>
          )}
          <div className="flex justify-end gap-2 pt-2 border-t border-border/40">
            <button
              type="button"
              onClick={() => setEditingItem(null)}
              disabled={formSaving}
              className="action-secondary min-h-11 px-4 text-sm"
            >
              {t('Cancel')}
            </button>
            <button
              type="submit"
              disabled={formSaving}
              className="action-primary min-h-11 px-4 text-sm"
            >
              {formSaving ? t('Saving…') : t('Save Changes')}
            </button>
          </div>
        </form>
      </ActionDialog>

      {/* DELETE CONFIRMATION DIALOG */}
      <ActionDialog
        open={Boolean(deleteConfirmItem)}
        title={t('Lupakan poin ini?')}
        onClose={() => {
          if (!actionBusy) setDeleteConfirmItem(null)
        }}
        busy={actionBusy}
      >
        <div className="space-y-4 text-sm">
          <p className="text-xs text-muted-foreground leading-relaxed">
            {t('Your agent will stop applying this preference in future conversations and tasks.')}
          </p>

          {deleteConfirmItem && (
            <div className="rounded-lg bg-muted/60 p-3 text-xs space-y-1">
              {deleteConfirmItem.topic && (
                <div className="font-semibold text-foreground">{deleteConfirmItem.topic}</div>
              )}
              <div className="text-muted-foreground line-clamp-3">{deleteConfirmItem.content}</div>
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2 border-t border-border/40">
            <button
              type="button"
              onClick={() => setDeleteConfirmItem(null)}
              disabled={actionBusy}
              className="action-secondary min-h-11 px-4 text-sm"
            >
              {t('Cancel')}
            </button>
            <button
              type="button"
              onClick={handleConfirmDelete}
              disabled={actionBusy}
              className="action-destructive min-h-11 px-4 text-sm inline-flex items-center gap-1.5"
            >
              {actionBusy ? (
                <span>{t('Forgetting…')}</span>
              ) : (
                <>
                  <Trash2 className="h-4 w-4" />
                  <span>{t('Lupakan Poin Ini')}</span>
                </>
              )}
            </button>
          </div>
        </div>
      </ActionDialog>

      {/* RESET ALL CONFIRMATION DIALOG */}
      <ActionDialog
        open={resetModalOpen}
        title={t('Reset Semua Memori Agen?')}
        onClose={() => {
          if (!actionBusy) setResetModalOpen(false)
        }}
        busy={actionBusy}
      >
        <div className="space-y-4 text-sm">
          <div className="flex items-start gap-3 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-amber-800 dark:text-amber-200 text-xs leading-relaxed">
            <AlertTriangle className="h-5 w-5 shrink-0 text-amber-600 dark:text-amber-400 mt-0.5" />
            <div>
              <p className="font-semibold text-foreground">
                {t('Restore default memory templates')}
              </p>
              <p className="mt-1">
                {t(
                  'This will reset your agent preferences back to the standard Cuan templates. Any custom preferences you added will be removed.',
                )}
              </p>
            </div>
          </div>

          <p className="text-xs text-muted-foreground leading-relaxed">
            <Info className="inline h-3.5 w-3.5 mr-1 text-primary" />
            {t(
              'Your projects, chat messages, contacts, and task history are completely safe and will not be affected.',
            )}
          </p>

          <div className="flex justify-end gap-2 pt-2 border-t border-border/40">
            <button
              type="button"
              onClick={() => setResetModalOpen(false)}
              disabled={actionBusy}
              className="action-secondary min-h-11 px-4 text-sm"
            >
              {t('Cancel')}
            </button>
            <button
              type="button"
              onClick={handleConfirmReset}
              disabled={actionBusy}
              className="action-destructive min-h-11 px-4 text-sm inline-flex items-center gap-1.5"
            >
              {actionBusy ? (
                <span>{t('Resetting…')}</span>
              ) : (
                <>
                  <RotateCcw className="h-4 w-4" />
                  <span>{t('Yes, Reset All Memory')}</span>
                </>
              )}
            </button>
          </div>
        </div>
      </ActionDialog>
    </div>
  )
}
