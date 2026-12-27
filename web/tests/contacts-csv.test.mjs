import assert from 'node:assert/strict'
import test from 'node:test'
import { contactsCsvFilename, createContactsCsv, escapeCsvField } from '../src/features/contacts/csvExport.mjs'

test('CSV includes a UTF-8 BOM and escapes RFC 4180 delimiters and line breaks', () => {
  const csv = createContactsCsv(['Nama', 'Catatan'], [['Sari, 测试', 'baris "penting"\nlanjut']])
  assert.equal(csv, '\uFEFFNama,Catatan\r\n"Sari, 测试","baris ""penting""\nlanjut"')
})

test('CSV protects formula-leading values', () => {
  for (const value of ['=1+1', '+SUM(A1)', '-2', '@cmd', '\tformula', '\rformula']) {
    const field = escapeCsvField(value)
    assert.equal(field.startsWith("'") || field.startsWith("\"'"), true, `protect ${JSON.stringify(value)}`)
  }
  assert.equal(escapeCsvField('normal'), 'normal')
})

test('filename uses the local calendar date', () => {
  assert.equal(contactsCsvFilename(new Date(2026, 0, 9, 23, 30)), 'kontak-2026-01-09.csv')
})
