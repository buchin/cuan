import { useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { Check, ChevronDown, Eye, EyeOff, Play, Send } from 'lucide-react'
import { Button } from '../../components/ui/button'
import { cn } from '../../lib/utils'
import type { PromptChoices, PromptOption } from '../../api/chat'
import { useLanguage } from '../../context/LanguageContext'
import { Composer, ComposerSendButton } from '../../components/ui/Composer'
import { ComposerInput, resizeComposerInput } from '../../components/ui/ComposerInput'

export interface PromptChoiceChipsProps {
  prompt: PromptChoices
  disabled?: boolean
  submitted?: boolean
  onSelect: (option: PromptOption) => void
  onOther?: () => void
  joined?: boolean
  className?: string
}

function formatDateTimeValue(value: string): string {
  return value.replace('T', ' ').slice(0, 16)
}

function resolveSystemOptionLabel(
  opt: PromptOption,
  optionCount: number,
  t: (key: string) => string,
): string {
  if (opt.id === 'do_all') return t('Do all')
  if (opt.id === 'stop_here') {
    return optionCount === 1 ? t('Mark resolved') : t("That's enough, stop here")
  }
  const title = opt.title?.trim()
  if (title) {
    if (opt.id.startsWith('open_blocked:')) return `${t('Unblock:')} ${title}`.trim()
    if (opt.id.startsWith('start_backlog:')) return `${t('Start:')} ${title}`.trim()
  }
  return opt.label
}

export function PromptChoiceChips({
  prompt,
  disabled = false,
  submitted = false,
  onSelect,
  onOther,
  joined,
  className,
}: PromptChoiceChipsProps) {
  const { t } = useLanguage()
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [expandedId, setExpandedId] = useState<string | null>(null)
  const [otherOpen, setOtherOpen] = useState(false)
  const [otherText, setOtherText] = useState('')
  const [customOptions, setCustomOptions] = useState<PromptOption[]>([])
  const [inputValue, setInputValue] = useState('')
  const [rangeStart, setRangeStart] = useState('')
  const [rangeEnd, setRangeEnd] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [inputError, setInputError] = useState<string | null>(null)
  const otherInput = useRef<HTMLTextAreaElement>(null)

  const options = prompt?.options ?? []
  const typedInput = prompt?.input
  const isMultiSelect = Boolean(prompt?.multiple) && !typedInput && options.length > 0
  const multiSelectableOptions = [
    ...options.filter((opt) => opt.variant !== 'ghost' && opt.id !== 'stop_here'),
    ...customOptions,
  ]
  const multiStopOptions = options.filter((opt) => opt.variant === 'ghost' || opt.id === 'stop_here')
  const defaultCheckedIds = () => {
    if (!isMultiSelect) return []
    const primary = multiSelectableOptions.find((opt) => opt.variant === 'primary')
    if (primary) return [primary.id]
    return multiSelectableOptions.length > 0 ? [multiSelectableOptions[0].id] : []
  }
  const [checkedIds, setCheckedIds] = useState<string[]>(defaultCheckedIds)
  const toggleChecked = (id: string) => {
    if (disabled || submitted || selectedId) return
    setCheckedIds((prev) => (prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id]))
  }
  const submitMultiSelect = () => {
    if (disabled || submitted || selectedId) return
    const chosen = multiSelectableOptions.filter((opt) => checkedIds.includes(opt.id))
    if (chosen.length === 0) return
    const lines = chosen.map((opt) => `- ${resolveSystemOptionLabel(opt, options.length, t)}`)
    handleChoose({
      id: 'batch_select',
      label: `${t('Run selected')}:\n${lines.join('\n')}`,
    })
  }
  const isAccordionOption = (opt: PromptOption) =>
    Boolean(opt.reason?.trim()) && opt.variant !== 'ghost' && opt.id !== 'stop_here'
  const accordionOptions = isMultiSelect ? [] : options.filter(isAccordionOption)
  const chipOptions = isMultiSelect ? [] : options.filter((opt) => !isAccordionOption(opt))
  const recommendedReason =
    !isMultiSelect && accordionOptions.length === 0
      ? options.find((opt) => opt.variant === 'primary' && opt.reason?.trim())?.reason?.trim()
      : undefined
  if (!prompt || (options.length === 0 && !typedInput)) {
    return null
  }

  const handleChoose = (opt: PromptOption) => {
    if (disabled || selectedId) return
    setOtherOpen(false)
    setInputError(null)
    setSelectedId(opt.id)
    onSelect(opt)
  }
  const openOther = () => {
    if (selectedId) return
    // Commit the input before focusing, within the trusted tap event. Deferring
    // focus to an animation frame can leave the iOS software keyboard closed.
    flushSync(() => setOtherOpen(true))
    onOther?.()
    otherInput.current?.focus()
  }
  const sendOther = () => {
    const label = otherText.trim()
    if (!label) return
    if (isMultiSelect) {
      const id = `custom_${customOptions.length + 1}`
      setCustomOptions((prev) => [...prev, { id, label, variant: 'outline' }])
      setCheckedIds((prev) => (prev.includes(id) ? prev : [...prev, id]))
      setOtherText('')
      setOtherOpen(false)
      return
    }
    handleChoose({ id: 'custom', label })
  }

  const submitTypedInput = () => {
    if (!typedInput || disabled || selectedId) return
    if (typedInput.type === 'datetime-range') {
      if (!rangeStart || !rangeEnd) {
        setInputError(t('Choose both start and end date/time.'))
        return
      }
      const startMs = Date.parse(rangeStart)
      const endMs = Date.parse(rangeEnd)
      if (Number.isNaN(startMs) || Number.isNaN(endMs) || endMs <= startMs) {
        setInputError(t('End time must be after start time.'))
        return
      }
      if (typedInput.max_hours && typedInput.max_hours > 0) {
        const diffHours = (endMs - startMs) / (1000 * 60 * 60)
        if (diffHours > typedInput.max_hours) {
          setInputError(`${t('Maximum duration is')} ${typedInput.max_hours} ${t('hours')}.`)
          return
        }
      }
      setInputError(null)
      handleChoose({
        id: 'input_datetime_range',
        label: `${formatDateTimeValue(rangeStart)} s/d ${formatDateTimeValue(rangeEnd)} WIB`,
      })
      return
    }
    const trimmed = inputValue.trim()
    if (!trimmed) return
    setInputError(null)
    handleChoose({ id: `input_${typedInput.type}`, label: trimmed })
  }

  const inputLocked = disabled || selectedId !== null
  const inputClasses =
    'w-full h-10 rounded-lg border border-border/50 bg-background/70 px-3 text-sm text-foreground placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-primary/50 focus:border-primary/50 disabled:opacity-60'

  return (
    <div
      role="group"
      aria-label="Pilihan tanggapan cepat"
      data-testid="prompt-choice-chips"
      className={cn('prompt-choice-container space-y-2.5 bg-transparent border-0 shadow-none', className)}
    >
      {prompt.question && !isMultiSelect && (
        <p className="text-xs font-medium text-muted-foreground/90 pl-0.5 tracking-tight">
          {prompt.question}
        </p>
      )}
      {isMultiSelect && multiSelectableOptions.length > 0 && (
        <div
          className={cn(
            'p-4 space-y-3.5 shadow-2xs',
            joined ? 'rounded-t-none rounded-b-2xl bg-[var(--wa-incoming)]' : 'rounded-2xl bg-card/90',
          )}
          data-testid="prompt-multi-checklist"
        >
          <p className="text-xs font-semibold tracking-tight text-muted-foreground">
            {t('Next priorities')}
          </p>
          <div className="divide-y divide-border/10">
            {multiSelectableOptions.map((opt) => {
              const checked = checkedIds.includes(opt.id)
              const label = resolveSystemOptionLabel(opt, options.length, t)
              const reason = opt.reason?.trim()
              return (
                <button
                  key={opt.id}
                  type="button"
                  role="checkbox"
                  aria-checked={checked}
                  disabled={disabled || submitted || selectedId !== null}
                  onClick={() => toggleChecked(opt.id)}
                  className="w-[calc(100%+2rem)] -mx-4 px-4 flex items-start gap-3 py-2.5 text-left transition-colors cursor-pointer disabled:opacity-60 hover:bg-foreground/[0.03] focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      'mt-0.5 flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-[5px] border transition-colors',
                      checked
                        ? 'border-primary bg-primary text-primary-foreground'
                        : 'border-muted-foreground/35 bg-transparent',
                    )}
                  >
                    {checked && <Check className="h-3 w-3" strokeWidth={2.75} />}
                  </span>
                  <span className="min-w-0 flex-1 space-y-0.5">
                    <span className={cn('block text-[14.5px] leading-snug text-foreground', opt.variant === 'primary' || checked ? 'font-medium' : 'font-normal')}>
                      {label}
                    </span>
                    {reason && (
                      <span className="block text-[13px] leading-relaxed text-muted-foreground">
                        {reason}
                      </span>
                    )}
                  </span>
                </button>
              )
            })}
          </div>
          <div className="flex flex-wrap items-center justify-end gap-2.5 pt-0.5">
            {submitted ? (
              <span
                data-testid="prompt-multi-submitted"
                className="inline-flex items-center gap-1.5 rounded-full bg-muted/40 px-3 py-1.5 text-xs font-medium text-muted-foreground"
              >
                <Check className="h-3 w-3" aria-hidden="true" />
                {t('Sent')}
              </span>
            ) : (
              <>
                {prompt.allow_other && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={selectedId !== null}
                    onClick={openOther}
                    aria-expanded={otherOpen}
                    aria-pressed={otherOpen || selectedId === 'custom'}
                    data-testid="prompt-choice-other"
                    className={cn(
                      'rounded-full border-border/40 bg-muted/50 px-4 text-xs font-medium text-foreground/85 hover:bg-muted hover:text-foreground shadow-none',
                      (otherOpen || selectedId === 'custom') && 'border-primary/60 bg-primary/10 text-primary font-semibold',
                    )}
                  >
                    {selectedId === 'custom' && <span aria-hidden className="mr-1.5">✓</span>}
                    {t('Others')}
                  </Button>
                )}
                <Button
                  type="button"
                  size="sm"
                  disabled={disabled || selectedId !== null || checkedIds.length === 0}
                  onClick={submitMultiSelect}
                  data-testid="prompt-multi-submit"
                  className="gap-1.5 rounded-full px-4"
                >
                  <Play className="h-3.5 w-3.5" aria-hidden="true" />
                  {checkedIds.length > 0 ? `${t('Run selected')} (${checkedIds.length})` : t('Run selected')}
                </Button>
              </>
            )}
            {multiStopOptions.map((opt) => (
              <Button
                key={opt.id}
                type="button"
                variant="outline"
                size="sm"
                disabled={disabled || selectedId !== null}
                onClick={() => handleChoose(opt)}
                className="rounded-full border-border/40 bg-muted/40 px-3.5 text-foreground/85 hover:bg-muted hover:text-foreground"
              >
                {resolveSystemOptionLabel(opt, options.length, t)}
              </Button>
            ))}
          </div>
        </div>
      )}
      {recommendedReason && (
        <p
          data-testid="prompt-choice-reason"
          className="text-xs text-muted-foreground/85 pl-0.5 leading-relaxed"
        >
          {recommendedReason}
        </p>
      )}

      {accordionOptions.length > 0 && (
        <div
          data-testid="prompt-choice-accordion"
          className="divide-y divide-border/25 border-t border-b border-border/25"
        >
          {accordionOptions.map((opt) => {
            const isSelected = selectedId === opt.id
            const isExpanded = expandedId === opt.id || isSelected
            const isPrimary = opt.variant === 'primary' || (!opt.variant && opt === options[0])
            const label = resolveSystemOptionLabel(opt, options.length, t)
            return (
              <div key={opt.id} className="py-1">
                <button
                  type="button"
                  aria-expanded={isExpanded}
                  disabled={disabled || (selectedId !== null && !isSelected)}
                  onClick={() => setExpandedId(isExpanded && !isSelected ? null : opt.id)}
                  data-testid={`prompt-choice-toggle-${opt.id}`}
                  className={cn(
                    'flex w-full items-start justify-between gap-3 py-2 text-left text-xs leading-snug transition-colors',
                    isPrimary ? 'font-medium text-foreground' : 'font-normal text-foreground/90',
                    'hover:text-foreground cursor-pointer disabled:opacity-60 disabled:cursor-not-allowed',
                  )}
                >
                  <span className="min-w-0 flex-1 whitespace-normal break-words">
                    {isSelected && <span className="mr-1.5 text-primary">✓</span>}
                    {label}
                  </span>
                  <ChevronDown
                    aria-hidden
                    className={cn(
                      'mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150',
                      isExpanded && 'rotate-180',
                    )}
                  />
                </button>
                {isExpanded && (
                  <div className="space-y-2.5 pb-2.5 pl-0.5 pr-1">
                    <p className="text-xs leading-relaxed text-muted-foreground whitespace-normal break-words">
                      {opt.reason}
                    </p>
                    <div>
                      <Button
                        type="button"
                        size="sm"
                        variant={isPrimary ? 'outline' : 'outline'}
                        disabled={disabled || (selectedId !== null && !isSelected)}
                        onClick={() => handleChoose(opt)}
                        data-testid={`prompt-choice-${opt.id}`}
                        data-primary-action={isSelected || (!otherOpen && !selectedId && isPrimary) ? true : undefined}
                        aria-pressed={isSelected}
                        className={cn(
                          'prompt-choice-option h-9 rounded-full px-4 text-xs font-medium shadow-none cursor-pointer',
                          isPrimary
                            ? 'bg-primary text-primary-foreground border-primary hover:bg-primary/90'
                            : 'bg-muted/50 hover:bg-muted border-border/50 text-foreground/90',
                          isSelected && 'border-primary/60 bg-primary/15 text-primary font-semibold',
                        )}
                      >
                        {isSelected ? (
                          <span className="mr-1.5 text-xs">✓</span>
                        ) : (
                          <Play aria-hidden className="mr-1.5 h-3 w-3" />
                        )}
                        {t('Run now')}
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      {(chipOptions.length > 0 || prompt.allow_other) && (
        <div className="flex flex-wrap items-center gap-2">
          {chipOptions.map((opt) => {
            const isSelected = selectedId === opt.id
            const isGhost = opt.variant === 'ghost'
            const isPrimary = opt.variant === 'primary' || (!opt.variant && opt === options[0])

            return (
              <Button
                key={opt.id}
                type="button"
                size="sm"
                variant={isGhost ? 'ghost' : 'outline'}
                disabled={disabled || (selectedId !== null && !isSelected)}
                onClick={() => handleChoose(opt)}
                data-testid={`prompt-choice-${opt.id}`}
                data-primary-action={isSelected || (!otherOpen && !selectedId && isPrimary) ? true : undefined}
                aria-pressed={isSelected}
                className={cn(
                  'prompt-choice-option h-auto min-h-11 py-2 rounded-full text-xs max-w-full text-left whitespace-normal break-words leading-snug cursor-pointer transition-all duration-150 shadow-none',
                  isGhost
                    ? 'px-3.5 border border-border/40 bg-muted/40 hover:bg-muted text-foreground/85 hover:text-foreground font-medium'
                    : isPrimary
                      ? 'px-3.5 bg-primary/12 hover:bg-primary/18 border-primary/40 hover:border-primary/65 text-foreground font-medium'
                      : 'px-3.5 bg-muted/10 hover:bg-muted/25 border-border/40 hover:border-border/70 text-foreground/85 hover:text-foreground font-normal',
                  isSelected && 'border-primary/60 bg-primary/15 text-primary font-semibold',
                  disabled && 'opacity-60 cursor-not-allowed pointer-events-none',
                )}
              >
                {isSelected && <span className="mr-1.5 text-xs">✓</span>}
                <span>{resolveSystemOptionLabel(opt, options.length, t)}</span>
              </Button>
            )
          })}
          {!isMultiSelect && prompt.allow_other && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={selectedId !== null}
              onClick={openOther}
              aria-expanded={otherOpen}
              aria-pressed={otherOpen || selectedId === 'custom'}
              data-primary-action={otherOpen || selectedId === 'custom' ? true : undefined}
              data-testid="prompt-choice-other"
              className={cn(
                'prompt-choice-option h-auto min-h-10 rounded-full px-4 py-2 text-xs font-medium max-w-full text-left whitespace-normal break-words leading-snug cursor-pointer transition-all duration-150 shadow-none',
                'bg-muted/50 hover:bg-muted border-border/40 hover:border-border/70 text-foreground/85 hover:text-foreground',
                (otherOpen || selectedId === 'custom') && 'border-primary/60 bg-primary/10 text-primary font-semibold',
              )}
            >
              {selectedId === 'custom' && <span aria-hidden className="mr-1.5">✓</span>}
              {t('Others')}
            </Button>
          )}
        </div>
      )}

      {typedInput && (
        <form
          data-testid={`prompt-input-form-${typedInput.type}`}
          className="space-y-2 pt-0.5"
          onSubmit={(event) => {
            event.preventDefault()
            submitTypedInput()
          }}
        >
          {typedInput.type === 'datetime-range' ? (
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="block text-[11px] font-medium text-muted-foreground">
                  {typedInput.start_label || t('Start')}
                </span>
                <input
                  type="datetime-local"
                  data-testid="prompt-input-range-start"
                  value={rangeStart}
                  min={typedInput.min}
                  max={typedInput.max}
                  disabled={inputLocked}
                  onChange={(e) => {
                    setRangeStart(e.target.value)
                    setInputError(null)
                  }}
                  className={inputClasses}
                />
              </label>
              <label className="space-y-1">
                <span className="block text-[11px] font-medium text-muted-foreground">
                  {typedInput.end_label || t('End')}
                </span>
                <input
                  type="datetime-local"
                  data-testid="prompt-input-range-end"
                  value={rangeEnd}
                  min={rangeStart || typedInput.min}
                  max={typedInput.max}
                  disabled={inputLocked}
                  onChange={(e) => {
                    setRangeEnd(e.target.value)
                    setInputError(null)
                  }}
                  className={inputClasses}
                />
              </label>
            </div>
          ) : (
            <label className="block space-y-1">
              {typedInput.label && (
                <span className="block text-[11px] font-medium text-muted-foreground">
                  {typedInput.label}
                </span>
              )}
              <div className="relative flex items-center">
                <input
                  type={typedInput.type === 'password' && showPassword ? 'text' : typedInput.type}
                  data-testid="prompt-input-field"
                  value={inputValue}
                  placeholder={typedInput.placeholder}
                  min={typedInput.min}
                  max={typedInput.max}
                  step={typedInput.step}
                  autoComplete={typedInput.type === 'password' ? 'new-password' : 'off'}
                  disabled={inputLocked}
                  onChange={(e) => {
                    setInputValue(e.target.value)
                    setInputError(null)
                  }}
                  className={cn(inputClasses, typedInput.type === 'password' && 'pr-10')}
                />
                {typedInput.type === 'password' && (
                  <button
                    type="button"
                    aria-label={showPassword ? t('Hide password') : t('Show password')}
                    onClick={() => setShowPassword((prev) => !prev)}
                    className="absolute right-2 p-1.5 text-muted-foreground hover:text-foreground transition-colors"
                  >
                    {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                )}
              </div>
            </label>
          )}
          {inputError && (
            <p role="alert" className="text-xs text-destructive pl-0.5">
              {inputError}
            </p>
          )}
          <div className="flex items-center justify-end">
            <Button
              type="submit"
              size="sm"
              data-testid="prompt-input-submit"
              disabled={
                inputLocked ||
                (typedInput.type === 'datetime-range' ? !rangeStart || !rangeEnd : !inputValue.trim())
              }
              className="h-9 px-4 text-xs font-medium rounded-full shadow-none"
            >
              <Send aria-hidden className="mr-1.5 h-3.5 w-3.5" />
              {typedInput.submit_label || t('Send')}
            </Button>
          </div>
        </form>
      )}

      {otherOpen && (
        <form
          onSubmit={(event) => {
            event.preventDefault()
            sendOther()
          }}
        >
          <Composer className="mt-2 bg-transparent border border-border/40 shadow-none">
            <ComposerInput
              ref={otherInput}
              data-choice-other-input
              rows={1}
              aria-label={t('Your answer')}
              placeholder={t('Type another option…')}
              value={otherText}
              onChange={(event) => {
                setOtherText(event.target.value)
                resizeComposerInput(event.target)
              }}
              onKeyDown={(event) => {
                if (event.key === 'Escape') {
                  event.preventDefault()
                  setOtherOpen(false)
                }
                if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
                  event.preventDefault()
                  sendOther()
                }
              }}
            />
            <ComposerSendButton
              type="submit"
              data-testid="prompt-choice-other-send"
              aria-label={t('Send answer')}
              disabled={disabled || !otherText.trim()}
            >
              <Send aria-hidden className="h-4 w-4" />
            </ComposerSendButton>
          </Composer>
        </form>
      )}
    </div>
  )
}
