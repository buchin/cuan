import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import ts from 'typescript'
const source=fs.readFileSync(new URL('../src/features/inbox/task-launch-text.ts',import.meta.url),'utf8')
const {withoutTaskLaunchAcknowledgement:clean, withoutDuplicateTaskSummary}=await import('data:text/javascript;base64,'+Buffer.from(ts.transpileModule(source,{compilerOptions:{module:ts.ModuleKind.ESNext}}).outputText).toString('base64'))
const envSource=fs.readFileSync(new URL('../src/features/inbox/task-envelope.ts',import.meta.url),'utf8')
const {sanitizeJargon, parseTaskReviewEnvelope}=await import('data:text/javascript;base64,'+Buffer.from(ts.transpileModule(envSource,{compilerOptions:{module:ts.ModuleKind.ESNext}}).outputText).toString('base64'))
test('remove generated queued/started paragraphs while preserving the actual update',()=>{
 for(const state of ['queued','started'])for(const quote of ['’',"'"]){
  const ack=`Work ${state}. I${quote}ll report progress and the result here.`
  assert.equal(clean(ack,true),'')
  assert.equal(clean('Saya lanjutkan pemeriksaannya.\n\n'+ack,true),'Saya lanjutkan pemeriksaannya.')
  assert.equal(clean(ack,false),ack)
  assert.equal(clean(ack,true,true),ack)
 }
})
test('keep admission failures, capacity explanations and ordinary quoted text',()=>{
 for(const text of ['The work is saved, but could not start. GitHub access is unavailable.','Waiting for available AI capacity.','Explain "Work queued. I’ll report progress and the result here." please.'])assert.equal(clean(text,true),text)
})
test('deduplicate completion summary when task card is present while preserving approval proposals',()=>{
 const body='Pekerjaan **Audit Tool cuan-inspect** telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\nAudit selesai.'
 assert.equal(withoutDuplicateTaskSummary(body,true),'Pekerjaan **Audit Tool cuan-inspect** telah selesai dan diverifikasi.')
 const proposal='Pekerjaan **Audit Tool** telah selesai dan diverifikasi.\n\n```cuan-approval\n{"title":"Fix"}\n```'
 assert.equal(withoutDuplicateTaskSummary(proposal,true),proposal)
})
test('strip 40-char commit hashes and file lists from chat/card summary while keeping evidence intact',()=>{
 const summary='Audit read-only selesai pada commit 655455ff7f27121509b82572007486b04f773391 untuk 4 tool baca cuan-inspect. File yang diperiksa: internal/diagnostics/mcp.go, migrations/000044_chat_and_task_query_indexes.up.sql.'
 const completeNote='Audit di commit 655455ff7f27121509b82572007486b04f773391 (git status bersih). File yang diperiksa: internal/diagnostics/mcp.go.'
 const parsed=parseTaskReviewEnvelope({id:'t1',title:'Audit',status:'done',summary,complete_note:completeNote})
 assert.equal(parsed.summary,'Audit read-only selesai untuk 4 tool baca cuan-inspect.')
 assert.ok(!parsed.summary.includes('655455ff7f27121509b82572007486b04f773391'))
 assert.ok(!parsed.summary.includes('internal/diagnostics/mcp.go'))
 assert.equal(parsed.evidence,completeNote)
 assert.equal(sanitizeJargon('Selesai (commit 655455ff7f27121509b82572007486b04f773391).'),'Selesai.')
})
