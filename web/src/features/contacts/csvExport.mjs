const FORMULA_PREFIX = /^[=+\-@\t\r]/

export function escapeCsvField(value) {
  const text = String(value ?? '')
  const safe = FORMULA_PREFIX.test(text) ? `'${text}` : text
  return /[",\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}

export function createContactsCsv(headers, rows) {
  return '\uFEFF' + [headers, ...rows]
    .map((row) => row.map(escapeCsvField).join(','))
    .join('\r\n')
}

export function contactsCsvFilename(date = new Date()) {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `kontak-${year}-${month}-${day}.csv`
}
