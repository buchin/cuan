export interface InboxMessageTimestamp {
  created_at: string
  content?: string | null
}

const completionReportPhrases = [
  'Definition of Done',
  'Evaluasi',
  'Work marked completed',
  'Pekerjaan ditandai selesai',
]

// The stopped-launch filter needs to know whether a completion report exists
// later in the room. Precompute the latest matching timestamp once instead of
// rescanning the full conversation for every stopped-launch message.
export function latestInboxCompletionReportAt(
  messages: readonly InboxMessageTimestamp[],
): number | null {
  let latest: number | null = null
  for (const message of messages) {
    const content = message.content || ''
    if (!completionReportPhrases.some((phrase) => content.includes(phrase))) continue
    const timestamp = Date.parse(message.created_at)
    if (Number.isFinite(timestamp) && (latest === null || timestamp > latest)) {
      latest = timestamp
    }
  }
  return latest
}
