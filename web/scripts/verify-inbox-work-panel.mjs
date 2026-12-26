// Real React components with isolated API fixtures. Never customer/live evidence.
import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import {createRequire} from 'node:module'
import {createHash} from 'node:crypto'
import {createServer} from 'vite'
import {createCaptureFilter, ensureOutputDir, equivalentCssColor} from './fixtures/inbox-harness.mjs'
import {createContactsFixture} from './fixtures/inbox-contacts-data.mjs'
import {createMediaFixture} from './fixtures/inbox-media-data.mjs'
const require=createRequire(import.meta.url)
const {chromium}=require(process.env.CUAN_BROWSER_MODULE||path.join(os.homedir(),'.local/lib/node_modules/playwright'))
const output=await ensureOutputDir(process.argv[2])
// A present-but-empty wanted list means "capture nothing" (e.g. a
// diagrams-only verify-ui run); only an unset variable captures everything.
// Screenshot writes are gated here, never the assertions above each capture.
const shouldCapture=createCaptureFilter()
const devnullPreviewPng=await fs.readFile(path.resolve('screenshots/s70-desktop-inbox-mail.png'))
const now='2026-11-06T05:00:00Z',room='work-fixture'
const resolveApprovalRoomIDs=['097fe49e-0321-49eb-837e-8a6251b65ab0','77cc9052-c513-4895-8230-25bde00607ae']
const resolutionTaskID="msg_05e4e111-2ef1-4cec-afec-27aba9482746"
const resolutionTaskNote="Periksa arsip yang sudah tercatat dan tuntaskan task terkait jika buktinya lengkap. Status percakapan tidak diubah."
const resolveApprovalRequestID='9d31b95b-a183-42bf-ab4e-abbc9974a7cb'
const {contact, extraContacts, contactsList}=createContactsFixture(room, now)
const agents=[{id:'agent_cuan',name:'@cuan',status:'active',enabled:true,harness:'agy',provider:'agy',supports_vision:true}]
const {mediaFixtureItems, mediaFixtureList}=createMediaFixture(now)
// Completed reply paired to the chat-1 bubble through reply_id: its
// brain_answered step must render inside that bubble's footer, left of the
// time, and nowhere else (never on the outgoing source message).
const answeredByFixtureRequest={request_id:'req-answered-footer',message_id:'source-answered-footer',reply_id:'chat-1',agent_id:'agent_cuan',state:'completed',created_at:now,started_at:now,finished_at:now,steps:[{seq:1,kind:'accepted',text:'Pesan diterima.',at:now},{seq:2,kind:'brain_answered',text:'Codex · gpt-6.2-sol · medium',at:now},{seq:3,kind:'finished',text:'Balasan siap.',at:now}]}
const attempt={id:'attempt',task_id:'work',status:'running',agent_name:'agent_cuan',runner_id:'runner',attempt_number:2,created_at:now,started_at:now}
const baseTask={id:'work',title:'Perbaiki tampilan website pelanggan dan periksa hasilnya pada desktop maupun ponsel sebelum menyatakan pekerjaan selesai',status:'doing',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,source_message_id:'source',repo_url:'https://github.com/example/site',created_at:now,updated_at:new Date(Date.parse(now)+1000).toISOString(),latest_attempt:attempt,latest_progress:'Memeriksa tampilan mobile setelah perbaikan.',instructions:'Perbaiki tampilan pada desktop dan mobile. Verifikasi hasil sebenarnya.',summary:'Laporan sebelumnya belum diterima.',dod_checklist:[{text:'Tampilan stabil pada mobile dan desktop',completed:false}]}
const earlierTasks=[
  {id:'task-1',title:'Diagnosa Operasional Kendala Login Magic Link Nerd di Server Baru',status:'done',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-40000).toISOString(),updated_at:new Date(Date.parse(now)+500).toISOString()},
  {id:'task-2',title:'Remediasi dan Perbaikan Pengiriman Magic Link Login Nerd di Server Baru',status:'done',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-30000).toISOString(),updated_at:now},
  {id:'task-3',title:'Sinkronisasi dan Deploy Release HEAD ke Production VPS',status:'done',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-20000).toISOString(),updated_at:now,complete_note:'Ringkasan rilis:\n\n- Sinkronisasi branch utama dan verifikasi build aset produksi selesai.\n- Migrasi skema database berjalan tanpa downtime.\n- Health check endpoint `/healthz` mengembalikan status 200 OK.'},
  {id:'task-4',title:'Validasi Status dan Respons Server Baru Pasca Migrasi',status:'done',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-10000).toISOString(),updated_at:now,complete_note:'Pemeriksaan pasca migrasi:\n\n- Verifikasi DNS, sertifikat TLS, dan reverse proxy Nginx.\n- Pengujian login magic link, pengiriman email SMTP, dan antrean background worker.\n- Pemantauan metrik CPU, memori, serta log aplikasi selama 15 menit tanpa error.'},
  {id:'task-review',title:'Optimasi & Pembersihan Ruang Penyimpanan',status:'review',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-5000).toISOString(),updated_at:now,latest_progress:'Menunggu pemeriksaan',summary:'Identified disk usage bottlenecks (89% used, 9.0 GiB free)...'},
  {id:'task-attention',title:'Investigasi dan perbaiki pemutaran video dracin',status:'blocked',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,latest_attempt:{id:'attempt-attention',task_id:'task-attention',status:'failed',created_at:new Date(Date.parse(now)-4000).toISOString()},created_at:new Date(Date.parse(now)-4000).toISOString(),updated_at:now,summary:'Pemutaran video langsung terhalang karena layanan API upstream mengembalikan error 502.'},
  {
    id:'task-done-live',
    title:'Investigasi & Perbaiki Pembacaan Lampiran Gambar di Chat',
    status:'done',
    priority:'normal',
    project_id:'project',
    project_name:'Website',
    source_room_id:room,
    commit_sha:'9c4d3f7466565284dbfa786e6a8c46ac93cab45c',
    summary:'Pembacaan lampiran gambar di chat (termasuk jalur coba lagi) sudah diperbaiki dan diverifikasi.',
    complete_note:'Independent verification of commit 9c4d3f7466565284dbfa786e6a8c46ac93cab45c (read-only attempt): ran targeted Go tests which passed in 2.716s (saved in session:targeted_verification_tests.txt). Remaining gap: changes are committed locally at 9c4d3f7466565284dbfa786e6a8c46ac93cab45c and not yet pushed/merged to branch dev.\n\n🚀 Perubahan telah diverifikasi aktif pada rilis live (9c4d3f74).',
    created_at:new Date(Date.parse(now)-2500).toISOString(),
    completed_at:now,
    updated_at:now,
  },
]
const allTasks=[...earlierTasks,baseTask]
const activities=Array.from({length:30},(_,index)=>({id:'progress-'+index,task_id:'work',attempt_id:'attempt',activity_type:'agent_report',new_status:'progress',author:'agent_cuan',message:['Memeriksa sumber masalah.','Meninjau perubahan yang tersimpan.','Menguji tampilan pada browser.','Membandingkan hasil dengan permintaan awal.'][index%4],created_at:new Date(Date.parse(now)+index*1000).toISOString()}))
activities.push({id:'long-review',task_id:'work',attempt_id:'attempt',activity_type:'coordinator_review_assessment',author:'coordinator',message:JSON.stringify({assessment:{decision:'revise',finding:('Pemeriksaan hasil perlu membandingkan perilaku aplikasi dengan permintaan awal dan bukti yang tersimpan. ').repeat(12)+'Akhir laporan asli.'}}),created_at:new Date(Date.parse(now)+31000).toISOString()})
activities.push({id:'provider-note',task_id:'work',activity_type:'comment',author:'runner',message:'Provider preflight selected allowed backup account',created_at:now})
const fixtureTask={...baseTask,attempts:[attempt],activities}
const message=(id,text,extra={})=>({id,uuid:String(id),room_id:room,sender_type:'operator',author_type:'agent',author_id:'agent_cuan',author_name:'Cuan',message:text,content:text,is_internal:true,created_at:now,...extra})
const messages=[message('source','Tolong perbaiki tampilan website.',{author_type:'user',author_id:'operator_user'}),...Array.from({length:12},(_,i)=>message('chat-'+i,'Pembahasan kebutuhan yang tetap tersedia di percakapan.')),
 message('choices','Pilih langkah yang paling sesuai.',{prompt_choices:{question:'Bagaimana kita lanjutkan?',options:[{id:'continue',label:'Lanjutkan pemeriksaan'},{id:'adjust',label:'Sesuaikan kebutuhan'}],allow_other:true}}),
 message('choices-datetime-range','Atur jadwal promo DP 72 jam langsung di bawah.',{prompt_choices:{question:'Kapan promo DP mulai dan berakhir? Maksimal 72 jam.',options:[{id:'now_72h',label:'Mulai sekarang, 72 jam',variant:'primary'}],input:{type:'datetime-range',start_label:'Mulai (WIB)',end_label:'Selesai (WIB)',max_hours:72,submit_label:'Simpan jadwal'}}}),
 message('choices-password','Masukkan password sementara untuk melanjutkan.',{prompt_choices:{question:'Masukkan password sementara',input:{type:'password',label:'Password sementara',placeholder:'Minimal 8 karakter',submit_label:'Kirim password'}}}),
 message('secret-prompt','Untuk menyambungkan ulang Tebar MCP (`https://api.tebar.app/mcp`), silakan masukkan API key Anda di bawah ini.',{
   author_type:'agent',
   is_internal:true,
   secret_input:{
     label:'API Key Tebar MCP',
     placeholder:'Masukkan API key atau Bearer token…',
     submit_label:'Kirim',
     target:'mcp_connect',
     params:{url:'https://api.tebar.app/mcp',name:'Tebar MCP'},
     submitted:false,
   },
 }),
 message('mcp-input-prompt','Provider memerlukan pilihan format dan alamat tujuan.',{
   mcp_input:{tool_name:'example__publish',submitted:false,input_requests:{
     confirm:{method:'elicitation/create',params:{mode:'form',message:'Lengkapi informasi publikasi.',requestedSchema:{type:'object',properties:{format:{type:'string',title:'Format',enum:['Markdown','HTML']},destination:{type:'string',title:'Alamat tujuan',description:'Contoh: halaman utama'}},required:['format','destination']}}},
   }},
 }),
 message('mcp-url-input-prompt','Provider memerlukan otorisasi browser.',{
   mcp_input:{tool_name:'example__connect',submitted:false,input_requests:{
     authorize:{method:'elicitation/create',params:{mode:'url',message:'Sambungkan akun provider untuk melanjutkan.',target_host:'login.provider.example'}},
   }},
 }),
 message('reply-out','Sudut bubble chat diperbarui dengan lengkungan yang halus.',{sender_type:'operator',author_type:'operator',author_id:'operator_user',author_name:'You',is_internal:false}),
 message('reply-code-block','Contoh konfigurasi panjang:\n\n```bash\ncurl -H "Authorization: Bearer example-token-1234567890" "https://api.example.test/v1/projects/alpha/deployments?include=logs,artifacts,metrics&limit=100"\n```'),
 message('reply-wide-table','Ringkasan kolom lebar:\n\n| Layanan | Wilayah | Status | Latensi P95 | Pembaruan Terakhir | Catatan Operasional |\n| --- | --- | --- | --- | --- | --- |\n| Gateway API | Jakarta-1 | Aktif | 42 ms | 2026-11-06 05:00 | Stabil tanpa error |'),
 message('old','The task launch is already being handled. Check the existing task run before trying again.',{work_update:{task_id:'work',kind:'progress'}}),
 message('room-ref','Berikut ruang chat agen terkait: [Penyederhanaan Timeline Task Chat](/inbox/c-agent) untuk konteks tambahan.'),
  message('reply-draft','Instalasi tahap 3 belum terverifikasi. [View work](/tasks/work)',{reply_draft:'Halo, boleh kirim versi paket yang dipakai dan pesan error yang muncul di tahap 3? Mohon hapus kata sandi atau token dari pesan error sebelum mengirimnya.',is_internal:true}),
 message('files','Files from this work session',{work_update:{task_id:'work',attempt_id:'attempt',kind:'files'},attachments:[{id:'file',name:'report.txt',type:'text/plain',size:10,url:'/api/v1/chat/attachments/file'}]}),
 message('gallery-4-images','Tangkapan layar hasil pengujian UI:',{
   author_type:'agent',
   is_internal:false,
   attachments:[
     {id:'img-1',name:'preview-1.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/img-1'},
     {id:'img-2',name:'preview-2.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/img-2'},
     {id:'img-3',name:'preview-3.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/img-3'},
     {id:'img-4',name:'preview-4.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/img-4'},
   ]
 }),
 message('gallery-mixed','Berikut hasil desain dan dokumen spesifikasi:',{
   author_type:'agent',
   is_internal:false,
   attachments:[
     {id:'img-a',name:'desain-desktop.png',type:'image/png',size:15000,url:'/api/v1/chat/attachments/img-a'},
     {id:'img-b',name:'desain-mobile.png',type:'image/png',size:18000,url:'/api/v1/chat/attachments/img-b'},
     {id:'doc-1',name:'spesifikasi.pdf',type:'application/pdf',size:45000,url:'/api/v1/chat/attachments/doc-1'},
   ]
 }),
 // Mixed raster + SVG gallery whose third item fails to load: navigation
 // must pass through the SVG and stay usable on (and out of) the error item.
 message('gallery-mixed-svg','Galeri campuran raster, vektor, dan gambar yang gagal dimuat:',{
   author_type:'agent',
   is_internal:false,
   attachments:[
     {id:'mix-1',name:'mix-1.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/mix-1'},
     {id:'mix-art',name:'mix-art.svg',type:'image/svg+xml',size:1200,url:'/api/v1/chat/attachments/mix-art'},
     {id:'mix-broken',name:'mix-broken.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/mix-broken'},
     {id:'mix-4',name:'mix-4.png',type:'image/png',size:24000,url:'/api/v1/chat/attachments/mix-4'},
   ]
 }),
 message('proposal-pending','Siap, ane susun proposal untuk Riwayat & Log Pengiriman (Phase 3).\n\nDi fase ini, setiap sesi broadcast yang dikirim akan otomatis tercatat di menu Kontak—lengkap dengan waktu pengiriman, subjek pesan, jumlah penerima sukses, dan rincian error jika ada email yang gagal terkirim. Tampilannya dirancang minimalis dan rapi mengikuti standar Things 3 / Bear Notes agar mudah dipantau tanpa menambah beban visual.\n\nDetail rencana dan kriteria tuntasnya sudah ane cantumkan pada kartu persetujuan berikut. Silakan dikonfirmasi jika cakupannya sudah sesuai.',{
   author_type:'agent',
   is_internal:true,
   approval_plan:{
     title:'Phase 3: Riwayat & Log Pengiriman Broadcast Email CRM',
     description:'Problem Statement:\nSetelah Phase 1 (resolver audiens & preview) dan Phase 2 (draf pesan, batch sender, idempotency, dan RFC 8058) selesai terverifikasi, sistem belum memiliki pencatatan riwayat broadcast. Operator membutuhkan visibilitas riwayat pengiriman lampau beserta detail status keberhasilan, log kegagalan, dan metadata pengiriman untuk audit serta transparansi operasional.',
     project_name:'cuan'
   },
   approval_request_id:'plan-approve-1',
   plan_defer_request_id:'plan-defer-1',
   approval_accepted:false
 }),
 message('proposal-accepted','Berikut proposal rencana yang telah disetujui:',{
   author_type:'agent',
   is_internal:true,
   approval_plan:{
     title:'Penyelarasan Desain Kartu Approval Chat: Eliminasi Nested Box Cards',
     description:'Merapikan struktur visual komponen kartu proposal/approval di linimasa percakapan agar menyatu secara seamless dengan bubble pesan chat tanpa efek kotak dalam kotak.',
     project_name:'cuan'
   },
   approval_request_id:'plan-approve-2',
   plan_defer_request_id:'plan-defer-2',
   approval_accepted:true
 }),
 message('proposal-stale-done','Rilis hasil yang diperiksa belum tuntas. [View work](/tasks/task-1)',{
   author_type:'agent',
   is_internal:true,
   approval_plan:{
     title:'Lanjutkan pemeriksaan',
     description:'Lengkapi pemeriksaan agar hasil pekerjaan bisa dipastikan.',
     project_name:'Website',
     continuation:{task_id:'task-1',attempt_id:'attempt-old'}
   },
   approval_request_id:'plan-approve-stale-done',
   approval_accepted:false
 }),
 message('proposal-expired','Hasil pekerjaan sebelumnya memerlukan konfirmasi kelanjutan:',{
   author_type:'agent',
   is_internal:true,
   approval_plan:{
     title:'Lanjutkan pemeriksaan berkala',
     description:'Lengkapi pemeriksaan agar hasil pekerjaan bisa dipastikan.',
     project_name:'Website'
   },
   approval_request_id:'plan-approve-expired',
   approval_accepted:false
 }),
 message('devnull-proposal','Berikut preview postingan **Daily Ship Log** untuk **dev-null.sh** beserta gambar lampirannya:',{
   author_type:'agent',
   is_internal:true,
   attachments:[
     {id:'devnull-img',name:'s70-desktop-inbox-mail.png',type:'image/png',size:devnullPreviewPng.length,url:'/api/v1/chat/attachments/devnull-img'}
   ],
   approval_title:'Posting Daily Ship Log ke dev-null.sh',
   approval_plan:{
     title:'Posting Daily Ship Log ke dev-null.sh',
     description:'Shipped Cuan (24h, 47 commits): Merapikan navigasi, mempercepat deploy, dan memperkuat pemulihan otomatis agen.\n\nIkuti progres build-nya atau dukung Cuan menuju open-source v1.0: https://cuan.work | https://github.com/buchin/cuan',
     project_name:'cuan',
     execution_category:'ops',
     approve_label:'Setuju & Posting',
     action_note:'Menyetujui akan langsung memposting draft di atas ke dev-null.sh.',
     required_stages:[]
   },
   approval_request_id:'plan-approve-devnull',
   plan_defer_request_id:'plan-defer-devnull',
   approval_accepted:false
 }),
 message('completion-deliverables','Pekerjaan **Publish Post Update Cuan x Tebar ke 5 Akun & Catat URL** telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\nSeluruh post pembaruan telah terbit dan diverifikasi pada kelima akun target:\n\n- **Threads (`@buchin.co`)**: https://www.threads.com/@buchin.co/post/Dgohg6AGlXC\n- **LinkedIn (`Mohammad Masbuchin`)**: https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/\n- **Instagram (`@buchin.co`)**: https://www.instagram.com/p/DgohhJHGjAZ/\n- **Facebook (`@waini.cx`)**: https://www.facebook.com/1781673193962518/posts/1789046699891834\n- **TikTok (`@curhat.co`)**: https://www.tiktok.com/@curhat.co/video/7716407404111400213\n\n```cuan-details\n{"checks":["tebar__get_post verified 5/5 URLs","tebar__list_posts confirmed post_id"],"note":"Post ID 01c0b43c-8f96-4967-b42c-8c6520597fa1 beserta media d27a541c-b496-4b65-8138-472409f48b71 terverifikasi."}\n```'),
 message('completion-details','Pekerjaan **Audit Optimasi & Paginasi Tool cuan-inspect** telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\nAudit read-only selesai: temuan utama dan rekomendasi perbaikan sudah tersusun rapi.\n\n```cuan-details\n{"commit":"655455ff7f27121509b82572007486b04f773391","checks":["go test ./internal/diagnostics/... (exit 0)","npm run typecheck (exit 0)"],"files":["internal/diagnostics/mcp.go | 12 +-","internal/diagnostics/mcp_platform.go | 8 +-","migrations/000044_chat_and_task_query_indexes.up.sql | 1 +"],"note":"Audit read-only dilakukan langsung pada kode sumber di commit 655455ff7f27121509b82572007486b04f773391 tanpa mengubah file repositori (git status bersih). Laporan lengkap dilampirkan sebagai cuan-inspect-report.md."}\n```'),
 // Historical archive headings (bounded fallback in parseTaskReportMessage,
 // mirrored by internal/task.ReportFormOf): workers already published these
 // reports under Rekap/Ringkasan titles; they must still render as report
 // cards, while ordinary keyword mentions stay plain chat.
 message('report-archive-rekap','### Rekap: Success\nPenjualan minggu ini naik 12% dan stok aman.\n\n## Work summary\nSemua order minggu ini terpenuhi tepat waktu.\n\n## Verification\n./scripts/test.sh --fast passed.'),
 message('report-archive-ringkasan','### Ringkasan\nPekerjaan telah selesai tanpa error.\n\n## Work summary\nRingkasan arsip pekerjaan selesai.\n\n## Verification\nManual smoke check passed.'),
 // Remaining bounded historical headings from the same closed vocabulary
 // (parseTaskReportMessage / ReportFormOf): Daftar, Ikhtisar, Summary and
 // Summary of work must render as report cards exactly like Rekap/Ringkasan.
 message('report-archive-daftar','### Daftar\nPekerjaan selesai dan diverifikasi.\n\n## Work summary\nDaftar arsip pekerjaan selesai.\n\n## Verification\nManual smoke check passed.'),
 message('report-archive-ikhtisar','### Ikhtisar\nPekerjaan selesai dan diverifikasi.\n\n## Work summary\nIkhtisar arsip pekerjaan selesai.\n\n## Verification\nManual smoke check passed.'),
 message('report-archive-summary','### Summary\nWork completed and verified.\n\n## Work summary\nArchived summary work completed.\n\n## Verification\nManual smoke check passed.'),
 message('report-archive-summary-of-work','### Summary of work\nWork completed and verified.\n\n## Work summary\nArchived summary-of-work completed.\n\n## Verification\nManual smoke check passed.'),
 // Canonical heading without any envelope: the bare body alone is a report.
 message('report-canonical-bare','### Status Report\n\n## Work summary\nBentuk kanonis tanpa envelope tetap tampil sebagai kartu.\n\n## Verification\n./scripts/test.sh --fast passed.'),
 // Live producer envelope: exactly what reportAgent persists for a final
 // result — the one-line "Agent report: <state>" opener, optional progress
 // text, then the canonical heading and the Work summary / Verification
 // sections. Both parsers share this envelope grammar; it must render as a
 // report card, not plain chat.
 message('report-agent-envelope','Agent report: review\n\nPerbaiki bagian yang masih bermasalah, lalu periksa hasilnya.\n\n### Status Report\n\n## Work summary\nPesan berenvelope agen kini tampil sebagai kartu laporan.\n\n## Verification\n./scripts/test.sh --fast passed. Chat biasa tetap teks biasa.'),
 // Same producer envelope with a long worker progress block (10 lines)
 // before the canonical heading: the shared Go/TS grammar accepts any
 // amount of non-heading progress lines, so this must render as a report
 // card too, not plain chat.
 message('report-agent-long-progress','Agent report: review\n\nBaris progres 1: memeriksa modul laporan.\nBaris progres 2: menyusun bukti verifikasi.\nBaris progres 3: menjalankan pengujian terarah.\nBaris progres 4: memeriksa fixture Inbox.\nBaris progres 5: meninjau screenshot 390px.\nBaris progres 6: meninjau screenshot 1440px.\nBaris progres 7: membandingkan grup server.\nBaris progres 8: memeriksa baseline bersih.\nBaris progres 9: menyelaraskan batas progres.\nBaris progres 10: menyiapkan checkpoint lokal.\n\n### Status Report\n\n## Work summary\nPesan berenvelope agen dengan progres panjang kini tampil sebagai kartu laporan.\n\n## Verification\n./scripts/test.sh --fast passed. Chat biasa tetap teks biasa.'),
 // Final producer form after the envelope fix: envelope first, then the
 // worker's Progress text, then the canonical heading. Before the fix the
 // stored message opened with raw Progress and stayed plain chat on both
 // parsers; each envelope state (done/blocked/progress) must now render
 // as exactly one report card.
 message('report-agent-final-done','Agent report: done\n\nProgress: memeriksa hasil build.\n\n### Status Report\n\n## Work summary\nLaporan final berenvelope done dengan teks Progress tampil sebagai kartu.\n\n## Verification\n./scripts/test.sh --fast passed.'),
 message('report-agent-final-blocked','Agent report: blocked\n\nProgress: menunggu akses eksternal.\n\n### Status Report\n\n## Work summary\nLaporan final berenvelope blocked dengan teks Progress tampil sebagai kartu.\n\n## Verification\nBukti akses belum tersedia.'),
 message('report-agent-final-progress','Agent report: progress\n\nProgress: memeriksa fixture Inbox.\n\n### Status Report\n\n## Work summary\nLaporan berenvelope progress dengan teks Progress tampil sebagai kartu.\n\n## Verification\nPemeriksaan masih berjalan.'),
 // Negatives: ordinary chat, a mid-sentence mention of the report words,
 // and a free-form title heading must stay plain chat (no report card).
 // The request-shaped title "Laporan Penjualan" is user intent for the
 // coordinator, never this classifier's card.
 message('report-negative-chat','Halo, nanti saya kirim rekapnya setelah rapat selesai ya. Angka sementara naik tipis.'),
 message('report-negative-mention','Saya sudah membaca laporan verifikasi kemarin dan rekap tim minggu lalu; hasilnya aman.'),
 message('report-negative-freedom-title','### Laporan Penjualan\nAngka naik 12% dan stok aman.')]
const entry=`import React from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter,useLocation,useNavigate} from 'react-router-dom';
import {LanguageProvider} from '/src/context/LanguageContext.tsx';
import {AuthProvider} from '/src/context/AuthContext.tsx';
import {useAuth} from '/src/context/AuthContext.tsx';
import {AppShell} from '/src/components/layout/AppShell.tsx';
import {InboxView} from '/src/features/inbox/InboxView.tsx';
import {TaskSessionPage} from '/src/features/tasks/TaskSessionPage.tsx';
import {ProjectWorkView} from '/src/features/projects/ProjectWorkView.tsx';
import {InboxSubPanel} from '/src/features/inbox/InboxSubPanel.tsx';
import {buildInboxTabSearch,inboxTabOnlySearch,parseInboxWorkflowTab} from '/src/features/inbox/conversation-workflow.ts';
import {StudioView} from '/src/features/inbox/StudioView.tsx';
import {SettingsView} from '/src/features/settings/SettingsView.tsx';
import {AppsSkillsView} from '/src/features/settings/AppsSkillsView.tsx';
import {IconButton} from '/src/components/ui/IconButton.tsx';
import {Plus} from 'lucide-react';
import {SchedulesView} from '/src/features/schedules/SchedulesView.tsx';
import {ContactsView} from '/src/features/contacts/ContactsView.tsx';
import {ProjectsWorkspace} from '/src/features/projects/ProjectsWorkspace.tsx';
import {TaskSidePeek} from '/src/features/tasks/TaskSidePeek.tsx';
import {ThemeProvider} from '/src/context/ThemeContext.tsx';
import {useInboxContactsRefresh} from '/src/hooks/useInboxContactsRefresh.ts';
import '/src/index.css';
const contact=${JSON.stringify(contact)},agents=${JSON.stringify(agents)},contactsList=${JSON.stringify(contactsList)};
const noop=()=>{};
window.__cuanContactRefreshIntervals=[];
const nativeSetInterval=window.setInterval.bind(window);
window.setInterval=(handler,delay,...args)=>{
 if(delay===15000||delay===30000)window.__cuanContactRefreshIntervals.push(delay);
 return nativeSetInterval(handler,delay,...args);
};
function ContactsRefreshProbe(){
 const [calls,setCalls]=React.useState(0);
 const refresh=React.useCallback(async()=>{setCalls(value=>value+1)},[]);
 useInboxContactsRefresh(true,refresh);
 return React.createElement('main',{className:'p-4', 'data-testid':'contacts-refresh-probe'},React.createElement('output',{'data-testid':'contacts-refresh-count'},String(calls)));
}
function Scene({projects,projectFilter,onProjectFilterChange,createBrainRequested=false,onCreateBrainHandled=noop,contactTab,onContactTabChange,onSelectContact,onBackToContacts}){
  const location=useLocation();
  const parts=location.pathname.split('/').filter(Boolean);
  if(new URLSearchParams(location.search).get('contacts-refresh-fixture')==='1')return React.createElement(ContactsRefreshProbe)
  if(location.pathname==='/fixture-schedules'){
    return React.createElement('main',{className:'h-full w-full overflow-auto px-4 py-6 sm:px-8'},React.createElement(SchedulesView,{embedded:true}))
  }
  if(location.pathname==='/settings'||location.pathname.startsWith('/settings/')){
    if(location.pathname==='/settings/apps-skills')return React.createElement('main',{className:'h-full w-full overflow-y-auto bg-background px-3 py-6 sm:px-6'},React.createElement(AppsSkillsView,{}))
    return React.createElement('div',{className:'h-full flex-1 overflow-y-auto bg-background px-3 py-6 sm:px-6'},React.createElement(ThemeProvider,null,React.createElement(SettingsView,{createAgentRequested:createBrainRequested,onCreateAgentHandled:onCreateBrainHandled})))
  }
  if(parts[0]==='tasks' && parts[1] && parts[2]==='sessions'){
    const tId=decodeURIComponent(parts[1]);
    const sId=decodeURIComponent(parts[3]||'latest');
    const isPopout=new URLSearchParams(location.search).get('popout')==='true';
    return React.createElement(TaskSessionPage,{key:tId,taskId:tId,sessionId:sId,isPopout});
  }
  if(parts[0]==='projects' && parts[2]==='tasks' && parts[3]){
    const tId=decodeURIComponent(parts[3]);
    const isPopout=new URLSearchParams(location.search).get('popout')==='true';
    if(parts[4]==='sessions'){
      const sId=decodeURIComponent(parts[5]||'latest');
      return React.createElement(TaskSessionPage,{key:tId,taskId:tId,sessionId:sId,isPopout});
    }
    return React.createElement(ProjectWorkView,{project:{id:decodeURIComponent(parts[1]),name:'Website'},tasks:[],taskId:tId,loading:false,error:'',onRetry:noop});
  }
  if(parts[0]==='projects' && parts[1]==='project' && parts[2]==='settings'){
    const fixtureProject={id:'project',name:'Website',repo_url:'https://github.com/acme/website.git',default_branch:'main',is_archived:false,
      metadata:{cuan_settings:{goal:'Situs utama',instructions:'',deploy_branch:'main',deploy_script:'',auto_deploy:false,environment:''}},
      updated_at:'2026-01-01T00:00:00Z'};
    return React.createElement('div',{className:'h-full flex-1 overflow-y-auto bg-background px-3 py-6 sm:px-6'},React.createElement(ThemeProvider,null,React.createElement(SettingsView,{activeProject:fixtureProject,embeddedProject:true})))
  }
  if(location.pathname.startsWith('/studio')){
    const studioProjects=[
      {id:'proj-cuan',name:'cuan',default_branch:'main',clone_status:'synced'},
      {id:'proj-landing',name:'cuan-landing',default_branch:'main',clone_status:'synced'},
      {id:'proj-docs',name:'cuan-docs',default_branch:'main',clone_status:'connected'},
      {id:'default',name:'Default',default_branch:'main',is_archived:true},
    ];
    return React.createElement('div',{className:'h-full flex-1 overflow-y-auto px-3 py-6 sm:px-6 md:px-8 bg-background'},React.createElement(StudioView,{agentSetup:'ready',hasProject:true,firstGoal:false,checkRuntime:false,projects:studioProjects,onAccepted:noop,onConversationCreated:noop}))
  }
  // Audit pemeliharaan (task_836b4fd3afb7): densest 11px screens get real
  // captures through the same components production mounts.
  if(location.pathname.startsWith('/contacts')){
    return React.createElement(ContactsView,{refreshKey:0,onNewContact:noop})
  }
  if(location.pathname.startsWith('/audit-peek')){
    const peekTask={...${JSON.stringify(baseTask)},id:'audit-readonly-peek',dod_checklist:[...${JSON.stringify(baseTask.dod_checklist)},
      {id:'scope-note',text:'Publikasikan perubahan kode hasil audit',completed:false,not_applicable:true,evidence:'Audit ini read-only dan tidak menghasilkan perubahan kode untuk dipublikasikan.'}]};
    return React.createElement(TaskSidePeek,{task:peekTask,projects:projects,isOpen:true,onClose:noop,onUpdate:async()=>{},onDelete:async()=>{},onRunAgent:async()=>{}})
  }
  if(parts[0]==='projects' && parts[2]==='deployments'){
    const fixtureProject={id:'project',name:'Website',repo_url:'https://github.com/acme/website.git',default_branch:'main',is_archived:false,
      metadata:{cuan_settings:{goal:'Situs utama',instructions:'',deploy_branch:'main',deploy_script:'./scripts/deploy.sh',auto_deploy:true,environment:''}},
      created_at:'2026-01-01T00:00:00Z',updated_at:'2026-01-01T00:00:00Z'};
    return React.createElement(ProjectsWorkspace,{projects:[fixtureProject],project:fixtureProject,tasks:[],loading:false,error:'',onRetry:noop})
  }
  const active=location.pathname==='/inbox'?undefined:location.pathname.startsWith('/inbox/c-pub-held')?(contactsList.find(c=>c.id==='c-pub-held')||contact):location.pathname.startsWith('/inbox/c-qa-isolated')?(contactsList.find(c=>c.id==='c-qa-isolated')||contact):location.pathname.startsWith('/inbox/c-agent')?(contactsList.find(c=>c.id==='c-agent')||contact):location.pathname.startsWith('/inbox/c-review')?(contactsList.find(c=>c.id==='c-review')||contact):contact
  return React.createElement(InboxView,{contacts:contactsList,agents,activeContact:active,initialMode:active?'chat':'studio',projects,projectFilter,onProjectFilterChange,contactTab,onContactTabChange,onSelectContact,onBackToContacts})
}
function AppFixture(){
  const location=useLocation();
  const navigate=useNavigate();
  const {isOwner}=useAuth();
  const [createBrainRequested,setCreateBrainRequested]=React.useState(false);
  const parts=location.pathname.split('/').filter(Boolean);
  const contactTab=parts[0]==='inbox'?parseInboxWorkflowTab(location.search):'discussion';
  const handleContactTabChange=(tab)=>{
    const currentRaw=new URLSearchParams(location.search).get('tab');
    if(tab===contactTab&&(tab!=='discussion'||!currentRaw))return;
    const nextSearch=buildInboxTabSearch(location.search,tab);
    navigate({pathname:location.pathname,search:nextSearch?'?'+nextSearch:'',hash:location.hash},{state:location.state});
  };
  const handleSelectContact=(c)=>navigate('/inbox/'+(c.conversation_id||c.id)+inboxTabOnlySearch(contactTab));
  const handleBackToContacts=()=>navigate('/inbox'+inboxTabOnlySearch(contactTab));
  const isSession=(parts[0]==='tasks' && Boolean(parts[1]) && parts[2]==='sessions')||(parts[0]==='projects' && parts[2]==='tasks' && Boolean(parts[3]) && parts[4]==='sessions');
  const isPopout=new URLSearchParams(location.search).get('popout')==='true';
  const [inboxProjectFilter,setInboxProjectFilter]=React.useState('');
  const inboxProjectsFixture=[{id:'project',name:'Website'}];
  if(isPopout && isSession){
    return React.createElement('main',{className:'h-screen w-screen overflow-hidden bg-background text-foreground flex flex-col'},React.createElement(Scene,{projects:inboxProjectsFixture,projectFilter:inboxProjectFilter,onProjectFilterChange:setInboxProjectFilter,contactTab,onContactTabChange:handleContactTabChange,onSelectContact:handleSelectContact,onBackToContacts:handleBackToContacts}));
  }
  if(location.pathname==='/fixture-schedules')return React.createElement(Scene,{projects:inboxProjectsFixture});
  const currentTab=location.pathname.startsWith('/studio')?'studio':location.pathname.startsWith('/contacts')?'contacts':parts[0]==='settings'?'settings':isSession?'tasks':(parts[0]==='projects'&&(parts[2]==='tasks'||parts[2]==='deployments'))?'projects':'inbox';
  const settingsPageTitle=parts[0]==='settings'&&['agent','agents','ai-providers'].includes(parts[1])?'Asisten & Otak AI':undefined;
  const isAiBrainsPage=settingsPageTitle&&new URLSearchParams(location.search).get('tab')!=='assistant';
  const headerActions=isAiBrainsPage&&isOwner?React.createElement(IconButton,{label:'Tambah otak AI',onClick:()=>setCreateBrainRequested(true)},React.createElement(Plus,{className:'h-4 w-4'})):undefined;
  const activeContactId=location.pathname==='/inbox'?undefined:contact.id;
  return React.createElement(AppShell,{currentTab,sessionWorkspace:isSession,hideBottomNav:isSession,pageTitle:settingsPageTitle,pageTitleIsContent:Boolean(settingsPageTitle),headerActions,onSelectTab:noop,inboxSubPanel:React.createElement(InboxSubPanel,{contacts:contactsList,agents,activeContactId,selectedTab:contactTab,onTabChange:handleContactTabChange,onSelectContact:handleSelectContact,onNewStudio:noop,onNewMessage:noop,projects:inboxProjectsFixture,projectFilter:inboxProjectFilter,onProjectFilterChange:setInboxProjectFilter})},React.createElement(Scene,{projects:inboxProjectsFixture,projectFilter:inboxProjectFilter,onProjectFilterChange:setInboxProjectFilter,createBrainRequested,onCreateBrainHandled:()=>setCreateBrainRequested(false),contactTab,onContactTabChange:handleContactTabChange,onSelectContact:handleSelectContact,onBackToContacts:handleBackToContacts}));
}
createRoot(document.getElementById('root')).render(React.createElement(BrowserRouter,null,React.createElement(LanguageProvider,null,React.createElement(AuthProvider,null,React.createElement(AppFixture)))));`
const webRoot=path.resolve('web')
process.chdir(webRoot)
// Vite re-transforms the whole entry graph on a cold cache, which on a small
// runner can exceed the first navigation budget. The output directory is new on
// every run, so caching under it guaranteed a cold cache every time. Key the
// cache to the checked-out tree instead: it is reused across runs of the same
// source and invalidated by Vite per module when files change.
const viteCacheDir=process.env.CUAN_VITE_CACHE_DIR||path.join(os.tmpdir(),'cuan-vite-fixture-'+createHash('sha1').update(webRoot).digest('hex').slice(0,16))
await fs.mkdir(viteCacheDir,{recursive:true,mode:0o700})
// node_modules may be a symlink to a shared install outside this checkout. Vite
// denies those real paths by default, which silently dropped the real mono font
// and made every measured cell width a fallback guess. Allow the resolved
// directory so the terminal is laid out with the same fonts production uses.
const fsAllowDirs=[webRoot,await fs.realpath(path.join(webRoot,'node_modules')).catch(()=>path.join(webRoot,'node_modules'))]
const server=await createServer({root:webRoot,envDir:path.resolve(output),cacheDir:viteCacheDir,server:{host:'127.0.0.1',port:0,fs:{allow:fsAllowDirs},},plugins:[{name:'work-fixture',enforce:'pre',transform(code,id){if(process.env.CUAN_HOOK_REGRESSION_PROBE==='1'&&id.split('?')[0].endsWith('/TaskSessionPage.tsx')){if(!code.includes('  if (!detail) {'))throw Error('Hook regression probe target missing');return code.replace('  if (!detail) {','  if (detail) useRef(null)\n  if (!detail) {')}},resolveId(id){if(id==='/__work_entry.jsx')return '\0work-fixture-entry.jsx'},load(id){if(id==='\0work-fixture-entry.jsx')return entry},configureServer(server){server.middlewares.use(async(req,res,next)=>{
 if(req.url==='/inbox'||req.url.startsWith('/inbox?')||req.url.startsWith('/fixture-schedules')||req.url.startsWith('/inbox/work-fixture')||req.url.startsWith('/inbox/c-agent')||req.url.startsWith('/inbox/c-qa-isolated')||req.url.startsWith('/inbox/c-pub-held')||req.url.startsWith('/inbox/c-review')||/^\/tasks\/[^/]+\/sessions\//.test(req.url)||/^\/projects\/[^/]+\/tasks\//.test(req.url)||/^\/projects\/[^/]+\/deployments(\?|$)/.test(req.url)||req.url.startsWith('/studio')||req.url.startsWith('/contacts')||req.url.startsWith('/audit-peek')||req.url.startsWith('/settings/')||req.url.startsWith('/projects/project/settings')){res.setHeader('Content-Type','text/html');res.end(await server.transformIndexHtml(req.url,'<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/__work_entry.jsx"></script></body></html>'))}
 else next()
})}}]})
await server.listen()
const origin=server.resolvedUrls.local[0]
// Vite transforms modules on first request. On a small, busy runner the cold
// entry transform can exceed Playwright's 30s navigation default, which used to
// fail the whole visual gate and burn the attempt (an esbuild deadlock followed
// the aborted first navigation). Warm the entry before any browser starts.
await server.transformRequest('/__work_entry.jsx').catch(()=>{})
let browser
const checks=[]
try{
 // Native verify-ui runs skip the 1920 pass unless a wanted capture needs
 // it (only the media area curates 1920 captures): assertions still run at
 // 390/1440, but the media desktop evidence must actually be produced.
 const projectTerminalOnly=process.env.CUAN_PROJECT_TERMINAL_ONLY==='1'
 const schedulesOnly=process.env.CUAN_SCHEDULES_ONLY==='1'
 const resolutionApprovalOnly=process.env.CUAN_INBOX_RESOLUTION_APPROVAL_ONLY==='1'
 const inboxTabsOnly=process.env.CUAN_INBOX_TABS_ONLY==='1'
 const inboxTerminalOnly=process.env.CUAN_INBOX_TERMINAL_ONLY==='1'
 const rawSelectedAreas=process.env.CUAN_UI_SELECTED_AREAS
   ? process.env.CUAN_UI_SELECTED_AREAS.split(',').map(s=>s.trim()).filter(Boolean)
   : null
 const selectedAreaSet=rawSelectedAreas&&rawSelectedAreas.length>0&&!rawSelectedAreas.includes('navigation')
   ? new Set(rawSelectedAreas.map(area=>area==='inbox-tabs'||area==='inbox-terminal'?'inbox':area))
   : null
 const wantsArea=(...areas)=>!selectedAreaSet||areas.some(area=>selectedAreaSet.has(area))
 const wantedCaptures=process.env.CUAN_UI_WANTED_CAPTURES!==undefined
   ? process.env.CUAN_UI_WANTED_CAPTURES.split(',').map(s=>s.trim()).filter(Boolean)
   : []
 const wants1920Capture=wantedCaptures.some(name=>name.startsWith('media-')&&name.includes('-1920'))
 for(const width of ((projectTerminalOnly||schedulesOnly||resolutionApprovalOnly||inboxTabsOnly||inboxTerminalOnly||process.env.CUAN_WORKFLOW_NATIVE==='1')?(wants1920Capture?[390,1440,1920]:[390,1440]):[390,1440,1920])){
  // Each viewport starts with the same task state. The completion scenario
  // only changes the responses for its own browser context.
  let workTaskOverride=null
  browser=process.env.CUAN_REMOTE_BROWSER_URL
    ? await chromium.connectOverCDP(process.env.CUAN_REMOTE_BROWSER_URL)
    : await chromium.launch({headless:true,executablePath:process.env.CUAN_CHROMIUM_EXECUTABLE,args:process.env.CUAN_BROWSER_NO_SANDBOX==='1'?['--no-sandbox']:[]})
  const context=await browser.newContext({viewport:{width,height:width===390?844:1000},hasTouch:width===390})
  await context.route('https://login.provider.example/**',route=>route.fulfill({status:200,contentType:'text/html',body:'<!doctype html><title>Provider authorization fixture</title><p>Authorization complete.</p>'}))
  await context.addInitScript(()=>{
   localStorage.setItem('cuan-language','id');localStorage.setItem('cuan_token','isolated-fixture')
   // The system-update toast auto-hides after 5500ms. On a loaded runner the
   // assertions that run before it can take longer than that, so the toast was
   // already gone and the check was reported as a UI failure. Capture that timer
   // and fire it explicitly instead: visibility is then deterministic and the
   // auto-hide is still exercised, just not raced against wall-clock latency.
   window.__cuanToastTimers=[]
   const nativeSetTimeout=window.setTimeout.bind(window)
   window.setTimeout=(handler,delay,...args)=>{
    if(delay===5500){window.__cuanToastTimers.push(handler);return -1}
    return nativeSetTimeout(handler,delay,...args)
   }
   window.__cuanFlushToastTimers=()=>{const pending=window.__cuanToastTimers.splice(0);for(const handler of pending)handler()}
  })
  const page=await context.newPage(),errors=[],domNestingWarnings=[]
  page.on('console',message=>{
    if(['warning','error'].includes(message.type())&&message.text().includes('validateDOMNesting'))domNestingWarnings.push(message.text())
  })
  const rawPageScreenshot=page.screenshot.bind(page)
  page.screenshot=(options={})=>(shouldCapture(options.path)?rawPageScreenshot(options):Promise.resolve(Buffer.alloc(0)))
  let terminalSurfaces={},inboxSurfaces={}
  // A loaded runner can take longer than Playwright's 30s default just to deliver
  // the transformed entry. Navigation is a setup step here, never the assertion;
  // an explicit budget keeps a slow host from being reported as a UI failure.
  page.setDefaultNavigationTimeout(Number(process.env.CUAN_FIXTURE_NAV_TIMEOUT_MS||120000))
  // Every wait/action in this fixture shares the navigation budget above:
  // on a loaded runner Vite/React can still be mounting or responding long
  // after domcontentloaded, and the old mix of 5s/15s/30s expiries reported
  // that latency as missing terminals, bubbles and unclickable buttons at
  // whichever step happened to run while the host was busiest. The
  // assertions are unchanged: each wait still requires the expected state,
  // it just no longer races the runner's wall-clock load.
  const setupTimeoutMs=Number(process.env.CUAN_FIXTURE_NAV_TIMEOUT_MS||120000)
  page.setDefaultTimeout(setupTimeoutMs)
  const projectTerminalDials=[]
  let releaseProjectTerminalOutput
  let projectTerminalCreated=false
  const projectTerminalTask={
    id:'term-project-first-open',title:'Terminal · Website',project_id:'project',
    assignee_id:'agent_cuan',status:'todo',priority:'normal',created_at:now,updated_at:now,
  }
  const projectTerminalAttempt={
    id:'att-project-first-open',task_id:projectTerminalTask.id,status:'running',runner_id:'local_terminal',
    agent_name:'agent_cuan',attempt_number:1,created_at:now,started_at:now,
  }
  const interruptedTerminalId='term-interrupted-history'
  const restartError='Execution was interrupted during server restart.'
  const interruptedTerminalAttempt={
    ...projectTerminalAttempt,id:'att-interrupted-history',task_id:interruptedTerminalId,
    status:'interrupted',error_message:restartError,finished_at:now,
  }
  const interruptedTerminalKey='project-term-project--'+interruptedTerminalId
  let interruptedTerminalLive=true,interruptedTerminalSocket,interruptedTerminalDials=0
  let terminalHandshakeMode='interactive',terminalHandshakeDelayMs=0,pendingTerminalHandshake=null
  let terminalReadOnly=false,terminalTakeovers=0
  // Client -> PTY keystrokes. The accessory bar's keys only prove themselves if
  // the frame actually reaches the socket, so record MSG_DATA frames (0x00 header
  // from encodeTerminalDataFrame) and let the tests assert the injected bytes.
  const receivedTerminalInputs=[]
  // The grid the client actually reported to the PTY. A terminal that asks for
  // more columns than the render surface can show draws its right edge past the
  // panel, so the last characters are clipped and a redrawing TUI leaves stale
  // status lines behind. Record the negotiated size so the render geometry can
  // be compared against it instead of trusting the DOM alone.
  const receivedTerminalGrids=[]
  const receivedTerminalResizes=[]
  await page.routeWebSocket('**/api/v1/tasks/*/terminal?*', socket=>{
   const url=new URL(socket.url())
   if(url.pathname===`/api/v1/tasks/${interruptedTerminalId}/terminal`){
    assert.ok(interruptedTerminalLive,'A stopped terminal must not dial a new PTY')
    interruptedTerminalSocket=socket
    interruptedTerminalDials++
    socket.send(JSON.stringify({type:'connected',session_id:interruptedTerminalKey,mode:'interactive'}))
    socket.send(Buffer.from(`go test ./internal/server — ${interruptedTerminalDials === 1 ? 'running' : 'still running'}\r\n`))
    return
   }
   if(url.pathname===`/api/v1/tasks/${projectTerminalTask.id}/terminal`){
    projectTerminalDials.push(url)
    if(projectTerminalDials.length===1){
     // The proxy upgrades, but the cold worker socket is not ready yet.
     socket.send(JSON.stringify({type:'error',message:'runner terminal session is unavailable'}))
     socket.close({code:1012})
     return
    }
    socket.send(JSON.stringify({type:'connected',session_id:'project-term-project--term-project-first-open',mode:'interactive'}))
    if(projectTerminalDials.length===2){
     // The worker accepts the first attachment but sends no paint. A reload
     // would replay its output once ready; the panel must recover on its own.
     return
    }
    releaseProjectTerminalOutput=()=>{
     if(url.searchParams.get('skip_seed')!=='1'){
      socket.send(Buffer.from('Project terminal ready\r\nWebsite workspace\r\n'))
     }
    }
    return
   }
   try{
    const url=new URL(socket.url())
    receivedTerminalGrids.push({cols:Number(url.searchParams.get('cols')),rows:Number(url.searchParams.get('rows'))})
   }catch{}
   socket.onMessage(message=>{
    const buf=Buffer.isBuffer(message)?message:Buffer.from(message)
    if(buf.length>0&&buf[0]===0x00)receivedTerminalInputs.push(buf.slice(1).toString('utf8'))
    if(buf.length>0&&buf[0]===0x7b){
     try{
      const frame=JSON.parse(buf.toString('utf8'))
      if(frame.type==='resize')receivedTerminalResizes.push({cols:frame.cols,rows:frame.rows})
      if(frame.type==='mode'&&frame.mode==='interactive')terminalTakeovers++
     }catch{}
    }
   })
   // The runner can attach a live PTY in watch mode; it becomes interactive on
   // the first keystroke. Both are writable, so neither may be presented as a
   // missing terminal. Holding the handshake also exposes the boot loader.
   const sendHandshake=()=>{
    socket.send(JSON.stringify({type:'connected',session_id:'fixture-session',mode:terminalHandshakeMode,read_only:terminalReadOnly,output_ack:true}))
    if(terminalReadOnly){
     socket.send(Buffer.from('Instabox runner connected\r\ngo test ./internal/task\r\nok   github.com/buchin/cuan/internal/task\r\n'))
     return
    }
    // A TUI paints a separator and a status line across the full negotiated
    // width. Drawing a rule exactly `cols` characters wide makes the right edge
    // observable: if the grid is wider than the drawable canvas, the rule's tail
    // disappears under the scrollbar (the clipped `[ctrl+o to expan]` report).
    const cols=receivedTerminalGrids.at(-1)?.cols
    const rule='\u2500'.repeat(Number.isFinite(cols)&&cols>=2?cols:80)
    socket.send(Buffer.from('Isolated terminal fixture output\r\nApplication workflow verification ready.\r\n'+rule+'\r\n*Thinking\u2026 (85 lines) [ctrl+o to expand]\r\n'+rule+'\r\n'))
   }
   if(terminalHandshakeDelayMs>0)pendingTerminalHandshake=sendHandshake
   else sendHandshake()
  })
  let releaseSession,sessionLoading=true,sessionStatus='running'
  let activeTerminalSessionsFixture=[]
  const fixtureMessages=messages.map(m=>({...m}))
  const fixtureCannedResponses=[
   {id:'canned-halo',shortcut:'halo',title:'Salam Pembuka',content:'Halo! Ada yang bisa kami bantu?',category:'greeting',created_at:now,updated_at:now}
  ]
  page.on('pageerror',error=>errors.push(error.stack || error.message))
  page.on('console',message=>{if(message.type()==='error')console.log(message.text())})
  const conversationSnapshotFor=(reqId,activeRequests=[])=>{
   if(reqId==='c-qa-isolated'){
    return {messages:[
     message('qa-msg-1','Halo @cuan, uji percakapan terisolasi.',{room_id:'c-qa-isolated',sender_type:'visitor',author_type:'user',author_id:'task_cuan:work',author_name:'@cuan',actor_type:'task_session',actor_handle:'@cuan',source_task_id:'work',is_internal:false}),
     message('qa-reply-1','Halo @cuan, room uji terisolasi aktif dan siap diuji.',{room_id:'c-qa-isolated',author_type:'agent',author_id:'agent_cuan',author_name:'@cuan',is_internal:false}),
    ],tasks:[],requests:[]}
   }
   if(reqId==='c-pub-held'){
    return {messages:[
     message('pub-held-approved','Approved: Perbaiki Akses Skema MCP cuan-inspect & Diagnostik Sesi Inbox Chat',{room_id:'c-pub-held',sender_type:'operator',author_type:'user',author_id:'operator_user',author_name:'You',is_internal:false}),
     message('pub-held-reply','Perbaikan akses skema MCP cuan-inspect pada mode sandbox serta pencatatan diagnostik sesi inbox chat sudah lolos pemeriksaan kode dan pengujian, tetapi proses penayangannya masih tertahan sehingga belum berjalan di produksi.',{room_id:'c-pub-held',author_type:'agent',author_id:'agent_cuan',author_name:'@cuan',is_internal:false}),
    ],tasks:[{
     id:'task-pub-held',
     title:'Perbaiki Akses Skema MCP cuan-inspect & Diagnostik Sesi Inbox Chat',
     status:'review',
     publication_status:'held',
     priority:'normal',
     project_id:'project',
     project_name:'cuan',
     source_room_id:'c-pub-held',
     source_message_id:'pub-held-approved',
     created_at:now,
     updated_at:now,
     summary:'Perbaikan lolos uji, menunggu penayangan ke produksi.'
    }],requests:[]}
   }
   if(reqId==='c-agent'&&resolutionSceneActive){
    const originalApproval=message('resolve-original-approval','Arsipkan dua percakapan pengunjung.',{
     room_id:reqId,sender_type:'operator',author_type:'user',author_id:'operator_user',author_name:'You',
    })
    const resolutionCommand=message('resolve-room-command',`/verifikasi-arsip ${resolutionTaskID}`,{
     room_id:reqId,sender_type:'operator',author_type:'user',author_id:'operator_user',author_name:'You',
    })
    const resolutionProposal=message('resolve-room-proposal','Bukti arsip ditemukan untuk 2 percakapan. Persetujuan tersedia di Inbox.',{
     room_id:reqId,author_type:'agent',author_id:'agent_cuan',author_name:'@cuan',reply_to_id:'resolve-room-command',
     approval_plan:{
      title:'Verifikasi arsip Inbox',
      description:`Percakapan yang diperiksa\n- ${resolveApprovalRoomIDs.join('\n- ')}\n\nKriteria yang disetujui untuk diverifikasi dengan bukti arsip server:\n- Status arsip setiap room terverifikasi.`,
      approve_label:'Setuju & Verifikasi',
      execution_category:'ops',
      resolve_room_ids:resolveApprovalRoomIDs,resolution_task_id:resolutionTaskID,
      resolution_review_criteria:['Status arsip setiap room terverifikasi.'],action_note:resolutionTaskNote,
     },
     approval_request_id:resolveApprovalRequestID,approval_accepted:resolutionApproved,
    })
    const resolutionResult=message('resolve-room-receipt','2 dari 2 percakapan terverifikasi terarsip.\n\nTask terkait sudah tuntas. Riwayat percobaan tetap tersimpan.',{
     room_id:reqId,author_type:'agent',author_id:'agent_cuan',author_name:'@cuan',reply_to_id:'resolve-room-accepted',is_internal:false,
    })
    const resolutionTask={
     id:resolutionTaskID,title:'Arsipkan dua percakapan pengunjung',status:resolutionApproved?'done':'blocked',
     priority:'normal',project_id:'project',project_name:'cuan',source_room_id:reqId,
     created_at:now,updated_at:now,
    }
    return {
     messages:[originalApproval,...(resolutionRequested?[resolutionCommand,resolutionProposal]:[]),...(resolutionApproved?[resolutionResult]:[])],
     tasks:[resolutionTask],requests:[],
    }
   }
   return {messages:fixtureMessages,tasks:workTaskOverride?[...earlierTasks,workTaskOverride]:allTasks,requests:activeRequests}
  }
  let resolutionSceneActive=false
  let resolutionRequested=false
  let resolutionApproved=false
  let settingsRole='owner'
  let instaboxConfigured=false
  let instaboxState='running'
  let instaboxBusy=false
  let instaboxActions=[]
  let assistantName=agents[0].name
  let lastStudioGoalPayload=null
  let lastRemoteMCPPayload=null
  let connectedContextApp=null
  let lastRemoteMCPOAuthPayload=null
  let lastSkillInstallPayload=null
  let lastGoogleOAuthConfigPayload=null
  let googleOAuthConfigStored=null
  let remoteMCPOAuthStatusCalls=0
  const taskRefreshStateRequests=[]
  const taskDetailRequests=new Map()
    const connected={legacy:false,credentials_present:true,state:'verified'}
    let patFixtureTokens=[
      {id:'pat_fixture_1',owner_id:'owner_1',name:'MCP Agent',token_prefix:'cuan_pat_ab12cd34',created_at:now},
      {id:'pat_fixture_2',owner_id:'owner_1',name:'CLI Runner',token_prefix:'cuan_pat_ef56gh78',created_at:now},
    ]
    let settingsAccounts=[
      {...connected,id:'acct_codex',label:'Codex Personal',provider:'codex',auth_mode:'subscription',email:'codex@example.test',account_identifier:'workspace-fixture',quota_remaining_percent:37},
      {...connected,id:'acct_commandcode',label:'CommandCode Team',provider:'commandcode',account_identifier:'cc-user-fixture',quota_remaining_percent:0.0919},
      {...connected,id:'acct_agy',label:'@dm',provider:'agy',email:'dm@example.test',quota_remaining_percent:16.902997},
      {...connected,id:'byok_opencode',label:'OpenCode API',provider:'opencode',model_id:'openrouter/free'},
    ]
  const handleApiRoute=async route=>{
   const pathname=new URL(route.request().url()).pathname
   if(!pathname.startsWith('/api/'))return route.continue()
   let data={}
   const taskDetailMatch=pathname.match(/^\/api\/v1\/tasks\/([^/]+)$/)
   if(taskDetailMatch&&route.request().method()==='GET'){
    const taskId=decodeURIComponent(taskDetailMatch[1])
    taskDetailRequests.set(taskId,(taskDetailRequests.get(taskId)||0)+1)
   }
   if(pathname==='/api/v1/tasks/audit-readonly-peek'&&route.request().method()==='GET'){
    data={...baseTask,id:'audit-readonly-peek',dod_checklist:[...baseTask.dod_checklist,
      {id:'scope-note',text:'Publikasikan perubahan kode hasil audit',completed:false,not_applicable:true,evidence:'Audit ini read-only dan tidak menghasilkan perubahan kode untuk dipublikasikan.'}]}
   }
   else if(pathname==='/api/v1/apps/connect-remote'&&route.request().method()==='POST'){
    lastRemoteMCPPayload=route.request().postDataJSON()
    const app={id:'remote-mcp-example',name:lastRemoteMCPPayload.name,description:'Fixture MCP connector',status:'connected',is_custom:true,base_url:lastRemoteMCPPayload.base_url,transport:lastRemoteMCPPayload.transport,allow_private_network:lastRemoteMCPPayload.allow_private_network,capabilities:[]}
    if (lastRemoteMCPPayload.name === 'Catatan proyek') {
      connectedContextApp={...app,description:'Menyediakan sumber informasi atau prompt bagi agen.'}
      data={status:'success',app:connectedContextApp,tools:[]}
    } else {
      data={status:'success',app,tools:[]}
    }
   }
   else if(pathname==='/api/v1/skills/install'&&route.request().method()==='POST'){
    lastSkillInstallPayload=route.request().postDataJSON()
    data={status:'success',skill:{id:'fixture-skill',name:'Fixture Skill',description:'Fixture instructions',icon:'sparkles',category:'productivity',enabled:true,tools:['fixture__create'],bound_agents:['agent_cuan'],is_custom:true,app_id:lastSkillInstallPayload.mcp_connector?.app_id}}
   }
   else if(pathname==='/api/v1/apps/connect-remote/oauth/start'&&route.request().method()==='POST'){
    lastRemoteMCPOAuthPayload=route.request().postDataJSON()
    remoteMCPOAuthStatusCalls=0
    data={status:'starting',flow_id:'fixture-oauth-flow'}
   }
   else if(pathname==='/api/v1/apps/connect-remote/oauth/client-metadata'&&route.request().method()==='GET'){
    data={client_id:new URL('/api/v1/apps/connect-remote/oauth/client-metadata',origin).href,redirect_uris:[new URL('/api/v1/apps/connect-remote/oauth/callback',origin).href]}
   }
   else if(pathname==='/api/v1/apps/connect-remote/oauth/status/fixture-oauth-flow'&&route.request().method()==='GET'){
    remoteMCPOAuthStatusCalls+=1
    data=remoteMCPOAuthStatusCalls===1
      ? {status:'authorizing',authorization_url:'https://auth.example.test/authorize?state=fixture'}
      : {status:'connected',app:{id:'remote-mcp-oauth-example',name:lastRemoteMCPOAuthPayload?.name,description:'Fixture MCP connector',status:'connected',is_custom:true,base_url:lastRemoteMCPOAuthPayload?.base_url,transport:lastRemoteMCPOAuthPayload?.transport,allow_private_network:lastRemoteMCPOAuthPayload?.allow_private_network,capabilities:[]},tools:[]}
   }
   else if(pathname==='/api/v1/apps/connect-remote/oauth/cancel/fixture-oauth-flow'&&route.request().method()==='POST'){
    data={status:'cancelled'}
   }
   else if(pathname==='/api/v1/integrations/google-workspace/oauth/config'&&route.request().method()==='GET'){
     data=googleOAuthConfigStored||{
       configured:false,source:'unconfigured',client_id:'',
       redirect_url:new URL('/api/v1/integrations/google-workspace/oauth/callback',origin).href,has_client_secret:false,
     }
   }
   else if(pathname==='/api/v1/integrations/google-workspace/oauth/config'&&route.request().method()==='PUT'){
     lastGoogleOAuthConfigPayload=route.request().postDataJSON()
     googleOAuthConfigStored={
       configured:true,source:'stored',client_id:lastGoogleOAuthConfigPayload.client_id,
       redirect_url:lastGoogleOAuthConfigPayload.redirect_url,has_client_secret:true,
     }
     data=googleOAuthConfigStored
   }
   else if(pathname==='/api/v1/apps'){
     data={status:'success',total:connectedContextApp?11:10,apps:[
       ...(connectedContextApp?[connectedContextApp]:[]),
       {id:'remote-mcp-existing',name:'Connected MCP tools',description:'Fixture community MCP server',icon:'plug',category:'connector',status:'connected',connection_supported:true,is_custom:true,transport:'http',base_url:'https://mcp.example.test/mcp',capabilities:['fixture__create','fixture__list']},
       {id:'google_sheets',name:'Google Sheets',description:'Hubungkan akun Google untuk memakai spreadsheet.',icon:'sheet',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_drive',name:'Google Drive',description:'Hubungkan Google Drive untuk mencari dan mengelola file.',icon:'drive',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_tasks',name:'Google Tasks',description:'Hubungkan Google Tasks untuk mengelola daftar tugas dan tindak lanjut.',icon:'tasks',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_gmail',name:'Gmail',description:'Hubungkan Gmail untuk mencari email dan menyiapkan draft balasan untuk ditinjau.',icon:'mail',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_calendar',name:'Google Calendar',description:'Hubungkan Google Calendar untuk melihat jadwal dan mengelola acara.',icon:'calendar',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_docs',name:'Google Docs',description:'Hubungkan Google Docs untuk membaca dan memperbarui dokumen.',icon:'file-text',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_chat',name:'Google Chat',description:'Hubungkan Google Chat untuk mencari percakapan dan membaca pesan.',icon:'message-square',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_slides',name:'Google Slides',description:'Hubungkan Google Slides untuk membaca dan memperbarui presentasi.',icon:'presentation',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
       {id:'google_people',name:'Google Contacts',description:'Hubungkan Google Contacts untuk mencari kontak dan direktori organisasi.',icon:'users',category:'productivity',status:'disconnected',connection_supported:true,capabilities:[]},
     ]}
   }
   else if(pathname==='/api/v1/apps/google-sheets/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-drive/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-tasks/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-gmail/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-calendar/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-docs/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-chat/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-slides/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/apps/google-people/oauth'){
     data={configured:Boolean(googleOAuthConfigStored),connected:false}
   }
   else if(pathname==='/api/v1/skills'){
     data={status:'success',total:9,skills:[
       {id:'google_sheets_sync',app_id:'google_sheets',name:'Google Sheets Sync',description:'Tool Sheets resmi untuk Cuan.',icon:'table',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_drive_sync',app_id:'google_drive',name:'Google Drive Sync',description:'Tool Drive resmi untuk mencari dan mengelola file.',icon:'hard-drive',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_tasks_sync',app_id:'google_tasks',name:'Google Tasks',description:'Kelola daftar tugas Google yang terhubung.',icon:'tasks',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_gmail_sync',app_id:'google_gmail',name:'Gmail',description:'Cari dan baca email, lalu siapkan draft untuk ditinjau melalui konektor resmi.',icon:'mail',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_calendar_sync',app_id:'google_calendar',name:'Google Calendar',description:'Lihat jadwal, cari waktu kosong, dan kelola acara Google Calendar.',icon:'calendar',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_docs_sync',app_id:'google_docs',name:'Google Docs',description:'Baca dan perbarui dokumen Google yang dipilih.',icon:'file-text',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_chat_sync',app_id:'google_chat',name:'Google Chat',description:'Cari percakapan dan baca pesan Google Chat.',icon:'message-square',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_slides_sync',app_id:'google_slides',name:'Google Slides',description:'Baca dan perbarui presentasi Google melalui konektor resmi.',icon:'presentation',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
       {id:'google_people_sync',app_id:'google_people',name:'Google Contacts',description:'Cari profil, kontak, dan direktori organisasi melalui konektor resmi.',icon:'users',category:'productivity',enabled:false,tools:[],bound_agents:['agent_cuan'],is_custom:false},
     ]}
   }
   else if(pathname==='/api/system/scheduler/tasks'){
     const nextRun=new Date(Date.now()+19*60_000).toISOString()
     data={tasks:[
       {id:'weekly-review',title:'Ringkasan mingguan',prompt:'Rangkum pekerjaan tim.',enabled:true,last_status:'success',next_run_at:nextRun},
       {id:'support-review',title:'Periksa Inbox dukungan',prompt:'Catat percakapan yang perlu ditinjau.',enabled:true,last_status:'failed',next_run_at:nextRun},
       {id:'report-paused',title:'Laporan bulanan',prompt:'Buat ringkasan laporan bulanan.',enabled:false,last_status:'success',next_run_at:nextRun},
     ].map(task=>({...task,created_at:now,schedule_type:'daily',time_of_day:'09:00',timezone:'Asia/Jakarta'}))}
   }
   else if(pathname==='/api/v1/settings/instabox'){
     data={settings:{endpoint_url:'https://api.instabox.sh',has_api_key:true,masked_api_key:'***test',enabled:true,validation_status:'valid'}}
   }
   else if(pathname==='/api/v1/settings/instabox/runner'){
     data=instaboxConfigured?{
       configured:true,name:'cuan-runner',state:instaboxState,
       runner:instaboxState==='suspended'?'paused':instaboxBusy?'busy':'idle',
       can_pause:instaboxState==='running'&&!instaboxBusy,can_wake:instaboxState==='suspended'
     }:{configured:false}
   }
   else if(pathname==='/api/v1/settings/instabox/runner/pause'||pathname==='/api/v1/settings/instabox/runner/wake'){
     assert.equal(route.request().method(),'POST')
     const action=pathname.split('/').at(-1)
     instaboxActions.push(action)
     instaboxState=action==='pause'?'suspended':'running'
     return route.fulfill({status:202,contentType:'application/json',body:JSON.stringify({accepted:true})})
   }
   else if(pathname.endsWith('/auth/status'))data={setup_required:false}
   else if(pathname==='/api/v1/chat/attachments'&&route.request().method()==='POST'){
     return route.fulfill({status:201,contentType:'application/json',body:JSON.stringify({id:'dropped-img-1',name:'dropped-image.png',type:'image/png',size:devnullPreviewPng.length,url:'/api/v1/chat/attachments/dropped-img-1'})})
   }
   else if(pathname==='/api/v1/chat/attachments/dropped-img-1'){
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
   else if(pathname==='/api/v1/chat/attachments/mix-art'){
     return route.fulfill({status:200,contentType:'image/svg+xml',body:'<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360" viewBox="0 0 640 360"><rect width="640" height="360" fill="#f4f4f5"/><rect x="40" y="40" width="300" height="120" rx="12" fill="#0f766e"/><text x="60" y="112" font-family="sans-serif" font-size="28" fill="#ffffff">Diagram SVG</text><circle cx="520" cy="230" r="70" fill="#f59e0b"/></svg>'})
   }
   else if(pathname==='/api/v1/chat/attachments/mix-broken'){
     return route.fulfill({status:500,contentType:'text/plain',body:'preview unavailable'})
   }
   else if(pathname==='/api/v1/chat/attachments/mix-1'||pathname==='/api/v1/chat/attachments/mix-4'){
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
   else if(pathname==='/api/v1/chat/attachments/devnull-img'||/\/chat\/attachments\/(img-|desain-)/.test(pathname)){
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
    else if(pathname==='/api/v1/media'){
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(mediaFixtureList(route.request().url()))})
    }
    else if(pathname.endsWith('/auth/me'))data={user:{id:settingsRole,email:settingsRole+'@example.test',name:settingsRole==='owner'?'Owner':'Member',role:settingsRole}}
   else if(pathname==='/api/v1/provider-accounts'){
    const withQuota=new URL(route.request().url()).searchParams.get('quota')==='1'
    data={accounts:withQuota?[...settingsAccounts,{...connected,id:'acct_exhausted_backup',label:'Exhausted Backup',provider:'commandcode',quota_remaining_percent:0}]:settingsAccounts}
   }
   else if(pathname==='/api/v1/provider-accounts/acct_codex/verify'){
    assert.equal(route.request().method(),'POST')
    data={account:settingsAccounts.find(account=>account.id==='acct_codex')}
   }
   else if(pathname==='/api/v1/provider-accounts/acct_codex/failover'){
    assert.equal(route.request().method(),'PATCH')
    const account=settingsAccounts.find(account=>account.id==='acct_codex')
    account.allow_failover=route.request().postDataJSON().enabled
    data={account}
   }
   else if(pathname==='/api/v1/provider-accounts/acct_codex'&&route.request().method()==='PATCH'){
    const account=settingsAccounts.find(account=>account.id==='acct_codex')
    Object.assign(account,route.request().postDataJSON())
    data={account}
   }
   else if(pathname==='/api/v1/provider-accounts/byok_opencode'&&route.request().method()==='DELETE'){
    settingsAccounts=settingsAccounts.filter(account=>account.id!=='byok_opencode')
    data={status:'deleted',id:'byok_opencode'}
   }
   else if(/^\/api\/v1\/provider-accounts\/(acct_codex|acct_commandcode|acct_agy|byok_opencode)\/models$/.test(pathname)){
    const model=pathname.includes('commandcode')?'deepseek/deepseek-v4.1-flash':pathname.includes('byok_opencode')?'openrouter/auto':pathname.includes('acct_agy')?'gemini-4-hydrogen-medium':'gpt-6.2-sol'
    data={models:[{id:model,name:model}]}
   }
   else if(/^\/api\/v1\/provider-accounts\/(acct_codex|acct_commandcode|acct_agy|byok_opencode)\/usage$/.test(pathname)){
    data=pathname.includes('acct_codex')?{available:true,checked_at:now,models:[],windows:[
      {bucket:'codex',window:'primary',duration_minutes:10080,remaining_percent:37,reset_at:new Date(Date.parse(now)+5*86400000).toISOString()},
      {bucket:'codex',window:'secondary',duration_minutes:300,remaining_percent:82,reset_at:new Date(Date.parse(now)+2*3600000).toISOString()},
    ]}:pathname.includes('acct_agy')?{available:true,checked_at:now,models:[
      {model:'gemini-4-hydrogen-sonar',remaining_percent:16.902997},
    ]}:{available:false,checked_at:now,models:[]}
   }
   else if(pathname==='/api/v1/projects/proj-website/terminal/status'){
     assert.ok(new URL(route.request().url()).searchParams.get('task_id'),'Dedicated terminal status request must include task_id')
     // Active brain of the dedicated fixture terminal sits at 0% quota:
     // the urgent-handoff case the brain menu exists for.
     data={brain:{account_id:'acct_commandcode',account_label:'CommandCode Team',model_id:'deepseek/deepseek-v4.1-flash',provider:'commandcode'}}
    }
   else if(pathname==='/api/v1/ai/providers')data={providers:[]}
   else if(pathname==='/api/v1/auth/tokens'&&route.request().method()==='GET'){
     data={tokens:patFixtureTokens,total:patFixtureTokens.length}
   }
   else if(pathname.endsWith('/chat/contacts')||pathname.endsWith('/chat/conversations'))data={contacts:contactsList}
   else if(pathname.endsWith('/messages')&&route.request().method()==='POST'){
     let body={}
     try{body=route.request().postDataJSON()||{}}catch{}
     if(resolutionSceneActive && pathname.endsWith('/conversations/c-agent/messages') && body.message===`/verifikasi-arsip ${resolutionTaskID}`)resolutionRequested=true
     if(body?.approve_message_id==='resolve-room-proposal')resolutionApproved=true
     if(body?.approve_message_id==='proposal-expired'){
       return route.fulfill({status:409,contentType:'application/json',body:JSON.stringify({error:'This recommendation is no longer current. Check the latest task result before approving.'})})
     }
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({ok:true})})
   }
   else if(/\/conversations\/[^/]+\/resolution$/.test(pathname)&&route.request().method()==='PATCH'){
     let body={}
     try{body=route.request().postDataJSON()||{}}catch{}
     const match=pathname.match(/\/conversations\/([^/]+)\/resolution$/)
     const conversationId=match?decodeURIComponent(match[1]):''
     const target=contactsList.find(c=>c.id===conversationId||c.conversation_id===conversationId)
     const resolved=Boolean(body.resolved)
     if(target)target.resolved=resolved
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({id:conversationId,resolved,resolved_at:resolved?now:undefined})})
   }
   else if(/\/conversations\/[^/]+\/messages\/[^/]+\/secret$/.test(pathname)&&route.request().method()==='POST'){
     const parts=pathname.split('/')
     const msgId=parts[parts.length-2]
     const target=fixtureMessages.find(m=>m.uuid===msgId||String(m.id)===msgId)
     if(!target||!target.secret_input)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'secret prompt not found'})})
     target.secret_input={...target.secret_input,submitted:true}
     fixtureMessages.push(message('secret-confirmed','✓ **Konektor MCP Terhubung:** **Tebar MCP** dengan 4 tools aktif siap digunakan.',{author_type:'system',author_id:'cuan_secret',author_name:'Cuan',is_internal:true}))
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'ok',submitted:true})})
   }
   else if(/\/conversations\/[^/]+\/messages\/[^/]+\/mcp-input\/open-url$/.test(pathname)&&route.request().method()==='POST'){
     const body=route.request().postDataJSON()||{}
     if(body.request_id!=='authorize')return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'MCP URL request not found'})})
     data={url:'https://login.provider.example/connect?state=fixture-only'}
   }
   else if(/\/conversations\/[^/]+\/messages\/[^/]+\/mcp-input$/.test(pathname)&&route.request().method()==='POST'){
     const msgId=pathname.split('/').at(-2)
     const target=fixtureMessages.find(m=>m.uuid===msgId||String(m.id)===msgId)
     if(!target||!target.mcp_input)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'MCP input prompt not found'})})
     target.mcp_input={...target.mcp_input,submitted:true}
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'completed',submitted:true})})
   }
   else if(/\/conversations\/[^/]+\/messages\/[^/]+$/.test(pathname)&&route.request().method()==='PATCH'){
     const msgId=pathname.split('/').pop()
     let body={}
     try{body=route.request().postDataJSON()||{}}catch{}
     const newText=(body?.content||body?.message||'').trim()
     const target=fixtureMessages.find(m=>m.uuid===msgId||String(m.id)===msgId)
     if(!target)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'message not found'})})
     target.content=newText
     target.message=newText
     target.updated_at=new Date(Date.parse(now)+60000).toISOString()
     target.edited=true
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(target)})
   }
   else if(/\/conversations\/[^/]+\/messages\/[^/]+$/.test(pathname)&&route.request().method()==='DELETE'){
     const msgId=pathname.split('/').pop()
     const idx=fixtureMessages.findIndex(m=>m.uuid===msgId||String(m.id)===msgId)
     if(idx<0)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'message not found'})})
     fixtureMessages.splice(idx,1)
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'deleted',id:msgId})})
   }
   else if(pathname.endsWith('/messages')){
     const match=pathname.match(/\/conversations\/([^/]+)\/messages/)
     const reqId=match?match[1]:null
     const matchedContact=reqId?(contactsList.find(c=>c.id===reqId||c.conversation_id===reqId)||contact):contact
     const activeRequests=reqId==='c-agent'?[{request_id:'req-typing-dots',message_id:'source',agent_id:'agent_cuan',state:'running',created_at:now,started_at:now,steps:[]},answeredByFixtureRequest]:[]
     const convSnap=conversationSnapshotFor(reqId,activeRequests)
     data={messages:convSnap.messages,tasks:convSnap.tasks,contact:matchedContact,requests:convSnap.requests}
   }
   else if(pathname==='/api/v1/tasks'&&new URL(route.request().url()).searchParams.get('search')===projectTerminalTask.title){
    const tasks=projectTerminalCreated?[projectTerminalTask]:[]
    data={tasks,total:tasks.length,scope_total:tasks.length,page:1,page_size:20,counts:{}}
   }
   else if(pathname==='/api/v1/tasks'&&route.request().method()==='POST'&&route.request().postDataJSON()?.title===projectTerminalTask.title){
    projectTerminalCreated=true
    data=projectTerminalTask
   }
   else if(pathname.match(/^\/api\/v1\/tasks\/[^/]+\/refresh-state$/)&&route.request().method()==='GET'){
    const taskId=decodeURIComponent(pathname.split('/').at(-2))
    taskRefreshStateRequests.push(taskId)
    const task=taskId==='work'
      ? (workTaskOverride|| (sessionStatus==='running'?fixtureTask:{...fixtureTask,status:'review',latest_attempt:{...attempt,status:'succeeded',finished_at:now},attempts:[{...attempt,status:'succeeded',finished_at:now}]}))
      : taskId===projectTerminalTask.id?{...projectTerminalTask,status:'doing',latest_attempt:projectTerminalAttempt}
      : taskId===interruptedTerminalId?{...projectTerminalTask,id:interruptedTerminalId,status:'cancelled',latest_attempt:interruptedTerminalAttempt}
      : taskId==='term-website'?{id:'term-website',status:'doing',updated_at:now,latest_attempt:{id:'att-website',status:'running'}}
      : taskId==='term-backend'?{id:'term-backend',status:'doing',updated_at:now,latest_attempt:{id:'att-backend',status:'running'}}
      : allTasks.find(item=>item.id===taskId)
    data=task?{task_id:taskId,updated_at:task.updated_at||now,status:task.status,latest_attempt_id:task.latest_attempt?.id,latest_attempt_status:task.latest_attempt?.status,activity_count:task.activities?.length??(taskId==='work'?fixtureTask.activities.length:0)}:{error:'Task not found'}
   }
   else if(pathname===`/api/v1/tasks/${projectTerminalTask.id}/run-agent`&&route.request().method()==='POST'){
    data={attempt:projectTerminalAttempt}
   }
   else if(pathname===`/api/v1/tasks/${projectTerminalTask.id}`){
    data={...projectTerminalTask,status:'doing',latest_attempt:projectTerminalAttempt,attempts:[projectTerminalAttempt],activities:[]}
   }
   else if(pathname===`/api/v1/tasks/${interruptedTerminalId}`){
    data={...projectTerminalTask,id:interruptedTerminalId,status:'cancelled',
      latest_attempt:interruptedTerminalAttempt,attempts:[interruptedTerminalAttempt],activities:[]}
   }
   else if(pathname===`/api/v1/tasks/${interruptedTerminalId}/run-agent/history`){
    data={history:[],live_session:interruptedTerminalLive?{
      session_id:interruptedTerminalKey,attempt_id:interruptedTerminalAttempt.id,agent_id:'agent_cuan',started_at:now,
    }:null}
   }
   else if(pathname==='/api/v1/tasks/work'){
    if(page.url().includes('/projects/')&&page.url().includes('/sessions/')&&sessionLoading){sessionLoading=false;await new Promise(resolve=>{releaseSession=resolve})}
    data=workTaskOverride?{...fixtureTask,...workTaskOverride,attempts:[{...attempt,...(workTaskOverride.latest_attempt||{})}]}:(sessionStatus==='running'?fixtureTask:{...fixtureTask,status:'review',latest_attempt:{...attempt,status:'succeeded',finished_at:now},attempts:[{...attempt,status:'succeeded',finished_at:now}]})
   }
   else if(pathname==='/api/v1/tasks/room-only'){
    data={id:'room-only',title:'Tugas dari percakapan',status:'review',priority:'normal',source_room_id:room,created_at:now,updated_at:now,latest_attempt:{...attempt,status:'succeeded',finished_at:now},attempts:[{...attempt,status:'succeeded',finished_at:now}],activities:[]}
   }
   else if(pathname==='/api/v1/tasks/task-review'){
    data={
      id:'task-review',title:'Optimasi & Pembersihan Ruang Penyimpanan',status:'review',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:now,updated_at:now,
      latest_attempt:{id:'attempt-review',task_id:'task-review',status:'succeeded',agent_name:'agent_cuan',runner_id:'runner',finished_at:now},
      latest_progress:'Menunggu pemeriksaan',summary:'Pembersihan cache berhasil dieksekusi.',
      attempts:[{id:'attempt-review',task_id:'task-review',status:'succeeded',started_at:now,finished_at:now}],
      activities:[
        {id:'act-1',task_id:'task-review',activity_type:'created',message:'Work created',created_at:now},
        {id:'act-2',task_id:'task-review',activity_type:'agent_report',new_status:'review',message:'Eksekusi selesai, menunggu pemeriksaan',created_at:now}
      ]
    }
   }
   else if(pathname==='/api/v1/tasks/task-done-live'){
    const t0=new Date(Date.parse(now)-25000).toISOString()
    const t1=new Date(Date.parse(now)-20000).toISOString()
    const t2=new Date(Date.parse(now)-15000).toISOString()
    const t3=new Date(Date.parse(now)-10000).toISOString()
    const t4=new Date(Date.parse(now)-5000).toISOString()
    data={
      id:'task-done-live',title:'Investigasi & Perbaiki Pembacaan Lampiran Gambar di Chat',status:'done',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,
      commit_sha:'9c4d3f7466565284dbfa786e6a8c46ac93cab45c',
      created_at:t0,completed_at:now,updated_at:now,
      summary:'Pembacaan lampiran gambar di chat (termasuk jalur coba lagi) sudah diperbaiki dan diverifikasi.',
      complete_note:'Independent verification of commit 9c4d3f7466565284dbfa786e6a8c46ac93cab45c (read-only attempt): ran targeted Go tests which passed in 2.716s (saved in session:targeted_verification_tests.txt). Remaining gap: changes are committed locally at 9c4d3f7466565284dbfa786e6a8c46ac93cab45c and not yet pushed/merged to branch dev.\n\n🚀 Perubahan telah diverifikasi aktif pada rilis live (9c4d3f74).',
      latest_attempt:{id:'att-release',task_id:'task-done-live',kind:'native_release',status:'succeeded',agent_name:'agent_cuan',runner_id:'runner',started_at:t4,finished_at:now},
      attempts:[
        {id:'att-exec',task_id:'task-done-live',kind:'execution',status:'succeeded',attempt_number:1,agent_name:'agent_cuan',runner_id:'runner',started_at:t0,finished_at:t1},
        {id:'att-verify',task_id:'task-done-live',kind:'verification',status:'succeeded',attempt_number:2,agent_name:'agent_cuan',runner_id:'runner',started_at:t2,finished_at:t3},
        {id:'att-release',task_id:'task-done-live',kind:'native_release',status:'succeeded',attempt_number:3,agent_name:'agent_cuan',runner_id:'runner',started_at:t4,finished_at:now},
      ],
      activities:[
        {id:'done-act-1',task_id:'task-done-live',activity_type:'task_created',author:'operator',message:'Task created',created_at:t0},
        {id:'done-act-2',task_id:'task-done-live',attempt_id:'att-verify',activity_type:'runner_verification',author:'runner',message:'go test ./internal/server/... ok in 2.716s',created_at:t3},
        {id:'done-act-3',task_id:'task-done-live',attempt_id:'att-release',activity_type:'deployment_verified',author:'cuan-deploy',message:JSON.stringify({commit:'9c4d3f7466565284dbfa786e6a8c46ac93cab45c'}),created_at:now},
      ]
    }
   }
   else if(pathname==='/api/v1/tasks/term-website'){
    data={
      id:'term-website',title:'Terminal · Website Utama',status:'doing',priority:'normal',project_id:'proj-website',project_name:'Website Utama',created_at:now,updated_at:now,
      latest_attempt:{id:'att-website',task_id:'term-website',status:'running',agent_name:'agent_cuan',runner_id:'local_terminal',attempt_number:1,created_at:now,started_at:now},
      attempts:[{id:'att-website',task_id:'term-website',status:'running',agent_name:'agent_cuan',runner_id:'local_terminal',attempt_number:1,created_at:now,started_at:now}],
      activities:[]
    }
   }
   else if(pathname==='/api/v1/tasks/term-backend'){
    data={
      id:'term-backend',title:'Perbaiki API checkout & sinkronisasi stok',status:'doing',priority:'normal',project_id:'proj-api',project_name:'Backend API',created_at:now,updated_at:now,
      latest_attempt:{id:'att-backend',task_id:'term-backend',status:'running',agent_name:'agent_cuan',runner_id:'runner',attempt_number:1,created_at:now,started_at:now},
      attempts:[{id:'att-backend',task_id:'term-backend',status:'running',agent_name:'agent_cuan',runner_id:'runner',attempt_number:1,created_at:now,started_at:now}],
      activities:[]
    }
   }
   else if(pathname==='/api/v1/terminal/sessions'){
    data={sessions:activeTerminalSessionsFixture,count:activeTerminalSessionsFixture.length}
   }
   else if(pathname.endsWith('/run-agent/history')){
    const liveAttemptId=pathname.includes('/term-website/')?'att-website':pathname.includes('/term-backend/')?'att-backend':'attempt'
    data={history:[],live_session:sessionStatus==='running'?{session_id:'fixture-session',attempt_id:liveAttemptId,agent_id:'agent_cuan',started_at:now,read_only:terminalReadOnly}:null}
   }
   else if(pathname.endsWith('/logs'))data={logs:[{id:1,line:'Isolated terminal fixture output',stream:'stdout',logged_at:now}]}
   else if(pathname==='/api/v1/agents/agent_cuan'&&route.request().method()==='PATCH'){
    assistantName=route.request().postDataJSON().name
    data={agent:{...agents[0],name:assistantName}}
   }
   else if(pathname.includes('/agents'))data=pathname==='/api/v1/agents'?{agents:[{...agents[0],name:assistantName}]}:agents[0]
   else if(pathname.includes('preferences'))data={items:{}}
   else if(pathname.includes('/chat/attachments/'))return route.fulfill({status:200,contentType:'image/png',body:Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==','base64')})
   else if(pathname==='/api/v1/projects/project'){
    data={id:'project',name:'Website',repo_url:'https://github.com/acme/website.git',default_branch:'main',is_archived:false,
      metadata:{cuan_settings:{goal:'Situs utama',instructions:'',deploy_branch:'main',deploy_script:'',auto_deploy:false,environment:''}},
      updated_at:'2026-01-01T00:00:00Z'}
   }
   // Audit pemeliharaan fixture handlers: real component API shapes.
   else if(pathname==='/api/v1/projects/project/deployments'&&route.request().method()==='GET'){
    const depStep=(id,name,status,summary)=>({id,name,status,summary,duration:'2 dtk',started_at:now,completed_at:now})
    data={project_id:'project',project_name:'Website',branch:'main',domain:'website.example.test',total:3,live_sha:'0a6eef84',
      webhook_url:'https://hooks.example.test/deploy',auto_deploy:true,deploy_branch:'main',deploy_script:'./scripts/deploy.sh',
      deployments:[
        {id:'dep-success',project_id:'project',commit_sha:'0a6eef84e753b2d02be329a0c6f9d909db7b4d93',short_sha:'0a6eef84',commit_message:'fix(queue): unblock stranded launches',branch:'main',status:'success',trigger_source:'auto_deploy',trigger_author:'Cuan',duration_seconds:42,duration:'42 dtk',started_at:now,completed_at:now,relative_time:'baru saja',steps:[depStep('s1','Checkout','success','Kode diterima'),depStep('s2','Build','success','Aset dibangun'),depStep('s3','Health','success','Endpoint sehat')]},
        {id:'dep-building',project_id:'project',commit_sha:'3e95664e7f3c67baf403f4ced9a48d192f497f47',short_sha:'3e95664e',commit_message:'fix(pool): vision fallbacks',branch:'main',status:'building',trigger_source:'git_push',trigger_author:'Buchin',duration_seconds:9,duration:'9 dtk',started_at:now,relative_time:'baru saja',steps:[depStep('s1','Checkout','success','Kode diterima'),depStep('s2','Build','building','Sedang dibangun')]},
        {id:'dep-failed',project_id:'project',commit_sha:'06c87cff986dfbc461c74cdfb041142d6898b6b3',short_sha:'06c87cff',commit_message:'fix(media): deep-link resolve',branch:'main',status:'failed',trigger_source:'manual',trigger_author:'Buchin',duration_seconds:18,duration:'18 dtk',started_at:now,completed_at:now,error_message:'Build gagal pada tahap Build.',relative_time:'1 jam lalu',steps:[depStep('s1','Checkout','success','Kode diterima'),depStep('s2','Build','failed','Build gagal')]},
      ]}
   }
   else if(pathname==='/api/v1/contacts/broadcast/tags'){
    data={tags:[{tag:'pelanggan-website',count:12},{tag:'prospek',count:5}]}
   }
   else if(pathname==='/api/v1/contacts/broadcast/history'){
    data={broadcasts:[{id:'bc-fix-1',idempotency_key:'audit-fixture-1',subject:'Pembaruan layanan website',content:'Halo, layanan website diperbarui malam ini.',tags:['pelanggan-website'],total_recipients:12,sent_count:11,failed_count:1,status:'partial',message:'Selesai dengan 1 kegagalan',created_at:now,updated_at:now}]}
   }
   else if(pathname==='/api/v1/contacts/broadcast/audience'&&route.request().method()==='POST'){
    data={total_unique:17,crm_count:12,custom_count:5,recipients:[
      {email:'pelanggan@example.test',name:'Pelanggan Website',source:'crm',tags:['pelanggan-website']},
      {email:'prospek@example.test',name:'Prospek',source:'custom'},
    ]}
   }
   else if(pathname==='/api/v1/contacts'&&route.request().method()==='GET'){
    data={contacts:contactsList.map(c=>({id:c.id,name:c.name,email:c.email,type:c.type,product:c.project_name||'Website',conversation_id:c.conversation_id||c.id,tags:[],created_at:now,updated_at:now,last_message:c.last_message}))}
   }
   else if(pathname==='/api/v1/tasks/work/run-agent/history'){
    data={history:[{session_id:'fixture-session',attempt_id:'attempt',status:'running'}],live_session:null}
   }
   else if(pathname==='/api/projects/project/alert-channels'){
    data={channels:[{id:'alc_fixture',project_id:'project',type:'telegram',name:'Telegram',is_active:true,
      masked_config:{bot_token:'1234***89',chat_id:'-100123'},created_at:now,updated_at:now}],count:1}
   }
   else if(pathname==='/api/v1/extensions'){
    data={api_version:1,installation:'trusted build-time extensions',extensions:[
      {manifest:{id:'cuan.notify',name:'Notifikasi task & deploy',version:'1.0.0',api_version:1,capabilities:[]},enabled:true,error:''}
    ]}
   }
   else if(/^\/api\/(v1\/)?extensions\/cuan\.notify$/.test(pathname)&&route.request().method()==='PUT'){
    let body={}
    try{body=route.request().postDataJSON()||{}}catch{}
    data={extension_id:'cuan.notify',project_id:body.project_id||'',enabled:Boolean(body.enabled)}
   }
   else if(/^\/api\/(v1\/)?projects\/project\/alert-channels$/.test(pathname)&&route.request().method()==='POST'){
    return route.fulfill({status:201,contentType:'application/json',body:JSON.stringify({id:'alc_new',project_id:'project',type:'webhook',name:'Webhook',is_active:true,masked_config:{webhook_url:'https://hooks.example.test/***'}})})
   }
   else if(/^\/api\/(v1\/)?alert-channels\/[^/]+\/test$/.test(pathname))return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({success:true,message:'test alert sent successfully'})})
   else if(/^\/api\/(v1\/)?alert-channels\/[^/]+$/.test(pathname)&&route.request().method()==='DELETE')return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({success:true})})
   else if(pathname==='/api/v1/studio/goals'&&route.request().method()==='POST'){
    try{lastStudioGoalPayload=route.request().postDataJSON()}catch{}
    return route.fulfill({status:202,contentType:'application/json',body:JSON.stringify({conversation_id:'conv-studio-1',status:'accepted'})})
   }
   else if(pathname.endsWith('/projects'))data={projects:[]}
   else if(pathname.endsWith('/canned-responses')){
    const q=(new URL(route.request().url()).searchParams.get('q')||'').trim().toLowerCase()
    const filtered=q?fixtureCannedResponses.filter(c=>c.shortcut.toLowerCase().includes(q)||c.title.toLowerCase().includes(q)||c.content.toLowerCase().includes(q)):fixtureCannedResponses
    return route.fulfill({status:200,contentType:'application/json',headers:{'Cache-Control':'no-store'},body:JSON.stringify({canned_responses:filtered,total:filtered.length})})
   }
   else if(pathname.includes('/email')&&route.request().method()==='POST')return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'success',email_id:'re_mock_fixture_123',delivery_status:'sent',recipient:'customer@example.test',message:'Email balasan berhasil dikirim'})})
   else if(pathname.endsWith('/cancel')&&route.request().method()==='POST')return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'cancelled'})})
   else if(pathname.endsWith('/files')&&route.request().method()==='POST')return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({files:[{filename:'screenshot.png',path:'./screenshot.png',size:2048}]})})
   else if(pathname.endsWith('/tasks'))data={tasks:allTasks}
   else if(pathname.endsWith('/stream')||pathname.endsWith('/events')){
    const sseMatch=pathname.match(/\/conversations\/([^/]+)\//)
    const sseConvId=sseMatch?sseMatch[1]:null
    const sseRequests=sseConvId==='c-agent'?[{request_id:'req-typing-dots',message_id:'source',agent_id:'agent_cuan',state:'running',created_at:now,started_at:now,steps:[]},answeredByFixtureRequest]:[]
    const convSnap=conversationSnapshotFor(sseConvId,sseRequests)
    const snap={messages:convSnap.messages,tasks:convSnap.tasks,requests:convSnap.requests,system_notices:[{id:'system-notice-1',message:'Sistem baru saja diperbarui. Pekerjaan Anda tersimpan aman dan dilanjutkan secara otomatis...',created_at:now}]}
    return route.fulfill({status:200,contentType:'text/event-stream',body:`event: snapshot\ndata: ${JSON.stringify(snap)}\n\n`})
   }
   return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(data)})
  }
  await page.route('**/api/**',handleApiRoute)
  async function verifyProjectTerminalFirstOpen(){
   await page.goto(new URL('/projects/project/deployments',origin).href,{waitUntil:'domcontentloaded'})
   const projectTerminalTrigger=page.getByRole('button',{name:/Open terminal for this project|Buka terminal untuk proyek ini/i}).last()
   await projectTerminalTrigger.click()
   await page.waitForURL(url=>url.pathname===`/projects/project/tasks/${projectTerminalTask.id}/sessions/${projectTerminalAttempt.id}`)
   assert.ok(projectTerminalCreated,'Clicking the project terminal must exercise task creation')
   const projectBootLoader=page.locator('[data-terminal-booting]')
   await projectBootLoader.waitFor({state:'visible'})
   // The first cold socket closes, the second can handshake without paint,
   // then the terminal waits 8 seconds before replaying. A 16 second wall
   // budget made this assertion race loaded browser hosts before that third
   // dial ran; keep the same recovery assertion with room for delayed timers.
   for(let waited=0;!releaseProjectTerminalOutput&&waited<30000;waited+=100)await page.waitForTimeout(100)
   assert.equal(projectTerminalDials.length,3,'Project terminal must retry a connected socket that never painted')
   assert.ok(projectTerminalDials.slice(1).every(url=>!url.searchParams.has('skip_seed')),'Cold retries must request the initial TUI output')
   await page.locator('.xterm-helper-textarea:not([readonly])').waitFor({state:'attached'})
   assert.ok(await projectBootLoader.isVisible(),'A handshake alone must not reveal an empty terminal')
   await page.screenshot({path:path.join(output,`project-terminal-preparing-${width}.png`)})
   releaseProjectTerminalOutput()
   await page.locator('.xterm-screen').getByText('Project terminal ready').waitFor({state:'visible'})
   await projectBootLoader.waitFor({state:'detached'})
   await page.screenshot({path:path.join(output,`project-terminal-first-open-${width}.png`)})
   assert.deepEqual(errors,[],'Project terminal must mount without browser errors')
   checks.push({width,project_terminal_first_open:true})
  }
  if(projectTerminalOnly){
   await verifyProjectTerminalFirstOpen()
   await context.close()
   await browser.close()
   browser=null
   continue
  }
  if(schedulesOnly||shouldCapture(path.join(output,`schedules-${width}.png`))){
   await page.goto(new URL('/fixture-schedules',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByText('Ringkasan mingguan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Periksa Inbox dukungan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Laporan bulanan',{exact:true}).waitFor({state:'visible'})
   for(const label of ['Berhasil','Gagal','Dijeda'])await page.locator(`[data-status-dot][title="${label}"]`).waitFor({state:'visible'})
   assert.equal(await page.getByText(/Jalan berikutnya:.*mnt/).count(),2,'Only active routines show a next run')
   await page.screenshot({path:path.join(output,`schedules-${width}.png`)})
   checks.push({width,schedules_status_and_countdown:true})
   if(schedulesOnly){
    await context.close()
    await browser.close()
    browser=null
    continue
   }
  }
  const verifyResolutionApproval=async()=>{
    resolutionSceneActive=true
    resolutionRequested=false
    resolutionApproved=false
    await page.goto(new URL('/inbox/c-agent',origin).href,{waitUntil:'domcontentloaded'})
    await page.locator('[data-message-id="resolve-original-approval"]').waitFor({state:'visible'})
    const approval=page.locator('[data-message-id="resolve-room-proposal"] [data-testid="approval-card"][data-status="pending"]')
    const composer=page.locator('[data-primary-composer]')
    await composer.fill(`/verifikasi-arsip ${resolutionTaskID}`)
    assert.equal(await approval.count(),0)
    const [response]=await Promise.all([
      page.waitForResponse(res=>res.request().method()==='POST'&&new URL(res.url()).pathname.endsWith('/conversations/c-agent/messages')),
      page.getByRole('button',{name:/Kirim pesan|Send message/i}).click(),
    ])
    const requested=response.request()
    assert.equal(requested.postDataJSON().message,`/verifikasi-arsip ${resolutionTaskID}`)
    assert.equal(requested.postDataJSON().approve_message_id,undefined)
    await page.reload({waitUntil:'domcontentloaded'})
    const scope=approval.getByTestId('approval-card-action-note')
    await scope.waitFor({state:'visible'})
    assert.equal(await scope.textContent(),resolutionTaskNote)
    assert.ok(await scope.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Authorized room IDs must fit inside the approval card')
    const details=approval.getByTestId('approval-card-toggle-plan')
    if(await details.count())await details.click()
    await approval.getByText('Status arsip setiap room terverifikasi.',{exact:false}).waitFor({state:'visible'})
    for(const id of resolveApprovalRoomIDs){
     await approval.getByText(id,{exact:false}).waitFor({state:'visible'})
    }
    const approve=approval.getByRole('button',{name:'Setuju & Verifikasi'})
    await approve.waitFor({state:'visible'})
    await approval.scrollIntoViewIfNeeded()
    await page.screenshot({path:path.join(output,`inbox-resolution-approval-${width}.png`)})
    const [submitted]=await Promise.all([
      page.waitForRequest(req=>req.method()==='POST'&&new URL(req.url()).pathname.endsWith('/conversations/c-agent/messages')),
      approve.click(),
    ])
    assert.equal(submitted.postDataJSON().approve_message_id,'resolve-room-proposal')
    assert.equal(submitted.postDataJSON().request_id,resolveApprovalRequestID)
    assert.equal(submitted.postDataJSON().plan_action,undefined)
    await page.reload({waitUntil:'domcontentloaded'})
    const result=page.locator('[data-message-id="resolve-room-receipt"]')
    await result.getByText('2 dari 2 percakapan terverifikasi terarsip.').waitFor({state:'visible'})
    await result.getByText('Task terkait sudah tuntas. Riwayat percobaan tetap tersimpan.').waitFor({state:'visible'})
    assert.equal(await page.locator('[data-message-id="resolve-room-proposal"] [data-testid="approval-card"][data-status="pending"]').count(),0)
    await result.scrollIntoViewIfNeeded()
    await page.screenshot({path:path.join(output,`inbox-resolution-result-${width}.png`)})
    resolutionSceneActive=false
  }
  if(resolutionApprovalOnly){
   await verifyResolutionApproval()
   assert.deepEqual(errors,[],'Inbox resolution approval must render without browser errors')
   checks.push({width,inbox_resolution_approval:true})
   await context.close()
   await browser.close()
   browser=null
   continue
  }
  let terminalBox=null,box=null,menuMetrics=null
  if(wantsArea('inbox')&&!inboxTerminalOnly){
  await page.goto(new URL('/inbox/work-fixture?contacts-refresh-fixture=1',origin).href,{waitUntil:'domcontentloaded'})
  const refreshCount=page.getByTestId('contacts-refresh-count')
  try{
   await refreshCount.waitFor({state:'visible',timeout:setupTimeoutMs})
  }catch(error){
   console.log(JSON.stringify({contactRefreshErrors:errors,contactRefreshBody:(await page.locator('body').innerText()).slice(0,1800)}))
   throw error
  }
  assert.equal(await refreshCount.textContent(),'0','the polling schedule must not trigger a duplicate immediate load')
  assert.deepEqual(await page.evaluate(()=>window.__cuanContactRefreshIntervals),[15000],'Inbox contacts use one 15-second refresh interval')
  await page.evaluate(()=>{
   window.dispatchEvent(new Event('focus'))
   document.dispatchEvent(new Event('visibilitychange'))
  })
  await page.waitForFunction(()=>document.querySelector('[data-testid="contacts-refresh-count"]')?.textContent==='1',null,{timeout:setupTimeoutMs})
  assert.equal(await refreshCount.textContent(),'1','simultaneous focus and visibility events coalesce into one refresh')
  await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
  await page.waitForFunction(()=>document.querySelector('[data-testid="contacts-refresh-count"]')?.textContent==='2',null,{timeout:setupTimeoutMs})
  checks.push({width,inbox_contact_refresh_single_schedule:true,focus_and_visibility_refresh:true})
  await page.goto(new URL('/inbox/work-fixture',origin).href,{waitUntil:'domcontentloaded'})
  await page.evaluate(dark=>document.documentElement.classList.toggle('dark',dark),width===1920)
  if(process.env.CUAN_MCP_INPUT_ONLY==='1'){
    const promptRow=page.locator('[data-message-id="mcp-input-prompt"]')
    await promptRow.waitFor({state:'visible',timeout:setupTimeoutMs})
    await promptRow.scrollIntoViewIfNeeded()
    const card=promptRow.locator('[data-testid="mcp-input-card"]')
    await card.waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`mcp-input-pending-${width}.png`)})
    await card.locator('[data-testid="mcp-input-format"]').selectOption('Markdown')
    await card.locator('[data-testid="mcp-input-destination"]').fill('halaman utama')
    await card.locator('[data-testid="mcp-input-submit"]').click()
    await card.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`mcp-input-submitted-${width}.png`)})
    const urlRow=page.locator('[data-message-id="mcp-url-input-prompt"]')
    await urlRow.waitFor({state:'visible',timeout:setupTimeoutMs})
    await urlRow.evaluate(el=>el.scrollIntoView({block:'start',behavior:'instant'}))
    const urlCard=urlRow.locator('[data-testid="mcp-input-card"]')
    await page.screenshot({path:path.join(output,`mcp-input-url-pending-${width}.png`)})
    const [providerPage]=await Promise.all([page.waitForEvent('popup'),urlCard.getByRole('button',{name:'Buka situs provider'}).click()])
    await providerPage.getByText('Authorization complete.').waitFor({state:'visible',timeout:setupTimeoutMs})
    await providerPage.close()
    await urlCard.getByRole('button',{name:'Saya sudah selesai'}).click()
    await urlCard.locator('[data-testid="mcp-input-submit"]').click()
    await urlCard.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`mcp-input-url-submitted-${width}.png`)})
    assert.deepEqual(errors,[],`MCP input card must render without browser exceptions at ${width}px`)
    checks.push({width,mcp_input_pending:true,mcp_input_url_flow:true,mcp_input_submission:true})
    await context.close()
    await browser.close()
    browser=null
    continue
  }
  // Concrete user-requested deliverables (5 published URLs) must be immediately
  // visible in the completion bubble without clipping behind "Baca selengkapnya".
  {
    const deliverableBubble=page.locator('[data-message-id="completion-deliverables"]').first()
    await deliverableBubble.scrollIntoViewIfNeeded()
    await deliverableBubble.waitFor({state:'visible'})
    const bubbleText=await deliverableBubble.innerText()
    for(const url of [
      'https://www.threads.com/@buchin.co/post/Dgohg6AGlXC',
      'https://www.linkedin.com/feed/update/urn:li:share:7535554131747581952/',
      'https://www.instagram.com/p/DgohhJHGjAZ/',
      'https://www.facebook.com/1781673193962518/posts/1789046699891834',
      'https://www.tiktok.com/@curhat.co/video/7716407404111400213',
    ]){
      assert.ok(bubbleText.includes(url),`Completion bubble must visibly render deliverable URL ${url} at ${width}px`)
    }
    const readMoreCount=await deliverableBubble.locator('button:has-text("Baca selengkapnya"), button:has-text("Read more")').count()
    assert.equal(readMoreCount,0,`5-URL completion bubble must not clip deliverables behind Read more at ${width}px`)
    assert.ok(await deliverableBubble.evaluate(el=>el.scrollWidth<=el.clientWidth+1),`Deliverable completion bubble must not overflow horizontally at ${width}px`)
    await page.screenshot({path:path.join(output,`completion-deliverables-${width}.png`)})
  }
  // Progressive disclosure of a completion report: result summary stays visible,
  // technical evidence stays collapsed until opened, and nothing overflows.
  {
    const details=page.locator('[data-testid="chat-technical-details"]').last()
    await details.scrollIntoViewIfNeeded()
    await details.waitFor({state:'visible'})
    assert.equal(await details.getAttribute('data-open'),'false','Technical details must start collapsed')
    assert.equal(await details.locator('[data-testid="chat-technical-body"]').count(),0,'Collapsed details must not render evidence body')
    const toggle=details.locator('[data-testid="chat-technical-toggle"]')
    const collapsedText=await toggle.innerText()
    assert.ok(collapsedText.includes('Detail teknis'),'Collapsed row must label the technical details')
    assert.ok(collapsedText.includes('655455f'),'Collapsed row must show the short commit id')
    const reportBubble=details.locator('xpath=ancestor::*[contains(@class,"chat-markdown")][1]')
    assert.ok((await reportBubble.innerText()).includes('Audit read-only selesai'),'Result summary must stay visible above collapsed details')
    assert.ok(await details.evaluate(el=>el.scrollWidth<=el.clientWidth+1),`Collapsed technical details must not overflow at ${width}px`)
    await page.screenshot({path:path.join(output,`chat-technical-collapsed-${width}.png`)})
    await toggle.click()
    assert.equal(await details.getAttribute('data-open'),'true','Technical details must open on click')
    const body=details.locator('[data-testid="chat-technical-body"]')
    await body.waitFor({state:'visible'})
    const bodyText=(await body.innerText()).toLowerCase()
    for(const expected of ['commit','cek & tes','file','catatan verifikasi','go test ./internal/diagnostics/...','internal/diagnostics/mcp.go','migrations/000044_chat_and_task_query_indexes.up.sql','655455f']){
      assert.ok(bodyText.includes(expected),`Expanded details must show ${JSON.stringify(expected)} at ${width}px`)
    }
    assert.equal(await body.locator('code').first().getAttribute('title'),'655455ff7f27121509b82572007486b04f773391','Full commit id must stay available on the short id')
    assert.ok(await details.evaluate(el=>el.scrollWidth<=el.clientWidth+1),`Expanded technical details must not overflow at ${width}px`)
    assert.ok(await body.evaluate(el=>{
      for(let p=el.parentElement;p&&!p.classList.contains('inbox-message-list');p=p.parentElement){
        if(p.style.maxHeight&&getComputedStyle(p).overflow==='hidden')return false
      }
      return true
    }),`Expanded technical details must not be clipped by the bubble preview at ${width}px`)
    await body.locator('section').last().scrollIntoViewIfNeeded()
    await page.screenshot({path:path.join(output,`chat-technical-expanded-${width}.png`)})
    await toggle.click()
    assert.equal(await details.getAttribute('data-open'),'false','Technical details must close again')
  }
  // Historical archive report headings (Rekap/Ringkasan/Daftar/Ikhtisar/
  // Summary/Summary of work), the canonical heading without envelope, and
  // the live producer envelope in every state ("Agent report: <state>"
  // + Progress text + canonical heading) must render through the
  // report-summary path — the parsed report summary plus its details
  // opener — exactly once, not as plain chat text, at both widths.
  {
    for (const archiveId of ['report-archive-rekap', 'report-archive-ringkasan', 'report-archive-daftar', 'report-archive-ikhtisar', 'report-archive-summary', 'report-archive-summary-of-work', 'report-canonical-bare', 'report-agent-envelope', 'report-agent-long-progress', 'report-agent-final-done', 'report-agent-final-blocked', 'report-agent-final-progress']) {
      const archiveBubble = page.locator(`[data-message-id="${archiveId}"]`).first()
      await archiveBubble.scrollIntoViewIfNeeded()
      await archiveBubble.waitFor({ state: 'visible' })
      const archiveSummary = archiveBubble.locator('[data-testid="chat-review-summary"]')
      assert.equal(await archiveSummary.count(), 1, `${archiveId} must render as a parsed report card at ${width}px`)
      // The review-state summary explains the historical review; other
      // envelope states present their own status line, so only require the
      // summary to be non-empty for them (the details opener below is the
      // common structural proof).
      if (archiveId !== 'report-agent-final-done' && archiveId !== 'report-agent-final-blocked' && archiveId !== 'report-agent-final-progress') {
        assert.ok((await archiveSummary.innerText()).includes('Pemeriksaan ini'), `${archiveId} summary must explain the historical review at ${width}px`)
      }
      const detailsButton = archiveSummary.locator('button')
      assert.ok((await detailsButton.innerText()).includes('Rincian pemeriksaan'), `${archiveId} must keep the calm details opener at ${width}px`)
      assert.ok(await archiveBubble.evaluate(el => el.scrollWidth <= el.clientWidth + 1), `${archiveId} must not overflow horizontally at ${width}px`)
      await page.screenshot({ path: path.join(output, `${archiveId}-${width}.png`) })
    }
    // Negatives stay plain chat: classification must never widen into a
    // substring search. Ordinary chat, a mid-sentence report-word mention,
    // and the free-form "Laporan Penjualan" title render zero report
    // cards (and no overflow), with their text still visible as chat.
    for (const negativeId of ['report-negative-chat', 'report-negative-mention', 'report-negative-freedom-title']) {
      const negativeBubble = page.locator(`[data-message-id="${negativeId}"]`).first()
      await negativeBubble.scrollIntoViewIfNeeded()
      await negativeBubble.waitFor({ state: 'visible' })
      assert.equal(await negativeBubble.locator('[data-testid="chat-review-summary"]').count(), 0, `${negativeId} must stay plain chat (no report card) at ${width}px`)
      assert.ok((await negativeBubble.innerText()).trim().length > 0, `${negativeId} text must stay visible as chat at ${width}px`)
      assert.ok(await negativeBubble.evaluate(el => el.scrollWidth <= el.clientWidth + 1), `${negativeId} must not overflow horizontally at ${width}px`)
      await page.screenshot({ path: path.join(output, `${negativeId}-${width}.png`) })
    }
  }
  // Verify unified calm navigation styling (Things 3 & Bear Notes)
  if(width===390){
    const bottomNav = page.locator('nav.bottom-navigation')
    await bottomNav.waitFor({ state: 'visible' })
    const activeBottomInbox = bottomNav.locator('[data-testid="bottom-nav-inbox"][aria-current="page"]')
    await activeBottomInbox.waitFor({ state: 'visible' })
    const inactiveBottomProjects = bottomNav.locator('[data-testid="bottom-nav-projects"]')
    await inactiveBottomProjects.waitFor({ state: 'visible' })
    assert.equal(await inactiveBottomProjects.getAttribute('aria-current'), null, 'Mobile projects must be inactive')
    await bottomNav.screenshot({ path: path.join(output, 'mobile-navigation-active-inbox.png') })
    await inactiveBottomProjects.hover()
    await page.waitForTimeout(100)
    await bottomNav.screenshot({ path: path.join(output, 'mobile-navigation-hover.png') })
  }
  if(width>=1200){
    const desktopNav = page.locator('nav.primary-navigation')
    await desktopNav.waitFor({ state: 'visible' })
    const activeInbox = desktopNav.locator('.nav-action[aria-current="page"]')
    await activeInbox.waitFor({ state: 'visible' })
    assert.equal(await activeInbox.getAttribute('data-nav-tone'), 'inbox', 'Active nav item must be inbox')
    assert.equal(await desktopNav.locator('.nav-action[data-nav-tone="tasks"]').count(), 0, 'Tasks must be removed from desktop primary navigation')
    assert.equal(await desktopNav.locator('[data-testid="nav-group-manage"]').count(), 0, 'Manage/KELOLA group must be removed from desktop sidebar')
    assert.equal(await desktopNav.locator('[data-testid="nav-group-main"] .nav-action').count(), 5, 'Desktop main nav group must focus on 5 daily work items (New work, Inbox, Projects, Contacts, Media)')
    assert.equal(await desktopNav.locator('.nav-action[data-nav-tone="media"]').count(), 1, 'Desktop sidebar must render the Media item after Contacts')
    assert.equal(await desktopNav.locator('.sidebar-account').count(), 0, 'Desktop sidebar must not render NavUser profile card')
    const footerSettings = desktopNav.locator('> .border-t .nav-action[data-nav-tone="settings"]')
    await footerSettings.waitFor({ state: 'visible' })
    const navText = (await desktopNav.innerText()).toUpperCase()
    assert.ok(!navText.includes('KELOLA') && !navText.includes('MANAGE'), 'Desktop sidebar must not render KELOLA/Manage label')
    const inactiveProjects = desktopNav.locator('.nav-action[data-nav-tone="projects"]')
    await inactiveProjects.waitFor({ state: 'visible' })
    assert.equal(await inactiveProjects.getAttribute('aria-current'), null, 'Projects must be inactive')
    await desktopNav.screenshot({ path: path.join(output, 'desktop-navigation-active-inbox.png') })
    await inactiveProjects.hover()
    await page.waitForTimeout(100)
    await desktopNav.screenshot({ path: path.join(output, 'desktop-navigation-hover.png') })
    const collapseAction = desktopNav.locator('.sidebar-collapse.icon-action')
    await collapseAction.waitFor({ state: 'visible' })
    const collapseRest = await collapseAction.evaluate((el) => {
      const s = getComputedStyle(el)
      const svg = el.querySelector('svg')
      const r = el.getBoundingClientRect()
      return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', x: r.x, width: r.width, height: r.height }
    })
    assert.equal(collapseRest.bg, 'rgba(0, 0, 0, 0)', '.icon-action must have transparent background at rest')
    await collapseAction.hover()
    await page.waitForTimeout(180)
    const collapseHover = await collapseAction.evaluate((el) => {
      const s = getComputedStyle(el)
      const svg = el.querySelector('svg')
      const r = el.getBoundingClientRect()
      return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', x: r.x, width: r.width, height: r.height }
    })
    assert.equal(collapseHover.bg, 'rgba(0, 0, 0, 0)', '.icon-action must not show gray background on hover')
    assert.notEqual(collapseHover.color, collapseRest.color, '.icon-action contrast must increase on hover')
    assert.equal(collapseHover.strokeWidth, collapseRest.strokeWidth, `.icon-action stroke-width must stay uniform on hover (rest=${collapseRest.strokeWidth}, hover=${collapseHover.strokeWidth})`)
    assert.equal(collapseHover.x, collapseRest.x, '.icon-action must not shift horizontally on hover')
    assert.equal(collapseHover.width, collapseRest.width, '.icon-action width must not change on hover')
    await page.mouse.move(0, 0)
  }
  // Verify avatar monograms in Inbox header and contact list
  if(width===390){
    const backBtn=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
    if(await backBtn.count()>0 && await backBtn.isVisible()){
      const backRest=await backBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');const r=el.getBoundingClientRect();return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',x:r.x,width:r.width}})
      assert.equal(backRest.bg,'rgba(0, 0, 0, 0)','Chat chevron back button must have transparent background at rest')
      await backBtn.hover()
      await page.waitForTimeout(180)
      const backHover=await backBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');const r=el.getBoundingClientRect();return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',x:r.x,width:r.width}})
      assert.equal(backHover.bg,'rgba(0, 0, 0, 0)','Chat chevron back button must not show gray background on hover')
      assert.equal(backHover.strokeWidth,backRest.strokeWidth,`Chat chevron back button stroke-width must stay uniform on hover (rest=${backRest.strokeWidth}, hover=${backHover.strokeWidth})`)
      assert.equal(backHover.x,backRest.x,'Chat chevron back button must not shift on hover')
      assert.equal(backHover.width,backRest.width,'Chat chevron back button width must not change on hover')
      await page.mouse.move(0,0)
      await backBtn.click()
      await page.waitForTimeout(300)
      assert.ok(await page.locator('[data-avatar="true"]:has-text("FP")').count()>=1,'Mobile contacts must display FP monogram')
      assert.ok(await page.locator('[data-avatar="true"]:has-text("AZ")').count()>=1,'Mobile contacts must display AZ monogram')
      const inboxList=page.locator('.inbox-list:visible').first()
      await inboxList.waitFor({state:'visible'})
      const tabBar=inboxList.locator('[data-list-tabs]')
      const tabs=tabBar.locator('button[role="tab"]')
      assert.deepEqual(await tabs.allInnerTexts(),['Diskusi','Dikerjakan','Selesai'],'Inbox main tabs must be Diskusi, Dikerjakan, Selesai')
      assert.equal(await tabs.nth(0).getAttribute('aria-selected'),'true','Diskusi must be the default selected tab')
      assert.ok(await tabBar.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Three workflow tabs must fit without horizontal scrolling at 390px')
      await page.screenshot({path:path.join(output,'inbox-mobile-tabbar-clean-390.png')})
      for(const tab of await tabs.all()){
        assert.ok((await tab.boundingBox()).height>=44,'Workflow tab must keep a 44px touch target')
        assert.ok(await tab.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Workflow tab label must not be clipped at 390px')
      }
      // Discussion is the default: idle chats, approval waits and stopped work.
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Biar kami aktifkan")').count()>=1,'Discussion must contain the idle customer chat')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Belum bisa dilanjutkan karena akses repositori")').count()>=1,'Discussion must show the specific blocker in the preview row')
      assert.ok((await inboxList.locator('[data-testid="conversation-item"]:has-text("Perbaiki Login Tertahan") p[title]').getAttribute('title'))?.includes('akses repositori belum tersedia'),'Stopped work preview must retain its full reason for inspection')
      assert.equal(await inboxList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').count(),0,'Discussion must not list queued work')
      const populatedTaskRoom=inboxList.locator('[data-testid="conversation-item"]').filter({hasText:'Task Test Conversation'})
      await populatedTaskRoom.waitFor({state:'visible'})
      assert.equal(await populatedTaskRoom.getByTestId('task-session-actor-badge').textContent(),'@cuan')
      assert.equal(await inboxList.locator('[data-testid="task-session-actor-badge"]:has-text("@qa")').count(),0,'Mobile list must not display legacy @qa actor badge')
      await page.waitForTimeout(300)
      await page.screenshot({path:path.join(output,'inbox-discussion-390.png')})
      // Working: queued, running, review and release.
      await tabs.nth(1).click()
      await page.waitForURL(u => u.searchParams.get('tab') === 'working')
      await page.waitForFunction(() => document.querySelector('.inbox-list [data-list-tabs] button[role="tab"]:nth-child(2)')?.getAttribute('aria-selected') === 'true')
      assert.equal(await tabs.nth(1).getAttribute('aria-selected'),'true','Dikerjakan must be selected after clicking it')
      await inboxList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({state:'visible'})
      assert.ok(await inboxList.locator('[data-avatar="true"]:has-text("WP")').count()>=1,'Working must contain the running conversation')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Sedang dikerjakan")').count()>=1,'Working must show "Sedang dikerjakan" for active running task')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Memeriksa hasil")').count()>=1,'Working must show "Memeriksa hasil" for active substage matching task card')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Siap ditinjau")').count()>=1,'Working must show "Siap ditinjau" for review task')
      const mobileQueuedItem=inboxList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first()
      assert.ok(await mobileQueuedItem.locator('[data-testid="workflow-status-indicator"] svg.lucide-clock3').count()>=1,'Queued item must show neutral clock icon')
      assert.equal(await mobileQueuedItem.locator('circle[stroke-dasharray="2.5 1.5"]').count(),0,'Queued item must not show dashed amber ring')
      const mobileMixedItem=inboxList.locator('[data-testid="conversation-item"]:has-text("Perbaiki Validasi Respons Review")').first()
      assert.ok(await mobileMixedItem.locator(':text("Menunggu antrean")').count()>=1,'Mixed queued+review item must show "Menunggu antrean"')
      assert.ok(await mobileMixedItem.locator('[data-testid="workflow-status-indicator"] svg.lucide-clock3').count()>=1,'Mixed queued+review item must show neutral clock icon')
      assert.equal(await mobileMixedItem.locator('circle[stroke-dasharray="2.5 1.5"]').count(),0,'Mixed queued+review item must not show dashed amber ring')
      assert.equal(await mobileMixedItem.locator('svg.lucide-eye').count(),0,'Mixed queued+review item must not show purple eye icon')
      const mobileReviewItem=inboxList.locator('[data-testid="conversation-item"]:has-text("Peringatan Kapasitas Server")').first()
      assert.ok(await mobileReviewItem.locator(':text("Siap ditinjau")').count()>=1,'Review-only item must show "Siap ditinjau"')
      assert.ok(await mobileReviewItem.locator('[data-testid="workflow-status-indicator"] [data-status-dot="review"]').count()>=1,'Review-only item must show pulsing review StatusDot')
      await page.waitForTimeout(300)
      await page.screenshot({path:path.join(output,'inbox-mobile-tabs-working-390.png')})
      assert.equal(new URL(page.url()).searchParams.get('tab'),'working','Mobile tab switch to Dikerjakan must set ?tab=working')
      // Open a conversation from Dikerjakan and return; ?tab=working must remain.
      await mobileReviewItem.click()
      await page.waitForURL(u => u.pathname.startsWith('/inbox/c-review') && u.searchParams.get('tab') === 'working')
      const mobileBackBtn = page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
      await mobileBackBtn.waitFor({state:'visible'})
      await mobileBackBtn.click()
      await page.waitForURL(u => u.pathname === '/inbox' && u.searchParams.get('tab') === 'working')
      await page.locator('.inbox-list:visible button[role="tab"]:nth-child(2)[aria-selected="true"]').first().waitFor({state:'visible'})
      assert.equal(await tabs.nth(1).getAttribute('aria-selected'),'true','Returning to contacts on mobile must keep Dikerjakan selected')
      // Done: finished work and resolved history.
      await tabs.nth(2).click()
      await page.waitForURL(u => u.searchParams.get('tab') === 'done')
      await page.waitForFunction(() => document.querySelector('.inbox-list [data-list-tabs] button[role="tab"]:nth-child(3)')?.getAttribute('aria-selected') === 'true')
      assert.equal(await tabs.nth(2).getAttribute('aria-selected'),'true','Selesai must be selected after clicking it')
      const autoDoneRow=inboxList.locator('[data-testid="conversation-item"]:has-text("Hasil Pemeriksaan Terbaru")').first()
      await autoDoneRow.waitFor({state:'visible'})
      assert.equal(await inboxList.locator('[data-testid="conversation-item"]:has-text("Kontras Ikon Hover Navbar")').count(),0,'Completed conversation with post-completion feedback must not stay in Selesai')
      assert.equal(await autoDoneRow.locator('[data-testid="unread-micro-dot"]').count(),1,'Auto-completed conversation must stay unread until opened')
      assert.ok(await inboxList.locator('[data-avatar="true"]:has-text("KI")').count()>=1,'Done must contain a conversation whose tasks all finished')
      const sysNoticeItem=inboxList.locator('[data-testid="conversation-item"]:has-text("Rotasi Dinamis Kata Status")').first()
      assert.ok(await sysNoticeItem.count()>=1,'Done must retain resolved history')
      assert.equal(await sysNoticeItem.locator('[data-testid="unread-micro-dot"]').count(),0,'System notice contact must not have unread micro dot')
      // Real completion envelope: the preview must show the result, not the
      // generic "Pekerjaan telah selesai dan…" opener.
      const envelopeRow=inboxList.locator('[data-testid="conversation-item"]:has-text("Rapikan Penanda Unread dan Navigasi Bawah")').first()
      await envelopeRow.waitFor({state:'visible'})
      const envelopePreview=(await envelopeRow.locator('p').last().innerText()).trim()
      assert.ok(envelopePreview.includes('Penanda belum dibaca kini titik bulat halus'),`Completion preview must surface the real result, got ${JSON.stringify(envelopePreview)}`)
      assert.ok(!/Pekerjaan (?:telah|sudah) selesai/.test(envelopePreview),`Completion preview must not leak the generic completion opener, got ${JSON.stringify(envelopePreview)}`)
      assert.ok(!envelopePreview.includes('Ringkasan Hasil'),`Completion preview must not show the result heading, got ${JSON.stringify(envelopePreview)}`)
      assert.ok(!envelopePreview.includes('View work'),`Completion preview must not show the task link, got ${JSON.stringify(envelopePreview)}`)
      // The unread marker is a soft round dot, not a squared black block.
      const envelopeDot=envelopeRow.locator('[data-testid="unread-micro-dot"]')
      assert.equal(await envelopeDot.count(),1,'Completed unread conversation must show the unread dot')
      const dotStyle=await envelopeDot.evaluate(el=>{const s=getComputedStyle(el);return{radius:parseFloat(s.borderRadius),width:el.getBoundingClientRect().width}})
      assert.ok(dotStyle.radius>=dotStyle.width/2-0.5,`Unread dot must render round, got border-radius ${dotStyle.radius}px for ${dotStyle.width}px width`)
      // Only the title carries unread weight; the preview line stays normal.
      const envelopeTitleWeight=await envelopeRow.locator('span.font-bold').first().evaluate(el=>getComputedStyle(el).fontWeight)
      const envelopePreviewWeight=await envelopeRow.locator('p').last().evaluate(el=>getComputedStyle(el).fontWeight)
      assert.ok(Number(envelopeTitleWeight)>=600,`Unread conversation title must stay bold, got ${envelopeTitleWeight}`)
      assert.ok(Number(envelopePreviewWeight)<600,`Unread preview line must stay normal weight, got ${envelopePreviewWeight}`)
      await page.waitForTimeout(300)
      await page.screenshot({path:path.join(output,'inbox-mobile-tabs-done-390.png')})
      // A chat with no tasks becomes Done from the row status control.
      await tabs.nth(0).click()
      await inboxList.locator('[data-testid="conversation-item"]:has-text("Kontras Ikon Hover Navbar")').first().waitFor({state:'visible'})
      const fahmiRow=inboxList.locator('[data-testid="conversation-item"]:has-text("fahmi putra")').first()
      await fahmiRow.waitFor({state:'visible'})
      const resolvedRequest=page.waitForResponse(response=>response.request().method()==='PATCH'&&/\/conversations\/c-fahmi\/resolution$/.test(new URL(response.url()).pathname))
      await fahmiRow.locator('[data-testid="workflow-status-indicator"]').click()
      await resolvedRequest
      await tabs.nth(2).click()
      await page.waitForURL(u => u.searchParams.get('tab') === 'done')
      await page.waitForFunction(() => document.querySelector('.inbox-list [data-list-tabs] button[role="tab"]:nth-child(3)')?.getAttribute('aria-selected') === 'true')
      assert.equal(await tabs.nth(2).getAttribute('aria-selected'),'true','Selesai must stay selected after a manual resolve')
      await inboxList.locator('[data-testid="conversation-item"]:has-text("fahmi putra")').first().waitFor({state:'visible'})
      await page.waitForTimeout(300)
      await page.screenshot({path:path.join(output,'inbox-mobile-tabs-manual-done-390.png')})
      // Verify system lifecycle notice unread prevention:
      const bottomNav = page.locator('nav.bottom-navigation')
      assert.equal(await bottomNav.locator('[data-testid="inbox-unread-badge-bottom"]').count(), 0, 'Mobile bottom nav must not show unread badge for system notices')
      await page.screenshot({path:path.join(output,'inbox-mobile-contacts-390-light.png')})
      await page.evaluate(()=>document.documentElement.classList.add('dark'))
      await page.screenshot({path:path.join(output,'inbox-mobile-contacts-390-dark.png')})
      await page.evaluate(()=>document.documentElement.classList.remove('dark'))
      await page.locator('[data-testid="conversation-item"]:visible').first().click()
      await page.waitForTimeout(300)
    }
    const bottomNav = page.locator('.bottom-navigation')
    await bottomNav.waitFor({ state: 'visible' })
    assert.equal(await bottomNav.locator('[data-testid="bottom-nav-tasks"]').count(), 0, 'Tasks must be removed from mobile bottom navigation')
    const navItems = await page.$$eval('.bottom-navigation > button, .bottom-navigation > div', els =>
      els.map(el => ({
        testId: el.getAttribute('data-testid'),
        label: (el.textContent || '').trim(),
        x: el.getBoundingClientRect().x,
        width: el.getBoundingClientRect().width,
        height: el.getBoundingClientRect().height,
      }))
    )
    assert.equal(navItems.length, 5, 'Bottom navigation must have exactly 5 slots')
    assert.equal(navItems[0].testId, 'bottom-nav-inbox', 'Slot 1 must be Inbox')
    assert.equal(navItems[1].testId, 'bottom-nav-projects', 'Slot 2 must be Projects')
    assert.equal(navItems[2].testId, 'bottom-nav-studio', 'Slot 3 must be New work (+)')
    assert.equal(navItems[3].testId, 'bottom-nav-contacts', 'Slot 4 must be Contacts')
    assert.equal(navItems[4].testId, 'bottom-nav-settings', 'Slot 5 must be Settings')
    assert.deepEqual(navItems.map(i => i.label), ['Inbox', 'Project', 'Kerja baru', 'Kontak', 'Pengaturan'], 'Mobile bottom nav labels must be consistent in Indonesian')
    // Every label must sit on the same baseline: the plus pillar used to use a
    // taller icon slot, which lifted its text above the other four.
    const labelTops = await page.$$eval('.bottom-navigation > button', els =>
      els.map(el => {
        const label = el.querySelector('span.truncate')
        return label ? label.getBoundingClientRect().top : null
      })
    )
    const measuredTops = labelTops.filter(top => top !== null)
    assert.equal(measuredTops.length, 5, `Every bottom nav pillar must render a text label, got ${JSON.stringify(labelTops)}`)
    const labelSpread = Math.max(...measuredTops) - Math.min(...measuredTops)
    assert.ok(labelSpread <= 0.5, `Bottom nav labels must share one baseline; spread was ${labelSpread}px (${JSON.stringify(measuredTops)})`)
    // The plus pillar keeps a larger high-contrast circular trigger (36-40px) flush inside the bar.
    const studioAccent = bottomNav.locator('[data-testid="bottom-nav-studio"] [data-action-trigger="true"]')
    await studioAccent.waitFor({ state: 'visible' })
    const accentBox = await studioAccent.boundingBox()
    const navBox = await bottomNav.boundingBox()
    assert.ok(accentBox && accentBox.width >= 36 && accentBox.width <= 40, `Studio circle accent width should be between 36px and 40px, got ${accentBox?.width}`)
    assert.ok(accentBox && accentBox.height >= 36 && accentBox.height <= 40, `Studio circle accent height should be between 36px and 40px, got ${accentBox?.height}`)
    assert.ok(navBox && accentBox.y >= navBox.y && accentBox.y + accentBox.height <= navBox.y + navBox.height, `Studio circle must stay flush inside bottom nav (accent: ${JSON.stringify(accentBox)}, nav: ${JSON.stringify(navBox)})`)
    const borderRadius = await studioAccent.evaluate(el => window.getComputedStyle(el).borderRadius)
    assert.ok(borderRadius.includes('9999px') || parseInt(borderRadius) >= 18, `Studio accent must be circular, got ${borderRadius}`)
    // Inactive (+) button must follow sibling tab muted colors and use a subtle neutral circle (not solid primary).
    const studioButton = bottomNav.locator('[data-testid="bottom-nav-studio"]')
    const contactsButton = bottomNav.locator('[data-testid="bottom-nav-contacts"]')
    const restColors = await page.evaluate(() => {
      const studio = document.querySelector('[data-testid="bottom-nav-studio"]')
      const studioSvg = studio?.querySelector('svg')
      const studioCircle = studio?.querySelector('[data-action-trigger="true"]')
      const contacts = document.querySelector('[data-testid="bottom-nav-contacts"]')
      const contactsSvg = contacts?.querySelector('svg')
      return {
        studioColor: studio ? getComputedStyle(studio).color : null,
        contactsColor: contacts ? getComputedStyle(contacts).color : null,
        studioSvgColor: studioSvg ? getComputedStyle(studioSvg).color : null,
        contactsSvgColor: contactsSvg ? getComputedStyle(contactsSvg).color : null,
        studioSvgOpacity: studioSvg ? getComputedStyle(studioSvg).opacity : null,
        contactsSvgOpacity: contactsSvg ? getComputedStyle(contactsSvg).opacity : null,
        circleBg: studioCircle ? getComputedStyle(studioCircle).backgroundColor : null,
      }
    })
    assert.equal(restColors.studioColor, restColors.contactsColor, 'Inactive New work (+) button color must match inactive sibling tab')
    assert.equal(restColors.studioSvgColor, restColors.contactsSvgColor, 'Inactive (+) icon color must match inactive sibling tab icon')
    assert.equal(restColors.studioSvgOpacity, restColors.contactsSvgOpacity, 'Inactive (+) icon opacity must match inactive sibling tab icon')
    assert.ok(restColors.circleBg && restColors.circleBg !== 'rgba(0, 0, 0, 0)' && restColors.circleBg !== 'transparent', `Inactive (+) circle must have subtle neutral background, got ${restColors.circleBg}`)
    await contactsButton.hover()
    await page.waitForTimeout(250)
    const contactsHoverColor = await contactsButton.evaluate(el => getComputedStyle(el).color)
    await studioButton.hover()
    await page.waitForTimeout(250)
    const studioHoverColors = await page.evaluate(() => {
      const studio = document.querySelector('[data-testid="bottom-nav-studio"]')
      const studioSvg = studio?.querySelector('svg')
      const studioCircle = studio?.querySelector('[data-action-trigger="true"]')
      return {
        studioColor: studio ? getComputedStyle(studio).color : null,
        studioSvgColor: studioSvg ? getComputedStyle(studioSvg).color : null,
        studioSvgOpacity: studioSvg ? getComputedStyle(studioSvg).opacity : null,
        circleBg: studioCircle ? getComputedStyle(studioCircle).backgroundColor : null,
      }
    })
    assert.ok(equivalentCssColor(studioHoverColors.studioColor, contactsHoverColor), 'Hovered New work (+) button color must match hovered sibling tab')
    assert.ok(equivalentCssColor(studioHoverColors.studioSvgColor, contactsHoverColor), 'Hovered (+) icon color must match hovered sibling tab foreground')
    assert.equal(studioHoverColors.studioSvgOpacity, '1', 'Hovered (+) icon opacity must be 1')
    assert.notEqual(studioHoverColors.circleBg, restColors.circleBg, 'Hovered (+) circle background must subtly intensify from rest state')
    await page.mouse.move(0, 0)
    assert.ok(navItems[0].x < navItems[1].x, 'Inbox must be before Projects')
    assert.ok(navItems[1].x < navItems[2].x, 'Projects must be before New work (+)')
    assert.ok(navItems[2].x < navItems[3].x, 'New work (+) must be before Contacts')
    assert.ok(navItems[3].x < navItems[4].x, 'Contacts must be before Settings')
    for (const item of navItems) {
      assert.ok(item.height >= 56, `Touch target height must be >= 56px (min-h-14), got ${item.height}`)
    }
    await page.screenshot({ path: path.join(output, 'mobile-390-bottom-nav-symmetrical.png') })
  }
  if(width>=1200){
    const desktopNav = page.locator('nav.primary-navigation')
    const desktopList = page.locator('.conversation-sidebar .inbox-list')
    await desktopList.waitFor({state:'visible'})
    const desktopTabs = desktopList.locator('[data-list-tabs] button[role="tab"]')
    assert.deepEqual(await desktopTabs.allInnerTexts(),['Diskusi','Dikerjakan','Selesai'],'Desktop Inbox tabs must be Diskusi, Dikerjakan, Selesai')
    assert.ok(await desktopList.locator('[data-list-tabs]').evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Three workflow tabs must fit on desktop without horizontal scrolling')
    for(const tab of await desktopTabs.all()){
      assert.ok(await tab.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Workflow tab label must not be clipped on desktop')
    }
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("FP")').count()>=1,'Desktop discussion must display FP monogram')
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("AZ")').count()>=1,'Desktop discussion must display AZ monogram')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Biar kami aktifkan")').count()>=1,'Desktop discussion must fall back to last_message for idle contact')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Kontras Ikon Hover Navbar")').count()>=1,'Desktop discussion must show reopened completed conversation with post-completion feedback')
    const populatedTaskRoom=desktopList.locator('[data-testid="conversation-item"]').filter({hasText:'Task Test Conversation'})
    await populatedTaskRoom.waitFor({state:'visible'})
    assert.equal(await populatedTaskRoom.getByTestId('task-session-actor-badge').textContent(),'@cuan')
    assert.equal(await desktopList.locator('[data-testid="task-session-actor-badge"]:has-text("@qa")').count(),0,'Desktop sidebar must not display legacy @qa actor badge')
    await page.waitForTimeout(300)
    await page.screenshot({path:path.join(output,'inbox-discussion-1440.png')})
    await desktopTabs.nth(1).click()
    await desktopList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({state:'visible'})
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("WP")').count()>=1,'Desktop working must display WP monogram')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Sedang dikerjakan")').count()>=1,'Desktop working must show "Sedang dikerjakan" for active running task')
    const desktopQueuedItem = desktopList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first()
    assert.ok(await desktopQueuedItem.locator('[data-testid="workflow-status-indicator"] svg.lucide-clock3').count() >= 1, 'Desktop queued item must show neutral clock icon')
    assert.equal(await desktopQueuedItem.locator('circle[stroke-dasharray="2.5 1.5"]').count(), 0, 'Desktop queued item must not show dashed amber ring')
    await page.waitForTimeout(300)
    await page.screenshot({path:path.join(output,`inbox-desktop-tabs-working-${width}.png`)})
    await desktopTabs.nth(2).click()
    const desktopAutoDone = desktopList.locator('[data-testid="conversation-item"]:has-text("Hasil Pemeriksaan Terbaru")').first()
    await desktopAutoDone.waitFor({state:'visible'})
    assert.equal(await desktopList.locator('[data-testid="conversation-item"]:has-text("Kontras Ikon Hover Navbar")').count(),0,'Desktop Selesai must not retain completed conversation with post-completion feedback')
    assert.equal(await desktopAutoDone.locator('[data-testid="unread-micro-dot"]').count(),1,'Desktop auto-completed conversation must stay unread until opened')
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("KI")').count()>=1,'Desktop done must display KI monogram')
    const desktopSysNotice = desktopList.locator('[data-testid="conversation-item"]:has-text("Rotasi Dinamis Kata Status")').first()
    assert.equal(await desktopSysNotice.locator('[data-testid="unread-micro-dot"]').count(),0,'Desktop system notice contact must not have unread micro dot')
    const desktopEnvelope=desktopList.locator('[data-testid="conversation-item"]:has-text("Rapikan Penanda Unread dan Navigasi Bawah")').first()
    await desktopEnvelope.waitFor({state:'visible'})
    const desktopEnvelopePreview=(await desktopEnvelope.locator('p').last().innerText()).trim()
    assert.ok(desktopEnvelopePreview.includes('Penanda belum dibaca kini titik bulat halus'),`Desktop completion preview must surface the real result, got ${JSON.stringify(desktopEnvelopePreview)}`)
    assert.ok(!/Pekerjaan (?:telah|sudah) selesai/.test(desktopEnvelopePreview),`Desktop completion preview must not leak the generic completion opener, got ${JSON.stringify(desktopEnvelopePreview)}`)
    const desktopDotStyle=await desktopEnvelope.locator('[data-testid="unread-micro-dot"]').evaluate(el=>{const s=getComputedStyle(el);return{radius:parseFloat(s.borderRadius),width:el.getBoundingClientRect().width}})
    assert.ok(desktopDotStyle.radius>=desktopDotStyle.width/2-0.5,`Desktop unread dot must render round, got ${desktopDotStyle.radius}px for ${desktopDotStyle.width}px`)
    await page.waitForTimeout(300)
    await page.screenshot({path:path.join(output,`inbox-desktop-tabs-done-${width}.png`)})
    assert.equal(await desktopNav.locator('[data-testid="inbox-unread-badge-rail"]').count(), 0, 'Desktop navigation rail must have no unread badge for system notices')
    await page.screenshot({path:path.join(output,`inbox-desktop-monogram-${width}.png`)})
    // URL sync verification on desktop: switching tabs updates ?tab=, preserves
    // other query params, supports back/forward, persists across reload, keeps
    // ?tab= when opening/closing a conversation, and falls back on invalid tab.
    if (width === 1440) {
      const urlPage = await context.newPage()
      try {
        await urlPage.goto(new URL('/inbox?message=msg-1', origin).href)
        const list = urlPage.locator('.conversation-sidebar .inbox-list')
        const urlTabs = list.locator('[data-list-tabs] button[role="tab"]')
        await urlTabs.first().waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Default /inbox must select Diskusi')
        await urlTabs.nth(1).click()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'working')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'working', 'Clicking Dikerjakan must set ?tab=working')
        assert.equal(new URL(urlPage.url()).searchParams.get('message'), 'msg-1', 'Switching tab must preserve other query params')
        await urlTabs.nth(2).click()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'done')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(3)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'done', 'Clicking Selesai must set ?tab=done')
        assert.equal(new URL(urlPage.url()).searchParams.get('message'), 'msg-1', 'Switching to Selesai must preserve other query params')
        await urlPage.goBack()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'working')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'working', 'Browser back must return to ?tab=working')
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Browser back must select Dikerjakan tab')
        await urlPage.goForward()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'done')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(3)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'done', 'Browser forward must return to ?tab=done')
        assert.equal(await urlTabs.nth(2).getAttribute('aria-selected'), 'true', 'Browser forward must select Selesai tab')
        await urlTabs.nth(0).click()
        await urlPage.waitForURL(u => !u.searchParams.has('tab'))
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.has('tab'), false, 'Clicking Diskusi must clear ?tab= back to default')
        assert.equal(new URL(urlPage.url()).searchParams.get('message'), 'msg-1', 'Clearing ?tab= must preserve other query params')
        await urlPage.goto(new URL('/inbox?tab=working', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Reloading /inbox?tab=working must keep Dikerjakan selected')
        await list.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({ state: 'visible' })
        await urlPage.reload()
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'working', 'Hard reload must retain ?tab=working')
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Hard reload must keep Dikerjakan selected')
        await urlPage.goto(new URL('/inbox?tab=done', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(3)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(2).getAttribute('aria-selected'), 'true', 'Reloading /inbox?tab=done must keep Selesai selected')
        await list.locator('[data-testid="conversation-item"]:has-text("Hasil Pemeriksaan Terbaru")').first().waitFor({ state: 'visible' })
        await urlPage.goto(new URL('/inbox/work-fixture?tab=working', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Reloading /inbox/:roomId?tab=working must keep Dikerjakan selected')
        await urlPage.goto(new URL('/inbox?tab=unknown', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Invalid ?tab= must safely fall back to Diskusi')
      } finally {
        await urlPage.close()
      }
    }
  }
  if(inboxTabsOnly){
    assert.deepEqual(errors,[],'Inbox tabs scenario must render without browser errors')
    checks.push({width,inbox_tabs_only:true})
    await context.close()
    await browser.close()
    browser=null
    continue
  }
  // Tasks live in the composer disclosure, not as duplicate chat cards.
  const tasks=page.locator('.composer-tasks > div > button[aria-expanded]')
  await tasks.waitFor({state:'visible'})
  assert.equal(await tasks.getAttribute('aria-expanded'),'false')
  assert.equal(await tasks.getAttribute('data-status'),'working','Header bar badge must reflect latest running task even when an older task needs attention')
  assert.equal(await tasks.locator('[data-status-dot="working"]').count(),1,'Header bar must show working dot next to running latest task title')
  assert.equal(await tasks.locator('svg.lucide-circle-alert, svg.lucide-alert-circle').count(),0,'Header bar must not show red alert icon when latest task is working')
  const assignedBtn=page.locator('[data-testid="assigned-task-btn"]').first()
  await assignedBtn.waitFor({state:'visible'})
  assert.equal(await assignedBtn.locator('[data-status-dot="working"]').count(),1,'Assigned task button must show pulsing working dot while task is running')
  assert.ok((await assignedBtn.innerText()).includes('Sedang dikerjakan tim'),'Assigned task button must show Sedang dikerjakan tim while running')
  await assignedBtn.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`assigned-task-running-${width}.png`)})
  assert.equal(await page.locator('.inbox-message-list [data-card="task-card"]').count(),0)
  assert.equal(await page.locator('.inbox-message-list').getByText('Sistem baru saja diperbarui').count(), 0, 'System update notice must NOT appear as a chat bubble in conversation timeline')
  const systemToast = page.locator('[data-testid="system-update-toast"]')
  // The auto-hide timer is captured by the init script, so the toast stays until
  // this check fires it explicitly.
  await systemToast.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.ok((await systemToast.innerText()).includes('Sistem baru saja diperbarui'), 'System update notice must appear as a temporary toast')
  const toastBox = await systemToast.boundingBox()
  assert.ok(toastBox && toastBox.x >= 0 && toastBox.x + toastBox.width <= width, `System toast must fit within ${width}px viewport`)
  await page.screenshot({path:path.join(output,`inbox-timeline-notice-${width}.png`)})
  await page.evaluate(()=>window.__cuanFlushToastTimers())
  await systemToast.waitFor({ state: 'hidden', timeout:setupTimeoutMs })
  const collapsedChevronBox=await tasks.locator('svg').last().boundingBox()
  await page.screenshot({path:path.join(output,`composer-tasks-collapsed-${width}.png`)})
  const initialChatScroll=await page.locator('.inbox-message-list').evaluate(el=>el.scrollTop)
  await tasks.click()
  assert.equal(await tasks.getAttribute('aria-expanded'),'true')
  const afterOpenChatScroll=await page.locator('.inbox-message-list').evaluate(el=>el.scrollTop)
  assert.ok(Math.abs(afterOpenChatScroll - initialChatScroll) <= 2, 'Main chat history scroll must remain undisturbed')
  const drawer = page.locator('[data-testid="composer-tasks-drawer"]')
  await drawer.waitFor({state:'visible'})
  const panelEl=page.locator('.composer-tasks-panel')
  const card=page.locator('.composer-tasks-panel [data-timeline-item="work"]')
  try{await card.waitFor({state:'visible',timeout:setupTimeoutMs})}catch(error){await page.screenshot({path:path.join(output,'failed-'+width+'.png')});console.log(JSON.stringify({errors,body:(await page.locator('body').innerText()).slice(0,1500)}));throw error}
  assert.equal(await card.count(),1)
  const cardBox=await card.boundingBox()
  const panelBox=await panelEl.boundingBox()
  const drawerBox = await drawer.boundingBox()
  assert.ok(cardBox && panelBox && drawerBox)
  assert.ok(cardBox.y >= panelBox.y - 2, 'Newest task must be at top within visible panel height')
  assert.ok(cardBox.y + cardBox.height <= panelBox.y + panelBox.height + 2, 'Newest task must not be clipped')
  const orderedIds = await page.locator('.composer-tasks-panel [data-timeline-item]').evaluateAll(els => els.map(el => el.getAttribute('data-timeline-item')))
  assert.equal(orderedIds[0], 'work', `Most recently updated task must be first in Task obrolan drawer, got ${orderedIds.join(',')}`)
  assert.ok(orderedIds.indexOf('task-1') < orderedIds.indexOf('task-done-live'), `Older task with newer updated_at (task-1) must sort above newer-created task-done-live, got ${orderedIds.join(',')}`)
  const collapseBtn=page.locator('[data-testid="composer-tasks-collapse"]')
  await collapseBtn.waitFor({state:'visible'})
  if (width >= 1200) {
    const chatBox = await page.locator('.inbox-message-list').boundingBox()
    assert.ok(drawerBox.x > chatBox.x, 'Drawer opens as right panel on desktop without layout shift on chat')
  } else if (width === 390) {
    assert.equal(Math.round(drawerBox.width), 390, 'Drawer opens as full-width sheet on mobile')
  }
  const reviewCard = page.locator('.composer-tasks-panel [data-timeline-item="task-review"]')
  await reviewCard.waitFor({state:'visible'})
  assert.equal(await reviewCard.locator('[data-status-dot="review"]').count(), 1, 'Task in review must display pulsing review StatusDot')
  const attentionCard = page.locator('.composer-tasks-panel [data-timeline-item="task-attention"]')
  await attentionCard.waitFor({state:'visible'})
  assert.equal(await attentionCard.locator('svg.lucide-circle-alert, svg.lucide-alert-circle').count(), 1, 'Stopped/failed task in drawer must display AlertCircle icon')
  const attentionText = await attentionCard.innerText()
  assert.ok(!attentionText.includes('Sedang dikerjakan'), 'Stopped/failed task with red ! icon must not show Sedang dikerjakan label')
  assert.ok(attentionText.includes('Belum selesai'), 'Stopped/failed task must show Belum selesai label matching its icon')
  const doneLiveCard = page.locator('.composer-tasks-panel [data-timeline-item="task-done-live"]')
  await doneLiveCard.waitFor({state:'visible'})
  const doneLiveText = await doneLiveCard.innerText()
  assert.ok(!doneLiveText.includes('not yet pushed/merged'), 'Done live task in Task obrolan must not show stale pre-publication gap text')
  assert.ok(doneLiveText.includes('Pembacaan lampiran gambar di chat'), 'Done live task in Task obrolan must show clean summary')
  assert.ok(doneLiveText.includes('Perubahan telah diverifikasi aktif pada rilis live'), 'Done live task in Task obrolan must show live release confirmation')
  assert.equal(await reviewCard.locator('svg.lucide-check-check').count(), 0, 'Task in review must not display double checkmark')
  assert.equal(await page.locator('.composer-tasks-panel svg.lucide-check-check').count(), 0, 'No task in review should use check-check')
  const connectorMetrics = await page.evaluate(() => {
    const item = document.querySelector('.composer-tasks-panel [data-timeline-item]')
    const connector = item?.querySelector('[data-timeline-connector]')
    const iconWrap = item?.querySelector('span.h-4.w-4')
    if (!connector || !iconWrap) return null
    const cRect = connector.getBoundingClientRect()
    const iRect = iconWrap.getBoundingClientRect()
    const style = getComputedStyle(connector)
    return {
      width: style.width,
      rectWidth: cRect.width,
      connectorCenterX: cRect.left + cRect.width / 2,
      iconCenterX: iRect.left + iRect.width / 2,
      backgroundColor: style.backgroundColor,
    }
  })
  assert.ok(connectorMetrics, 'Timeline connector and status icon must exist in ComposerTasks')
  assert.equal(connectorMetrics.width, '1px', `Timeline connector must be 1px hairline, got ${connectorMetrics.width}`)
  assert.ok(
    Math.abs(connectorMetrics.connectorCenterX - connectorMetrics.iconCenterX) <= 1,
    `Timeline connector center (${connectorMetrics.connectorCenterX}) must align with status icon center (${connectorMetrics.iconCenterX})`
  )
  await page.screenshot({path:path.join(output,`composer-tasks-expanded-${width}.png`)})
  if (width === 1440 || width === 390) {
    await page.evaluate(() => document.documentElement.classList.add('dark'))
    await page.waitForTimeout(100)
    const darkConnector = await page.evaluate(() => {
      const connector = document.querySelector('.composer-tasks-panel [data-timeline-connector]')
      if (!connector) return null
      const style = getComputedStyle(connector)
      return { width: style.width, backgroundColor: style.backgroundColor }
    })
    assert.ok(darkConnector && darkConnector.width === '1px', `Dark mode timeline connector must be 1px, got ${darkConnector?.width}`)
    await page.screenshot({path:path.join(output,`composer-tasks-expanded-dark-${width}.png`)})
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
  }
  const drawerScroll = drawer.locator('[data-drawer-scroll]')
  await drawerScroll.waitFor({ state: 'visible' })
  const scrollMetrics = await page.evaluate(() => {
    const scroller = document.querySelector('[data-testid="composer-tasks-drawer"] [data-drawer-scroll]')
    const inner = document.querySelector('.composer-tasks-panel')
    if (!scroller || !inner) return null
    const scrollerStyle = getComputedStyle(scroller)
    const innerStyle = getComputedStyle(inner)
    return {
      initialTop: scroller.scrollTop,
      scrollHeight: scroller.scrollHeight,
      clientHeight: scroller.clientHeight,
      scrollerOverflowY: scrollerStyle.overflowY,
      innerOverflowY: innerStyle.overflowY,
    }
  })
  assert.ok(scrollMetrics, 'Drawer scroll container and inner panel must exist')
  assert.equal(scrollMetrics.initialTop, 0, 'Drawer scroll must start at top (0)')
  assert.ok(scrollMetrics.scrollHeight > scrollMetrics.clientHeight, `Drawer must be scrollable at width ${width} (${scrollMetrics.scrollHeight} > ${scrollMetrics.clientHeight})`)
  assert.ok(['auto', 'scroll'].includes(scrollMetrics.scrollerOverflowY), 'SlideDrawer body must own overflow-y')
  assert.ok(!['auto', 'scroll'].includes(scrollMetrics.innerOverflowY), 'composer-tasks-panel must not create a nested scroll container')
  await drawerScroll.evaluate((el) => { el.scrollTop = el.scrollHeight })
  await page.waitForTimeout(100)
  const bottomScroll = await drawerScroll.evaluate((el) => ({
    scrollTop: el.scrollTop,
    clientHeight: el.clientHeight,
    scrollHeight: el.scrollHeight,
  }))
  assert.ok(bottomScroll.scrollTop > 0, `Drawer must scroll down at width ${width}`)
  assert.ok(bottomScroll.scrollTop + bottomScroll.clientHeight >= bottomScroll.scrollHeight - 2, `Drawer must reach bottom at width ${width}`)
  await page.screenshot({path:path.join(output,`composer-tasks-scrolled-bottom-${width}.png`)})
  await drawerScroll.evaluate((el) => { el.scrollTop = 0 })
  assert.equal(await drawerScroll.evaluate((el) => el.scrollTop), 0, 'Drawer must scroll back to top cleanly')
  assert.equal(await page.getByText('Files from this work session',{exact:true}).count(),0)
  assert.equal(await card.locator('[data-timeline-trigger]').count(), 0, 'Linear progress timeline eliminates nested accordion triggers')
  assert.equal(await page.locator('[data-testid="composer-tasks-back"]').count(), 0, 'Inline back button must be eliminated')
  await card.getByText(baseTask.latest_progress,{exact:true}).waitFor()
  // Open Rincian for task-done-live to verify permanent Pengerjaan, Verifikasi, and Push & Rilis Live timeline items
  await doneLiveCard.getByRole('button', { name: /Rincian|Details/i }).click()
  const donePanel = page.locator('[data-testid="inbox-work-panel"]')
  await donePanel.waitFor({ state: 'visible' })
  await donePanel.locator('[data-work-timeline]').waitFor({ state: 'visible' })
  const donePanelText = await donePanel.innerText()
  assert.ok(!donePanelText.includes('not yet pushed/merged'), 'Rincian page must not show stale pre-publication gap text')
  assert.ok(donePanelText.includes('Pengerjaan selesai') || donePanelText.includes('Execution finished'), 'Rincian timeline must show permanent Pengerjaan stage')
  assert.ok(donePanelText.includes('Verifikasi selesai') || donePanelText.includes('Verification finished'), 'Rincian timeline must show permanent Verifikasi stage')
  assert.ok(donePanelText.includes('Push & rilis live selesai') || donePanelText.includes('Push & live release finished'), 'Rincian timeline must show permanent Push & Rilis Live stage')
  await page.screenshot({ path: path.join(output, `rincian-done-live-${width}.png`) })
  await donePanel.locator('[data-work-back]').first().click()
  await donePanel.waitFor({ state: 'hidden' })
  if (await collapseBtn.isVisible()) {
    await collapseBtn.click()
    await drawer.waitFor({state:'hidden'})
  }
  assert.equal(await tasks.getAttribute('aria-expanded'),'false')
  const composer=page.locator('[data-primary-composer]')
  // Customer rooms expose the two clear reply modes. Selecting internal keeps
  // the existing @cuan whisper contract; direct agent rooms below have no tabs.
  const publicTab=page.locator('#compose-public-tab')
  const internalTab=page.locator('#compose-internal-tab')
  await publicTab.waitFor({state:'visible'})
  assert.equal(await internalTab.count(),1)
  assert.equal(await publicTab.getAttribute('aria-selected'),'true')
  await internalTab.click()
  assert.equal(await internalTab.getAttribute('aria-selected'),'true')
  assert.ok((await composer.inputValue()).startsWith('@cuan '),'Internal mode must route the note to Cuan')
  await page.screenshot({path:path.join(output,`customer-reply-mode-internal-${width}.png`)})
  await publicTab.click()
  assert.equal(await publicTab.getAttribute('aria-selected'),'true')
  assert.equal((await composer.inputValue()).trim(),'','Public mode must remove the internal @cuan prefix')

  // Verify auto-whisper on @agent mention and instant visual feedback (DoD 2, 3, 4)
  await composer.fill('@cuan tolong periksa laporan ini')
  const whisperButton = page.locator('button[aria-label*="whisper" i], button[aria-label*="bisikan" i]')
  await whisperButton.waitFor({state:'visible'})
  assert.equal(await whisperButton.count(), 1)
  assert.equal(await page.getByText('Bisikkan ke @cuan', { exact: false }).count(), 1)
  await page.screenshot({path:path.join(output,`inbox-whisper-${width}.png`)})

  // Verify deletion of mention restores public reply mode instantly
  await composer.fill('Draft tetap tersimpan')
  const sendButton = page.locator('button[aria-label*="Kirim pesan" i], button[aria-label*="Send message" i]')
  await sendButton.waitFor({state:'visible'})
  assert.equal(await sendButton.count(), 1)
  assert.equal(await whisperButton.count(), 0)
  await page.screenshot({path:path.join(output,`inbox-composer-${width}.png`)})

  // Verify customer composer drag-and-drop image upload & preview
  {
    const inboxComposer=page.locator('[data-inbox-composer]')
    const dropResult=await inboxComposer.evaluate((el,b64)=>{
      const bin=atob(b64)
      const bytes=new Uint8Array(bin.length)
      for(let i=0;i<bin.length;i++)bytes[i]=bin.charCodeAt(i)
      const file=new File([bytes],'dropped-image.png',{type:'image/png'})
      const dt=new DataTransfer()
      let capturedDropEffect=null
      Object.defineProperty(dt,'dropEffect',{get:()=>capturedDropEffect,set:v=>{capturedDropEffect=v},configurable:true})
      dt.items.add(file)
      const overEv=new DragEvent('dragover',{bubbles:true,cancelable:true,dataTransfer:dt})
      el.dispatchEvent(overEv)
      const dropEv=new DragEvent('drop',{bubbles:true,cancelable:true,dataTransfer:dt})
      el.dispatchEvent(dropEv)
      return {
        dragOverPrevented:overEv.defaultPrevented,
        dropEffect:capturedDropEffect,
        dropPrevented:dropEv.defaultPrevented,
      }
    },devnullPreviewPng.toString('base64'))
    assert.equal(dropResult.dragOverPrevented,true,`Customer composer must accept file dragover at ${width}px`)
    assert.equal(dropResult.dropEffect,'copy',`Customer composer must show copy dropEffect at ${width}px`)
    assert.equal(dropResult.dropPrevented,true,`Customer composer must handle file drop at ${width}px`)
    await inboxComposer.getByText('dropped-image.png').waitFor({state:'visible',timeout:setupTimeoutMs})
    await inboxComposer.locator('img[alt="dropped-image.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await composer.inputValue(),'Draft tetap tersimpan',`Customer draft must stay intact after drop at ${width}px`)
    await page.screenshot({path:path.join(output,`customer-composer-drop-${width}.png`)})
    const removeDropped=inboxComposer.locator('button[aria-label*="Hapus dropped-image.png"], button[aria-label*="Remove dropped-image.png"]').first()
    await removeDropped.click()
    await inboxComposer.locator('img[alt="dropped-image.png"]').waitFor({state:'hidden',timeout:setupTimeoutMs})
  }

  // The terminal composer is a dark island, but the Inbox composer must keep
  // following the app theme exactly as before.
  {
    const inboxCapsule=page.locator('#compose-panel')
    await inboxCapsule.waitFor({state:'visible'})
    for(const theme of ['light','dark']){
      await page.evaluate(name=>document.documentElement.classList.toggle('dark',name==='dark'),theme)
      await page.waitForTimeout(120)
      inboxSurfaces[theme]=await inboxCapsule.evaluate(el=>getComputedStyle(el).backgroundColor)
    }
    assert.notEqual(inboxSurfaces.light,inboxSurfaces.dark,`Inbox composer must keep following the app theme at ${width}px`)
    await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  }

  // Verify alignment of composer container with chat stream (DoD 1)
  const streamConstraint = page.locator('.inbox-message-list .calm-stream-constraint')
  const composerConstraint = page.locator('[data-inbox-composer] .calm-stream-constraint')
  await streamConstraint.waitFor({ state: 'visible' })
  await composerConstraint.waitFor({ state: 'visible' })
  const streamBox = await streamConstraint.boundingBox()
  const composerBox = await composerConstraint.boundingBox()
  assert.ok(streamBox && composerBox)
  assert.equal(Math.round(composerBox.x), Math.round(streamBox.x), `Composer must horizontally align with chat stream at width ${width}`)
  assert.equal(Math.round(composerBox.width), Math.round(streamBox.width), `Composer width must match chat stream width at width ${width}`)

  // Verify multi-line auto-expand beyond 140px without clipping (DoD 2)
  const multilineText = 'Baris 1: Instruksi pekerjaan panjang\nBaris 2: Detail implementasi yang rapi\nBaris 3: Memastikan auto-expand mulus\nBaris 4: Tanpa visual clipping\nBaris 5: Area pengetikan tetap proporsional\nBaris 6: Nyaman dibaca dan diketik'
  await composer.fill(multilineText)
  const multilineHeight = await composer.evaluate(el => el.getBoundingClientRect().height)
  assert.ok(multilineHeight > 140, `Composer textarea must expand beyond 140px for multi-line text (observed ${multilineHeight}px)`)
  assert.ok(multilineHeight <= 200, `Composer textarea must respect maximum cap of 200px (observed ${multilineHeight}px)`)
  await page.screenshot({ path: path.join(output, `inbox-composer-expanded-${width}.png`) })
  // Restore initial draft
  await composer.fill('Draft tetap tersimpan')
  const list=page.locator('.inbox-message-list')
  await list.evaluate(el=>{el.scrollTop=Math.max(0,el.scrollHeight-el.clientHeight-40)})
  const choices=page.getByTestId('prompt-choice-chips').first()
  await choices.scrollIntoViewIfNeeded()
  await choices.waitFor({state:'visible'})
  assert.equal(await choices.getByRole('button',{name:'Lanjutkan pemeriksaan',exact:true}).count(),1)
  assert.equal(await choices.getByRole('button',{name:'Sesuaikan kebutuhan',exact:true}).count(),1)
  for(const button of await choices.getByRole('button').all()) {
   assert.ok((await button.boundingBox()).height>=44)
   const style=await button.evaluate(el=>({radius:getComputedStyle(el).borderRadius,background:getComputedStyle(el).backgroundColor}))
   assert.equal(style.radius,'0px')
   assert.ok(style.background==='rgba(0, 0, 0, 0)' || style.background==='transparent',JSON.stringify(style))
  }
  const rangeForm=page.getByTestId('prompt-input-form-datetime-range')
  await rangeForm.scrollIntoViewIfNeeded()
  await rangeForm.waitFor({state:'visible'})
  assert.equal(await rangeForm.getByTestId('prompt-input-range-start').getAttribute('type'),'datetime-local')
  assert.equal(await rangeForm.getByTestId('prompt-input-range-end').getAttribute('type'),'datetime-local')
  await page.screenshot({ path: path.join(output, `inbox-prompt-datetime-range-${width}.png`) })
  const passwordForm=page.getByTestId('prompt-input-form-password')
  await passwordForm.scrollIntoViewIfNeeded()
  await passwordForm.waitFor({state:'visible'})
  assert.equal(await passwordForm.getByTestId('prompt-input-field').getAttribute('type'),'password')
  await page.screenshot({ path: path.join(output, `inbox-prompt-password-${width}.png`) })
  const incomingBubble=page.locator('.wa-message-bubble.wa-incoming').first()
  await incomingBubble.waitFor({state:'visible'})
  const incomingRadius=await incomingBubble.evaluate(el=>({
    tl:getComputedStyle(el).borderTopLeftRadius,
    tr:getComputedStyle(el).borderTopRightRadius,
    br:getComputedStyle(el).borderBottomRightRadius,
    bl:getComputedStyle(el).borderBottomLeftRadius,
  }))
  assert.equal(incomingRadius.tr,'16px')
  assert.equal(incomingRadius.br,'16px')
  assert.equal(incomingRadius.bl,'16px')

  const outgoingBubble=page.locator('.wa-message-bubble.wa-outgoing').first()
  if(await outgoingBubble.count()>0){
    const outgoingRadius=await outgoingBubble.evaluate(el=>({
      tl:getComputedStyle(el).borderTopLeftRadius,
      tr:getComputedStyle(el).borderTopRightRadius,
      br:getComputedStyle(el).borderBottomRightRadius,
      bl:getComputedStyle(el).borderBottomLeftRadius,
    }))
    assert.equal(outgoingRadius.tl,'16px')
    assert.equal(outgoingRadius.bl,'16px')
    assert.equal(outgoingRadius.br,'16px')
  }
  const draftCard = page.locator('[data-card="reply-draft"]')
  await draftCard.waitFor({state:'visible'})
  assert.equal(await draftCard.count(), 1)
  await draftCard.getByText(/versi paket yang dipakai dan pesan error/).waitFor({state:'visible'})
  assert.equal(await draftCard.locator('[data-email-sent-badge]').count(), 0)
  const sendEmailBtn = draftCard.locator('[data-send-email-action]')
  await sendEmailBtn.waitFor({state:'visible'})
  assert.equal(await sendEmailBtn.count(), 1)
  assert.ok((await sendEmailBtn.boundingBox()).height >= 44)
  await draftCard.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`customer-reply-card-${width}.png`)})
  await sendEmailBtn.click()
  const sentBadge = draftCard.locator('[data-email-sent-badge]')
  await sentBadge.waitFor({state:'visible'})
  assert.equal(await sentBadge.count(), 1)
  await page.screenshot({path:path.join(output,`customer-reply-sent-${width}.png`)})

  // Verify Approval Card Seamless Integration (No Nested Box Cards)
  const pendingCard = page.locator('[data-testid="approval-card"][data-status="pending"]').filter({hasText:'Phase 3'}).first()
  await pendingCard.waitFor({state:'visible'})
  assert.equal(await pendingCard.count(), 1)
  // Verify no nested calm-message-bubble inside wa-message-bubble
  assert.equal(await page.locator('.wa-message-bubble .calm-message-bubble').count(), 0, 'No nested bubble inside message bubble')
  // Verify ApprovalCard is borderless/transparent (no stacked box card)
  const pendingClass = await pendingCard.getAttribute('class')
  assert.ok(pendingClass.includes('border-0') && pendingClass.includes('border-l-2') && pendingClass.includes('bg-transparent'), 'Approval card must be border-0 border-l-2 bg-transparent')
  assert.ok(!pendingClass.includes('bg-card'), 'Approval card must eliminate stacked bg-card')
  // Check action button touch target (min-h-11)
  const approveBtn = pendingCard.getByRole('button', {name: /Approve|Setujui/i})
  assert.ok((await approveBtn.boundingBox()).height >= 44, 'Approve button must meet 44px touch target')

  await pendingCard.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`approval-card-pending-${width}.png`)})

  const acceptedCard = page.locator('[data-testid="approval-card"][data-status="accepted"]')
  await acceptedCard.waitFor({state:'visible'})
  await acceptedCard.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`approval-card-accepted-${width}.png`)})

  // Verify Stale Approval Card Auto-Dismissal:
  // Continuation card for task-1 (already marked done in earlierTasks) must NOT be rendered.
  assert.equal(
    await page.locator('[data-testid="approval-card"]').filter({hasText:'Lanjutkan pemeriksaan'}).filter({hasNotText:'berkala'}).count(),
    0,
    'Stale continuation approval card for completed task must be dismissed'
  )

  // Verify Graceful Stale Handling on Click without Raw English Error:
  const expiredCard = page.locator('[data-testid="approval-card"]').filter({hasText:'Lanjutkan pemeriksaan berkala'})
  if(await expiredCard.count() > 0) {
    const approveExpiredBtn = expiredCard.getByRole('button', {name: /Approve|Setujui/i})
    await approveExpiredBtn.click()
    const staleNotice = page.getByText('Rekomendasi persetujuan ini sudah tidak berlaku karena status tugas telah diperbarui.')
    await staleNotice.waitFor({state:'visible'})
    assert.equal(await staleNotice.count(), 1, 'Friendly stale notice must be visible')
    assert.equal(await page.getByText(/continuationDescriptionMatches/i).count(), 0, 'Raw continuationDescriptionMatches must not be displayed')
    assert.equal(await page.getByText(/is no longer current/i).count(), 0, 'Raw English message must not be displayed')
    await page.screenshot({path:path.join(output,`approval-card-stale-notice-${width}.png`)})
  }

  // Markdown references remain semantic inline links, so paragraph rendering
  // never nests RoomCard/TaskCard block markup and trigger DOM nesting warnings.
  const roomReference=page.locator('.inbox-message-list a[data-chat-reference="room"]').first()
  await roomReference.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal((await roomReference.innerText()).trim(),'Penyederhanaan Timeline Task Chat')
  assert.equal(await roomReference.getAttribute('href'),'/inbox/c-agent')
  assert.equal(await roomReference.locator('xpath=ancestor::p').count(),1,'Room reference must stay inline inside its paragraph')
  assert.equal(await page.locator('.inbox-message-list [data-card="room-card"]').count(),0,'Markdown paragraphs must not contain block RoomCards')
  assert.deepEqual(domNestingWarnings,[],'Markdown reference rendering must not produce invalid nested HTML warnings')
  await roomReference.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`room-reference-inline-${width}.png`)})

  // Multi-image gallery verification (DoD 1, 2, 3, 4)
  const gallery = page.locator('[data-testid="attachment-gallery"]')
  await gallery.first().waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.ok(await gallery.count() >= 2, 'AttachmentGallery must be rendered for multi-image messages')
  assert.equal(await page.locator('[data-testid="attachment-gallery"][data-image-count="4"]:has(button[aria-label*="preview-1.png"])').count(), 1, '4-image gallery must be rendered in 2x2 grid')
  assert.equal(await page.locator('[data-testid="attachment-gallery"][data-image-count="2"]').count(), 1, '2-image gallery must be rendered in 2-column grid')

  // Verify non-image document alongside gallery
  const docAttachment = page.locator('.inbox-message-list button[aria-label*="spesifikasi.pdf"]')
  await docAttachment.waitFor({state:'visible'})
  assert.equal(await docAttachment.count(), 1, 'Non-image doc must remain accessible alongside gallery')
  const mixedGallery = page.locator('[data-testid="attachment-gallery"][data-image-count="2"]')
  await mixedGallery.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`inbox-gallery-mixed-${width}.png`)})

  // Gallery grid must be calm and responsive: no fixed 320px cap or
  // per-count mosaic heights, consistent 4/3 cells, no scale-on-hover.
  const gallery4 = page.locator('[data-testid="attachment-gallery"][data-image-count="4"]:has(button[aria-label*="preview-1.png"])')
  assert.equal(await gallery4.evaluate(el=>getComputedStyle(el).maxWidth),'none','Gallery grid must follow bubble width without a 320px cap')
  const firstCellBox = await gallery4.locator('button').first().boundingBox()
  assert.ok(firstCellBox,'Gallery cell must be measurable')
  assert.ok(Math.abs(firstCellBox.width/firstCellBox.height-4/3)<0.05,`Gallery cells must keep a consistent 4/3 ratio (got ${firstCellBox.width/firstCellBox.height})`)
  const cellImgClass = await gallery4.locator('button img').first().getAttribute('class')
  assert.ok(!String(cellImgClass).includes('scale-105'),'Gallery thumbnails must not scale on hover')

  // Click the SECOND cell of the 4-image gallery: the lightbox must open
  // directly on that image, with counter and 44px prev/next controls.
  const galleryCell = gallery4.locator('button').nth(1)
  await galleryCell.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`inbox-gallery-grid-${width}.png`)})
  await galleryCell.click()
  const previewDialog = page.locator('dialog[open]')
  await previewDialog.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await previewDialog.count(), 1, 'Clicking gallery cell must open FilePreviewModal')
  const galleryCounter = previewDialog.getByTestId('gallery-counter')
  const galleryPrev = previewDialog.getByTestId('gallery-prev')
  const galleryNext = previewDialog.getByTestId('gallery-next')
  await galleryCounter.filter({hasText:'2 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-2.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await galleryCounter.getAttribute('aria-live'),'polite','Gallery counter must be announced to assistive tech')
  assert.equal(await galleryPrev.getAttribute('aria-label'),'Gambar sebelumnya','Previous button must carry an accessible label')
  assert.equal(await galleryNext.getAttribute('aria-label'),'Gambar berikutnya','Next button must carry an accessible label')
  const prevBox = await galleryPrev.boundingBox()
  assert.ok(prevBox&&prevBox.width>=44&&prevBox.height>=44,'Previous image button must meet the 44px touch target')
  const nextBox = await galleryNext.boundingBox()
  assert.ok(nextBox&&nextBox.width>=44&&nextBox.height>=44,'Next image button must meet the 44px touch target')
  await page.screenshot({path:path.join(output,`inbox-gallery-preview-modal-${width}.png`)})
  await page.screenshot({path:path.join(output,`inbox-gallery-lightbox-2of4-${width}.png`)})

  // Next button navigates without closing the preview.
  await galleryNext.click()
  await galleryCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-3.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await previewDialog.count(), 1, 'Preview must stay open while navigating the gallery')

  // ArrowRight reaches the last image and is clamped there (no wrap).
  await page.keyboard.press('ArrowRight')
  await galleryCounter.filter({hasText:'4 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-4.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await galleryNext.getAttribute('aria-disabled'),'true','Next must be clearly bounded at the last image')
  await page.screenshot({path:path.join(output,`inbox-gallery-lightbox-end-${width}.png`)})
  await page.keyboard.press('ArrowRight')
  await page.waitForTimeout(200)
  assert.equal((await galleryCounter.innerText()).trim(),'4 / 4','ArrowRight at the last image must stay clamped without closing')
  assert.equal(await previewDialog.count(), 1, 'Preview must stay open at the gallery end')

  // Zoom in, then navigate with ArrowLeft: zoom must reset to Fit.
  const zoomInBtn = previewDialog.getByRole('button',{name:/Perbesar|Zoom in/i}).first()
  await zoomInBtn.click()
  const fitBtn = previewDialog.locator('button[title="Fit to screen"], button[title="Sesuaikan Layar"]').first()
  await page.waitForFunction(()=>{const b=document.querySelector('dialog[open] button[title="Fit to screen"], dialog[open] button[title="Sesuaikan Layar"]');return b&&b.textContent.trim()!=='Fit'&&b.textContent.trim().includes('%')},null,{timeout:setupTimeoutMs})
  await page.keyboard.press('ArrowLeft')
  await galleryCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-3.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.waitForFunction(()=>{const b=document.querySelector('dialog[open] button[title="Fit to screen"], dialog[open] button[title="Sesuaikan Layar"]');return b&&b.textContent.trim()==='Fit'},null,{timeout:setupTimeoutMs})

  // Navigation remounts the dialog toolbar/stage, so an element can match
  // waitFor(visible) and still have no box for a frame. Poll for a real box
  // within the shared setup budget; the size assertions themselves are
  // unchanged.
  const measurableBox = async(locator,label)=>{
    const deadline = Date.now()+setupTimeoutMs
    let box = await locator.boundingBox()
    while(!box && Date.now()<deadline){
      await page.waitForTimeout(100)
      box = await locator.boundingBox()
    }
    assert.ok(box,label)
    return box
  }
  // Real horizontal touch swipe at Fit zoom navigates; at zoom > Fit the
  // same gesture is for panning and must not change the image.
  const swipeLeftOnStage = async()=>{
    const stageBox = await measurableBox(previewDialog.getByTestId('gallery-image-stage'),'Gallery stage must be measurable for swipe')
    const cdp = await page.context().newCDPSession(page)
    const swipeY = stageBox.y+stageBox.height/2
    const swipeX1 = stageBox.x+stageBox.width*0.72
    const swipeX2 = stageBox.x+stageBox.width*0.28
    try{
      await cdp.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:[{x:swipeX1,y:swipeY,id:11}]})
      await cdp.send('Input.dispatchTouchEvent',{type:'touchMove',touchPoints:[{x:(swipeX1+swipeX2)/2,y:swipeY,id:11}]})
      await cdp.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
    }finally{await cdp.detach().catch(()=>{})}
  }
  await swipeLeftOnStage()
  await galleryCounter.filter({hasText:'4 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-4.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.keyboard.press('ArrowLeft')
  await galleryCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="preview-3.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await zoomInBtn.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`inbox-gallery-lightbox-3of4-${width}.png`)})
  // Reach zoom > Fit with a real touch tap on the zoom-in button (the
  // mobile gesture this scenario is about). A Playwright mouse click here
  // lands after scrollIntoViewIfNeeded shifts the dialog, which can hit
  // the neighbouring Fit button instead; the tap uses the button's fresh
  // centre with no intervening scroll.
  const tapCdp = await page.context().newCDPSession(page)
  const zoomedIn = ()=>{const b=document.querySelector('dialog[open] button[title="Fit to screen"], dialog[open] button[title="Sesuaikan Layar"]');return b&&b.textContent.trim().includes('%')}
  try{
    // A box captured mid-remount can be stale by tap time; retap with a
    // fresh centre a bounded number of times, like a user would.
    for(let tapAttempt=0;tapAttempt<3;tapAttempt++){
      const zoomBtnRect = await measurableBox(zoomInBtn,'Zoom in button must be measurable for touch tap')
      const tapX = zoomBtnRect.x+zoomBtnRect.width/2
      const tapY = zoomBtnRect.y+zoomBtnRect.height/2
      await tapCdp.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:[{x:tapX,y:tapY,id:21}]})
      await tapCdp.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
      try{ await page.waitForFunction(zoomedIn,null,{timeout:4000}); break }catch{}
    }
  }finally{await tapCdp.detach().catch(()=>{})}
  try{
    await page.waitForFunction(zoomedIn,null,{timeout:setupTimeoutMs})
  }catch(error){
    const dialogButtons = await previewDialog.locator('button').evaluateAll(els=>els.map(el=>({title:el.getAttribute('title'),label:el.getAttribute('aria-label'),testid:el.getAttribute('data-testid'),text:el.textContent.trim(),disabled:el.disabled})))
    const activeInfo = await page.evaluate(()=>({title:document.activeElement?.getAttribute?.('title'),label:document.activeElement?.getAttribute?.('aria-label'),testid:document.activeElement?.getAttribute?.('data-testid')}))
    console.log(JSON.stringify({zoomButtonsOnTimeout:dialogButtons,activeElementOnTimeout:activeInfo}))
    await page.screenshot({path:path.join(output,`failed-gallery-zoom-${width}.png`)})
    throw error
  }
  await page.screenshot({path:path.join(output,`inbox-gallery-lightbox-zoomed-${width}.png`)})
  await swipeLeftOnStage()
  await page.waitForTimeout(300)
  assert.equal((await galleryCounter.innerText()).trim(),'3 / 4','Swipe while zoomed in must pan, not change the image')
  await fitBtn.click()

  // Escape still closes the preview after gallery navigation.
  await page.keyboard.press('Escape')
  await previewDialog.waitFor({state:'hidden',timeout:setupTimeoutMs})
  // Swiping/tapping inside the lightbox must not trigger the message's
  // swipe-to-quote gesture behind the modal.
  assert.equal(await composer.inputValue(),'Draft tetap tersimpan','Lightbox gestures must not quote the underlying message into the composer')

  // Single-image preview from a non-gallery caller keeps the original
  // behaviour: it opens without any gallery navigation controls.
  const singlePreviewBtn = page.locator('.inbox-message-list button[aria-label*="s70-desktop-inbox-mail.png"]').first()
  await singlePreviewBtn.scrollIntoViewIfNeeded()
  await singlePreviewBtn.click()
  await previewDialog.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await previewDialog.count(), 1, 'Single image preview must still open')
  assert.equal(await previewDialog.getByTestId('gallery-counter').count(), 0, 'Single image preview must not show gallery navigation')
  assert.equal(await previewDialog.getByTestId('gallery-next').count(), 0, 'Single image preview must not show gallery next control')
  await previewDialog.locator('img[alt="s70-desktop-inbox-mail.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`inbox-gallery-single-preview-${width}.png`)})
  const closeBtn = previewDialog.locator('button[aria-label="Tutup"], button[aria-label="Close"]').first()
  await closeBtn.click()
  await previewDialog.waitFor({state:'hidden'})

  // Mixed raster + SVG gallery whose third item fails to load: navigation
  // must pass through the SVG by button, keyboard and swipe without
  // stranding, and the error item must keep prev/next/close/counter usable.
  const mixedSvgGallery = page.locator('[data-testid="attachment-gallery"]:has(button[aria-label*="mix-art.svg"])')
  assert.equal(await mixedSvgGallery.getAttribute('data-image-count'),'4','Mixed raster+SVG gallery must render all four images')
  const mixFirstCell = mixedSvgGallery.locator('button').first()
  await mixFirstCell.scrollIntoViewIfNeeded()
  await mixFirstCell.click()
  await previewDialog.waitFor({state:'visible',timeout:setupTimeoutMs})
  const mixCounter = previewDialog.getByTestId('gallery-counter')
  const mixPrev = previewDialog.getByTestId('gallery-prev')
  const mixNext = previewDialog.getByTestId('gallery-next')
  const mixClose = previewDialog.locator('button[aria-label="Tutup"], button[aria-label="Close"]').first()
  const assertMixControlsUsable = async(label)=>{
    await mixPrev.waitFor({state:'visible',timeout:setupTimeoutMs})
    await mixNext.waitFor({state:'visible',timeout:setupTimeoutMs})
    await mixClose.waitFor({state:'visible',timeout:setupTimeoutMs})
    const prevBox = await measurableBox(mixPrev,'Previous must be measurable')
    const nextBox = await measurableBox(mixNext,'Next must be measurable')
    const closeBox = await measurableBox(mixClose,'Close must be measurable')
    assert.ok(prevBox&&prevBox.width>=44&&prevBox.height>=44,`Previous must stay >=44px ${label}`)
    assert.ok(nextBox&&nextBox.width>=44&&nextBox.height>=44,`Next must stay >=44px ${label}`)
    assert.ok(closeBox&&closeBox.width>=44&&closeBox.height>=44,`Close must stay >=44px ${label}`)
  }
  await mixCounter.filter({hasText:'1 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="mix-1.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.ok(await previewDialog.locator('span[title="mix-1.png"]').count()>=1,'Active file title must name the first mixed image')

  // Button navigation onto the SVG: controls, counter and title follow.
  await mixNext.click()
  await mixCounter.filter({hasText:'2 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="mix-art.svg"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.ok(await previewDialog.locator('span[title="mix-art.svg"]').count()>=1,'Active file title must follow navigation onto the SVG')
  await assertMixControlsUsable('on the SVG gallery item')
  await page.screenshot({path:path.join(output,`inbox-gallery-mixed-svg-2of4-${width}.png`)})

  // Zoom the SVG by tapping it, then ArrowRight onto the broken image:
  // the counter/title move, the error is shown, controls stay tappable,
  // and the zoom reset is observable once a good image is reached again.
  await previewDialog.locator('img[alt="mix-art.svg"]').click()
  await page.waitForFunction(()=>{const b=document.querySelector('dialog[open] button[title="Fit to screen"], dialog[open] button[title="Sesuaikan Layar"]');return b&&b.textContent.trim()!=='Fit'&&b.textContent.trim().includes('%')},null,{timeout:setupTimeoutMs})
  await page.keyboard.press('ArrowRight')
  await mixCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.ok(await previewDialog.locator('span[title="mix-broken.png"]').count()>=1,'Active file title must follow navigation onto the broken image')
  await previewDialog.locator('div[role="alert"]').filter({hasText:'Gagal memuat pratinjau file'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await assertMixControlsUsable('in the error state')
  await page.screenshot({path:path.join(output,`inbox-gallery-error-3of4-${width}.png`)})

  // Next from the error item reaches the last good image, at Fit zoom.
  await mixNext.click()
  await mixCounter.filter({hasText:'4 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="mix-4.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.waitForFunction(()=>{const b=document.querySelector('dialog[open] button[title="Fit to screen"], dialog[open] button[title="Sesuaikan Layar"]');return b&&b.textContent.trim()==='Fit'},null,{timeout:setupTimeoutMs})
  assert.equal(await previewDialog.count(), 1, 'Preview must stay open after leaving the error item')

  // Previous button back onto the error item, then ArrowLeft back to SVG.
  await mixPrev.click()
  await mixCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('div[role="alert"]').filter({hasText:'Gagal memuat pratinjau file'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await assertMixControlsUsable('after returning to the error item')
  await page.keyboard.press('ArrowLeft')
  await mixCounter.filter({hasText:'2 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="mix-art.svg"]').waitFor({state:'visible',timeout:setupTimeoutMs})

  // Swipe at Fit from the SVG onto the error item, then swipe out of it.
  await swipeLeftOnStage()
  await mixCounter.filter({hasText:'3 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('div[role="alert"]').filter({hasText:'Gagal memuat pratinjau file'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await swipeLeftOnStage()
  await mixCounter.filter({hasText:'4 / 4'}).waitFor({state:'visible',timeout:setupTimeoutMs})
  await previewDialog.locator('img[alt="mix-4.png"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`inbox-gallery-mixed-svg-end-${width}.png`)})

  // Escape still closes after traversing SVG and error items, and the
  // lightbox gestures still must not quote the underlying message.
  await page.keyboard.press('Escape')
  await previewDialog.waitFor({state:'hidden',timeout:setupTimeoutMs})
  assert.equal(await composer.inputValue(),'Draft tetap tersimpan','Mixed-gallery gestures must not quote the underlying message into the composer')

  // Frame the actual choices with the work preview in native Inbox captures.
  await choices.scrollIntoViewIfNeeded()
  const previousScroll=await list.evaluate(el=>el.scrollTop)
  await page.screenshot({path:path.join(output,`inbox-${width}.png`)})
  if (!(await card.isVisible())) {
    await tasks.click()
    await card.waitFor({state:'visible'})
  }
  await card.getByRole('button',{name:/^(Details|Detail|Rincian)$/}).click()
  const panel=page.getByTestId('inbox-work-panel')
  await panel.locator('[data-work-timeline]').waitFor({state:'visible'})
  assert.equal(await panel.locator('h2').count(),1)
  const heading=panel.locator('[data-work-title]')
  assert.equal(await heading.getAttribute('aria-expanded'),'false')
  await heading.click();assert.equal(await heading.getAttribute('aria-expanded'),'true')
  await heading.click()
  assert.equal(await panel.getByText('Provider preflight selected allowed backup account',{exact:true}).isVisible(),false)
  assert.equal(await panel.locator('[data-work-terminal]').count(),0)
  box=await panel.boundingBox()
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false)
  if(width===390){assert.equal(Math.round(box.width),390);await panel.getByRole('button',{name:'Kembali ke percakapan'}).waitFor()}
  else if(width===1920){assert.ok(box.x>1000);assert.ok(await list.isVisible())}
  else assert.equal(await list.isVisible(),false)
  const dots=panel.locator('[data-status-dot]')
  assert.equal(await dots.filter({has:page.locator('.animate-ping')}).count(),1)
  const report=panel.locator('[data-work-event="long-review"]')
  const expand=report.locator('[data-timeline-trigger]')
  assert.equal(await expand.getAttribute('aria-expanded'),'true')
  await expand.click()
  assert.equal(await expand.getAttribute('aria-expanded'),'false')
  await expand.click()
  assert.equal(await expand.getAttribute('aria-expanded'),'true')
  assert.deepEqual(await report.locator('.chat-markdown').first().evaluate(el=>({size:getComputedStyle(el).fontSize,line:getComputedStyle(el).lineHeight})),{size:'14px',line:'22px'})
  await report.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`report-${width}.png`)})
  const scroll=panel.locator('[data-work-scroll]')
  await page.waitForFunction(()=>document.querySelector('[data-work-scroll]').scrollTop>0,null,{timeout:setupTimeoutMs})
  await scroll.evaluate(el=>{el.scrollTop=0;el.dispatchEvent(new Event('scroll'))})
  await panel.getByRole('button',{name:'Progres terbaru'}).waitFor()
  await page.screenshot({path:path.join(output,`detail-${width}.png`)})
  await page.goBack()
  await panel.waitFor({state:'detached'})
  assert.equal(await composer.inputValue(),'Draft tetap tersimpan')
  await page.waitForFunction(expected=>Math.abs(document.querySelector('.inbox-message-list').scrollTop-expected)<5,previousScroll,{timeout:setupTimeoutMs})
  if (!(await card.isVisible())) {
    await tasks.click()
    await card.waitFor({state:'visible'})
  }
  await card.getByRole('button',{name:/^(Details|Detail|Rincian)$/}).click()
  await panel.waitFor({state:'visible'})
  await panel.locator('[data-work-back]').click()
  await panel.waitFor({state:'detached'})
  if (!(await reviewCard.isVisible())) {
    await tasks.click()
    await reviewCard.waitFor({state:'visible'})
  }
  const reviewDetailsBtn = reviewCard.getByRole('button',{name:/^(Details|Detail|Rincian)$/})
  if(await reviewDetailsBtn.count() > 0 && await reviewDetailsBtn.isVisible()){
    await reviewDetailsBtn.click()
    await panel.waitFor({state:'visible'})
    const reviewDot = panel.locator('[data-status-dot="review"]')
    await reviewDot.waitFor({state:'visible', timeout:setupTimeoutMs})
    assert.ok(await reviewDot.count() >= 1, 'TaskTimeline must show review status dot')
    await page.screenshot({path:path.join(output,`timeline-review-${width}.png`)})
    await panel.locator('[data-work-back]').click()
    await panel.waitFor({state:'detached'})
  }
  // Verify real-time status transition on assigned-task-btn from running (pulsing) to done (calm)
  workTaskOverride={...baseTask,status:'done',latest_attempt:{...attempt,status:'succeeded',finished_at:now}}
  await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
  await page.waitForFunction(()=>{
    const btn=document.querySelector('[data-testid="assigned-task-btn"]')
    return btn && !btn.querySelector('[data-status-dot="working"]') && btn.textContent?.includes('Selesai')
  },null,{timeout:setupTimeoutMs})
  assert.equal(await assignedBtn.locator('[data-status-dot="working"]').count(),0,'Pulsing dot must stop when task finishes')
  assert.equal(await assignedBtn.locator('svg.lucide-circle-check, svg.lucide-check-circle-2').count(),1,'Completed assigned task button must show calm check icon')
  await assignedBtn.scrollIntoViewIfNeeded()
  await page.screenshot({path:path.join(output,`assigned-task-done-${width}.png`)})
  workTaskOverride=null
  await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
  await page.waitForFunction(()=>{
    const btn=document.querySelector('[data-testid="assigned-task-btn"]')
    return btn && Boolean(btn.querySelector('[data-status-dot="working"]'))
  },null,{timeout:setupTimeoutMs})
  if (!(await card.isVisible())) {
    await tasks.click()
    await card.waitFor({state:'visible'})
  }
  await card.getByRole('button',{name:/terminal/i}).waitFor({state:'visible'})
  await card.getByRole('button',{name:/terminal/i}).click()
  await panel.locator('[data-work-terminal]').waitFor({state:'visible'})
  assert.equal(await panel.locator('[data-work-timeline]').count(),0)
  assert.equal(await panel.locator('header [data-work-terminal-controls]').count(),1,`Terminal actions must merge into the work panel header (${width}px)`)
  assert.equal(await panel.locator('[data-work-terminal] [data-terminal-controls]').count(),0,`The work panel must not add a second terminal toolbar row (${width}px)`)
  assert.equal(await panel.locator('header svg.lucide-terminal').count(),0,`Inbox terminal header must not render decorative terminal icon (${width}px)`)
  assert.equal(await panel.locator('header [data-terminal-status-badge]').count(),0,`Inbox terminal header must hide Berjalan/Live badge while running normally (${width}px)`)
  await panel.locator('header [data-work-terminal-controls] summary').waitFor({state:'visible'})
  const inboxHeaderActionBoxes=await panel.locator('header [data-work-terminal-controls] [data-terminal-controls] > div > button, header [data-work-terminal-controls] [data-terminal-controls] > details > summary').evaluateAll(els=>els.filter(el=>el.getBoundingClientRect().width>0).map(el=>el.getBoundingClientRect().width))
  assert.ok(inboxHeaderActionBoxes.length>=1&&inboxHeaderActionBoxes.every(w=>w<=36),`Inbox terminal right-side header buttons must be compact (<=36px, got ${JSON.stringify(inboxHeaderActionBoxes)}) (${width}px)`)
  await panel.locator('.xterm').waitFor({state:'visible'})
  terminalBox=await panel.locator('[data-work-terminal]').boundingBox()
  assert.ok(terminalBox.height>650)
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor()
  await page.screenshot({path:path.join(output,`terminal-${width}.png`)})
  // Test native terminal drag & drop file upload
  const terminalElement=panel.locator('[aria-label="Terminal sesi"]')
  await terminalElement.evaluate(el=>{
    const dt=new DataTransfer()
    dt.items.add(new File(['mock-bytes'],'screenshot.png',{type:'image/png'}))
    el.dispatchEvent(new DragEvent('dragenter',{bubbles:true,cancelable:true,dataTransfer:dt}))
  })
  const dragOverlay=panel.locator('[role="region"][aria-label="Lepaskan file untuk upload ke workspace"]')
  await dragOverlay.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await dragOverlay.isVisible(),true)
  await page.screenshot({path:path.join(output,`terminal-drag-${width}.png`)})
  await terminalElement.evaluate(el=>{
    const dt=new DataTransfer()
    dt.items.add(new File(['mock-bytes'],'screenshot.png',{type:'image/png'}))
    el.dispatchEvent(new DragEvent('drop',{bubbles:true,cancelable:true,dataTransfer:dt}))
  })
  await page.waitForTimeout(600)
  await page.screenshot({path:path.join(output,`terminal-dropped-${width}.png`)})
  // Verify completed task terminal: blurred backdrop + centered summary modal + no reconnect banner or composer
  sessionStatus='succeeded'
  workTaskOverride={
    ...baseTask,
    status:'done',
    summary:'Perubahan berhasil diterapkan dan semua pengujian terkait lulus bersih.',
    completed_at:now,
    latest_attempt:{...attempt,status:'succeeded',finished_at:now},
  }
  const completionModal=panel.getByTestId('terminal-completion-modal')
  await completionModal.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await panel.locator('[data-terminal-blurred="true"]').count(),1,`Completed terminal output must be blurred behind modal (${width}px)`)
  assert.ok((await panel.getByTestId('terminal-completion-summary').textContent())?.includes('Perubahan berhasil diterapkan'),`Completion modal must show clean summary (${width}px)`)
  assert.equal(await panel.getByText('Menyambungkan ulang',{exact:false}).count(),0,`Reconnect banner must not appear when session ended (${width}px)`)
  assert.equal(await panel.getByPlaceholder('Ketik perintah atau input...').count(),0,`Terminal composer must be hidden when session ended (${width}px)`)
  await page.screenshot({path:path.join(output,`terminal-completed-${width}.png`)})
  await panel.getByTestId('terminal-completion-view-logs').click()
  await completionModal.waitFor({state:'detached',timeout:setupTimeoutMs})
  assert.equal(await panel.locator('[data-terminal-blurred="true"]').count(),0,`Terminal output must unblur when viewing logs (${width}px)`)
  await panel.getByTestId('terminal-reopen-summary').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await panel.getByText('Menyambungkan ulang',{exact:false}).count(),0,`Reconnect banner must stay hidden in log view (${width}px)`)
  assert.equal(await panel.getByPlaceholder('Ketik perintah atau input...').count(),0,`Terminal composer must stay hidden in log view (${width}px)`)
  await page.waitForTimeout(250)
  assert.equal(await panel.locator('header [data-terminal-status-badge]').count(),1,`Terminal header must show stopped/completed status badge when modal is dismissed (${width}px)`)
  await page.screenshot({path:path.join(output,`terminal-completed-logs-${width}.png`)})
  await panel.getByTestId('terminal-reopen-summary').click()
  await completionModal.waitFor({state:'visible',timeout:setupTimeoutMs})
  await panel.getByTestId('terminal-completion-back').click()
  await panel.waitFor({state:'detached',timeout:setupTimeoutMs})
  }
  if(wantsArea('session')){
  workTaskOverride=null
  sessionStatus='running'
  sessionLoading=false
  terminalReadOnly=true
  terminalHandshakeMode='watch'
  const priorTakeovers=terminalTakeovers
  const priorInputs=receivedTerminalInputs.length
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  const remoteStatus=page.locator('[data-terminal-readonly-reason]')
  await remoteStatus.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await remoteStatus.textContent(),'Terminal hanya baca')
  const remoteOutput=page.locator('.xterm-screen').getByText('Instabox runner connected',{exact:false})
  await remoteOutput.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await page.locator('#terminal_composer_input').count(),0,'The remote terminal must not offer a command composer')
  await page.locator('.xterm-screen').click()
  await page.keyboard.type('unwanted input')
  assert.equal(terminalTakeovers,priorTakeovers,'The remote terminal must stay in watch mode after a click')
  assert.equal(receivedTerminalInputs.length,priorInputs,'The remote terminal must not send keyboard input')
  await page.screenshot({path:path.join(output,`remote-terminal-watch-${width}.png`)})
  terminalReadOnly=false
  terminalHandshakeMode='interactive'
  sessionLoading=true
  releaseSession=null
  // Exercise the actual session component across the state transition which
  // exposes conditional hook errors. No Owner credentials or backend writes.
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('[role="status"] h3').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(typeof releaseSession,'function')
  const rendered=Promise.race([page.locator('[aria-label="Task session"]').waitFor({state:'visible',timeout:setupTimeoutMs}),new Promise((_,reject)=>page.once('pageerror',reject))])
  releaseSession()
  await rendered
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor()
  const fullTaskFetchesBeforePoll=taskDetailRequests.get('work')||0
  const compactStateFetchesBeforePoll=taskRefreshStateRequests.filter(id=>id==='work').length
  await page.waitForTimeout(4300)
  assert.ok(taskRefreshStateRequests.filter(id=>id==='work').length>compactStateFetchesBeforePoll,'Active task refresh must poll its compact change state')
  assert.equal(taskDetailRequests.get('work')||0,fullTaskFetchesBeforePoll,'Unchanged task state must not reload the full attempt and activity history')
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
  console.log('TERMINAL_FIT',width,JSON.stringify({...terminalFit,reportedCols:receivedTerminalGrids.map(g=>g.cols),resizedCols:receivedTerminalResizes.map(g=>g.cols)}))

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
  activeTerminalSessionsFixture=[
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
  const beforeFollowup = receivedTerminalInputs.length
  const projectTerminalScreen = page.locator('.xterm-screen')
  await projectTerminalScreen.click()
  const projectTerminalInput = page.locator('.xterm-helper-textarea')
  await projectTerminalInput.pressSequentially(followup)
  await projectTerminalInput.press('Enter')
  const followupFrames = () => receivedTerminalInputs.slice(beforeFollowup).join('')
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
  activeTerminalSessionsFixture=[]
  await page.goto(new URL('/projects/project/tasks/work/sessions/attempt',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
  // A live PTY in watch mode is fully writable after the first keystroke. Opening
  // the session must show a calm loader until it attaches, and the composer must
  // never claim there is no live terminal when there is one.
  terminalHandshakeMode='watch'
  terminalHandshakeDelayMs=3500
  pendingTerminalHandshake=null
  await page.goto(new URL('/projects/project/tasks/work/sessions/latest',origin).href,{waitUntil:'domcontentloaded'})
  await page.locator('[aria-label="Task session"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  const bootLoader=page.locator('[data-terminal-booting]')
  await bootLoader.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await page.locator('[data-terminal-readonly-reason]').count(),0,`A still-attaching session must not be described as log-only (${width}px)`)
  await page.screenshot({path:path.join(output,`session-loading-${width}.png`)})
  for(let waited=0;typeof pendingTerminalHandshake!=='function'&&waited<15000;waited+=100)await page.waitForTimeout(100)
  assert.equal(typeof pendingTerminalHandshake,'function','Fixture must hold the handshake so the boot state is inspected')
  pendingTerminalHandshake()
  await page.locator('.xterm-screen').getByText('Application workflow verification ready.',{exact:false}).waitFor({timeout:setupTimeoutMs})
  await bootLoader.waitFor({state:'detached',timeout:setupTimeoutMs})
  assert.equal(await page.locator('[data-terminal-readonly-reason]').count(),0,`A live watch-mode terminal must not claim there is no terminal (${width}px)`)
  await page.screenshot({path:path.join(output,`session-watch-live-${width}.png`)})
  terminalHandshakeMode='interactive'
  terminalHandshakeDelayMs=0
  pendingTerminalHandshake=null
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
    const inputsBefore=(await Promise.resolve(receivedTerminalInputs.length))
    await accessory.getByRole('button',{name:'ESC',exact:true}).click()
    await page.waitForTimeout(200)
    assert.ok(receivedTerminalInputs.slice(inputsBefore).includes('\x1b'),'ESC key must inject the ESC byte into the PTY')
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
  sessionStatus='succeeded'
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
  interruptedTerminalSocket.close({code:1012})
  // Prove the second socket painted output while the attempt history stayed unchanged.
  await session.locator('.xterm-screen').getByText('go test ./internal/server — still running',{exact:false}).waitFor({state:'visible'})
  assert.equal(interruptedTerminalDials,2)
  assert.equal(await stoppedBanner.count(),0)
  await session.locator('#terminal_composer_input').waitFor({state:'visible'})
  await page.screenshot({path:path.join(output,`terminal-reconnected-${width}.png`)})
  interruptedTerminalLive=false
  interruptedTerminalSocket.close({code:1000})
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

  // Verify StudioView canvas and auto-expand at /studio
  if(wantsArea('studio')){
  await page.goto(new URL('/studio', origin).href, { waitUntil: 'domcontentloaded' })
  const studioGoal = page.locator('#studio-goal')
  await studioGoal.waitFor({ state: 'visible' })
  const initialStudioHeight = await studioGoal.evaluate(el => el.getBoundingClientRect().height)
  assert.ok(initialStudioHeight >= 104, 'Studio goal textarea must have minimum 104px height')
  if(width===390){
    const bottomNav = page.locator('nav.bottom-navigation')
    await bottomNav.waitFor({ state: 'visible' })
    const activeBottomStudio = bottomNav.locator('[data-testid="bottom-nav-studio"][aria-current="page"]')
    await activeBottomStudio.waitFor({ state: 'visible' })
    const activeAccentColors = await activeBottomStudio.evaluate(el => {
      const circle = el.querySelector('[data-action-trigger="true"]')
      const svg = circle?.querySelector('svg')
      return {
        btnColor: getComputedStyle(el).color,
        circleBg: circle ? getComputedStyle(circle).backgroundColor : null,
        svgColor: svg ? getComputedStyle(svg).color : null,
      }
    })
    assert.ok(activeAccentColors.circleBg && activeAccentColors.circleBg !== 'rgba(0, 0, 0, 0)' && activeAccentColors.circleBg !== 'transparent' && !activeAccentColors.circleBg.includes('/'), `Active (+) circle must use opaque solid primary background, got ${activeAccentColors.circleBg}`)
    assert.notEqual(activeAccentColors.svgColor, activeAccentColors.btnColor, 'Active (+) icon must contrast with solid primary circle')
    await bottomNav.screenshot({ path: path.join(output, 'mobile-navigation-active-studio.png') })
  }
  if(width>=1200){
    const desktopNav = page.locator('nav.primary-navigation')
    await desktopNav.waitFor({ state: 'visible' })
    const activeStudio = desktopNav.locator('.nav-action[aria-current="page"]')
    await activeStudio.waitFor({ state: 'visible' })
    assert.equal(await activeStudio.getAttribute('data-nav-tone'), 'studio', 'Active nav item must be studio')
    await desktopNav.screenshot({ path: path.join(output, 'desktop-navigation-active-studio.png') })
  }
  await page.screenshot({ path: path.join(output, `studio-${width}.png`) })

  // Verify StudioProjectSelector single-select dropdown behavior
  const projectPill = page.locator('#studio-project-selector-pill')
  await projectPill.waitFor({ state: 'visible' })
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Closed dropdown must display selected project name')
  assert.equal(await projectPill.getAttribute('aria-expanded'), 'false', 'Closed dropdown must report aria-expanded=false')
  const closedAriaLabel = await projectPill.getAttribute('aria-label')
  assert.ok(closedAriaLabel && closedAriaLabel.includes('cuan'), `Screen reader label must include selected project name, got ${closedAriaLabel}`)

  await projectPill.click()
  const projectListbox = page.locator('div[role="listbox"]')
  await projectListbox.waitFor({ state: 'visible' })
  assert.equal(await projectPill.getAttribute('aria-expanded'), 'true', 'Open dropdown must report aria-expanded=true')
  assert.equal(await projectListbox.getAttribute('aria-multiselectable'), null, 'Listbox must not be multiselectable')
  assert.equal(await projectListbox.locator('button[role="option"]:has-text("Default")').count(), 0, 'System Default project must stay hidden')
  assert.equal(await projectListbox.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Exactly one project may be selected')
  assert.equal(await projectListbox.locator('button[role="option"]:has-text("Hubungkan"), button[role="option"]:has-text("Connect")').count(), 0, 'Connect new project action must stay separate from selectable options')
  assert.ok(await projectListbox.evaluate(el => { const r = el.getBoundingClientRect(); return r.left >= 0 && r.right <= window.innerWidth }), `Project dropdown must stay inside ${width}px viewport`)
  await page.screenshot({ path: path.join(output, `studio-project-dropdown-${width}.png`) })

  // Escape closes without changing selection and restores focus to trigger
  await page.keyboard.press('Escape')
  assert.equal(await projectListbox.count(), 0, 'Escape must close project dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Escape must not change selected project')
  assert.equal(await page.evaluate(() => document.activeElement?.id || ''), 'studio-project-selector-pill', 'Escape must return focus to trigger button')

  // Clicking outside closes without changing selection
  await projectPill.click()
  await projectListbox.waitFor({ state: 'visible' })
  await page.mouse.click(16, 16)
  assert.equal(await projectListbox.count(), 0, 'Clicking outside must close project dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Clicking outside must not change selected project')

  // Keyboard navigation + selecting replaces previous selection and closes dropdown
  await projectPill.focus()
  await page.keyboard.press('ArrowDown')
  await projectListbox.waitFor({ state: 'visible' })
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  assert.equal(await projectListbox.count(), 0, 'Selecting a project via keyboard must close dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan-landing', 'Selecting cuan-landing must replace cuan (single-select)')

  // Clicking another option replaces previous selection and closes dropdown
  await projectPill.click()
  await projectListbox.waitFor({ state: 'visible' })
  assert.equal(await projectListbox.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Only cuan-landing should be selected')
  await projectListbox.locator('button[role="option"]', { hasText: 'cuan-docs' }).click()
  assert.equal(await projectListbox.count(), 0, 'Selecting cuan-docs must close dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan-docs', 'Selecting cuan-docs must replace cuan-landing')

  await studioGoal.fill('Target pekerjaan baru:\n1. Integrasi API\n2. Penyesuaian layout\n3. Verifikasi otomatis\n4. Dokumentasi lengkap\n5. Pengujian di perangkat nyata')
  const expandedStudioHeight = await studioGoal.evaluate(el => el.getBoundingClientRect().height)
  assert.ok(expandedStudioHeight > initialStudioHeight, 'Studio goal textarea must smoothly auto-expand when typing multiple lines')
  await page.screenshot({ path: path.join(output, `studio-expanded-${width}.png`) })

  // Submitting sends single project_id (no project_ids array)
  lastStudioGoalPayload = null
  await page.locator('button[type="submit"]').click()
  await page.waitForFunction(() => document.querySelector('#studio-goal')?.value === '')
  assert.ok(lastStudioGoalPayload, 'Submitting Studio goal must POST /api/v1/studio/goals')
  assert.equal(lastStudioGoalPayload.project_id, 'proj-docs', 'Submitted goal must include single selected project_id')
  assert.equal(lastStudioGoalPayload.project_ids, undefined, 'Submitted goal must not include multi-select project_ids')
  }

  const settingsNav = page.locator('nav[aria-label="Navigasi pengaturan"], nav[aria-label="Settings navigation"]')
  const settingsSignOut = settingsNav.getByTestId('settings-sign-out')
  // Verify Settings page: Workspace & System at top, Personal Account & Sign out at bottom, General active on desktop
  if(wantsArea('settings')){
  await page.goto(new URL('/settings', origin).href, { waitUntil: 'domcontentloaded' })
  await settingsNav.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await settingsSignOut.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const categoryTitles = await settingsNav.locator('h3').allInnerTexts()
  assert.equal(categoryTitles.length, 4, `Settings must render 4 categories, got ${JSON.stringify(categoryTitles)}`)
  assert.ok(/WORKSPACE\s*&\s*(SISTEM|SYSTEM)/i.test(categoryTitles[0]), `First Settings category must be Workspace & System, got "${categoryTitles[0]}"`)
  assert.ok(/AI/i.test(categoryTitles[1]), `Second Settings category must be AI Intelligence & Memory, got "${categoryTitles[1]}"`)
  assert.ok(/KONEKTIVITAS|CONNECTIVITY/i.test(categoryTitles[2]), `Third Settings category must be Connectivity & Relations, got "${categoryTitles[2]}"`)
  assert.ok(/AKUN\s*PERSONAL|PERSONAL\s*ACCOUNT/i.test(categoryTitles[3]), `Last Settings category must be Personal Account, got "${categoryTitles[3]}"`)
  const lastCategoryHasSignOut = await settingsNav.locator('> div').last().getByTestId('settings-sign-out').count()
  assert.equal(lastCategoryHasSignOut, 1, 'Sign out button must live inside the last (Personal Account) Settings category')
  const lastNavLinkBox = await settingsNav.locator('a').last().boundingBox()
  const signOutBox = await settingsSignOut.boundingBox()
  assert.ok(lastNavLinkBox && signOutBox && signOutBox.y > lastNavLinkBox.y, 'Sign out button must appear below the last Settings link')
  if (width >= 1200) {
    const desktopNav = page.locator('nav.primary-navigation')
    const activeSettings = desktopNav.locator('> .border-t .nav-action[data-nav-tone="settings"][aria-current="page"]')
    await activeSettings.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const activeSettingsItem = settingsNav.locator('a[aria-current="page"]')
    await activeSettingsItem.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    assert.equal(await activeSettingsItem.getAttribute('href'), '/settings/general', 'Desktop /settings must activate General (Umum) by default')
  }
  await page.screenshot({ path: path.join(output, `settings-${width}.png`), fullPage: true })
  if (width < 1200) {
    await settingsSignOut.evaluate((el) => {
      let scroller = el.parentElement
      while (scroller && scroller !== document.documentElement) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight) {
          scroller.scrollTop = scroller.scrollHeight
          break
        }
        scroller = scroller.parentElement
      }
    })
    const bottomNavBox = await page.locator('nav.bottom-navigation').boundingBox()
    const signOutAfterScrollBox = await settingsSignOut.boundingBox()
    assert.ok(
      bottomNavBox && signOutAfterScrollBox && signOutAfterScrollBox.y + signOutAfterScrollBox.height <= bottomNavBox.y + 1,
      `Mobile Sign out button must scroll completely clear above the bottom navigation bar (signOut=${JSON.stringify(signOutAfterScrollBox)}, bottomNav=${JSON.stringify(bottomNavBox)})`,
    )
    await page.screenshot({ path: path.join(output, `settings-bottom-${width}.png`), fullPage: true })
  }

  if(shouldCapture(path.join(output,`apps-skills-${width}.png`))){
    await page.goto(new URL('/settings/apps-skills', origin).href, { waitUntil: 'domcontentloaded' })
    const setupNotice=page.getByTestId('google-oauth-setup-required')
    await setupNotice.waitFor({state:'visible'})
    await setupNotice.getByText('Google Workspace perlu disiapkan sekali sebelum bisa disambungkan.',{exact:true}).waitFor({state:'visible'})
    const googleAdminSetup=page.getByTestId('google-oauth-admin-setup')
    const googleAdminSummary=googleAdminSetup.locator('summary')
    await googleAdminSummary.waitFor({state:'visible'})
    assert.equal(await googleAdminSummary.innerText(),'Pengaturan OAuth Google Workspace','Google setup should be one calm progressive disclosure')
    assert.equal(await googleAdminSetup.locator('form').count(),1,'Owner setup must expose a real saved-configuration form')
    await googleAdminSetup.getByText('Buat klien OAuth aplikasi Web di Google Cloud, lalu masukkan ID dan rahasianya di sini. Cuan mengenkripsi rahasia dan tidak akan menampilkannya lagi.',{exact:true}).waitFor({state:'visible'})
    const googleRedirectURI=new URL('/api/v1/integrations/google-workspace/oauth/callback',origin).href
    assert.equal(await googleAdminSetup.getByTestId('google-oauth-redirect-url').inputValue(),googleRedirectURI,'Google callback must be generated from the active Cuan origin')
    for (const appId of ['google_sheets','google_drive','google_tasks','google_gmail','google_calendar','google_docs','google_chat','google_slides','google_people']) {
      assert.equal(await page.getByTestId(`connect-btn-${appId}`).count(),0,`${appId} must not offer a dead-end connect action before Google setup is saved`)
    }
    checks.push({width,apps_skills_google_oauth_setup_details:true})
    if (shouldCapture(path.join(output,`apps-skills-${width}.png`))) {
      await page.screenshot({path:path.join(output,`apps-skills-${width}.png`),fullPage:true})
    }
    await googleAdminSetup.getByTestId('google-oauth-client-id').fill('fixture-google-client.apps.googleusercontent.com')
    await googleAdminSetup.getByTestId('google-oauth-client-secret').fill('fixture-google-client-secret')
    const saveGoogleOAuthResponse=page.waitForResponse(response=>response.url().includes('/api/v1/integrations/google-workspace/oauth/config')&&response.request().method()==='PUT')
    await googleAdminSetup.getByTestId('save-google-oauth-setup').click()
    const savedGoogleOAuthResponse=await saveGoogleOAuthResponse
    assert.equal(savedGoogleOAuthResponse.status(),200,'Google OAuth settings must save through the owner settings API')
    assert.deepEqual(lastGoogleOAuthConfigPayload,{
      client_id:'fixture-google-client.apps.googleusercontent.com',
      client_secret:'fixture-google-client-secret',
      redirect_url:googleRedirectURI,
    },'Google setup must save its client values and canonical callback URL')
    assert.equal(await googleAdminSetup.getByTestId('google-oauth-client-secret').inputValue(),'','Saved client secret must be cleared from the form')
    assert.equal((await page.locator('body').innerText()).includes('fixture-google-client-secret'),false,'Client secret must not be echoed by the page after saving')
    for (const appId of ['google_sheets','google_drive','google_tasks','google_gmail','google_calendar','google_docs','google_chat','google_slides','google_people']) {
      assert.equal(await page.getByTestId(`connect-btn-${appId}`).count(),1,`${appId} must become connectable after shared setup is saved`)
    }
    await page.getByText('Google Sheets',{exact:true}).first().waitFor({state:'visible'})
    await page.getByTestId('app-card-google_sheets').evaluate((el) => {
      let scroller = el.parentElement
      while (scroller && scroller !== document.documentElement) {
        const oy = getComputedStyle(scroller).overflowY
        if ((oy === 'auto' || oy === 'scroll') && scroller.scrollHeight > scroller.clientHeight) {
          scroller.scrollTop = 0
          break
        }
        scroller = scroller.parentElement
      }
    })
    const addMCPConnector = page.getByRole('button', { name: 'Hubungkan alat', exact: true })
    await addMCPConnector.waitFor({ state: 'visible' })
    await addMCPConnector.click()
    const mcpModal = page.getByTestId('remote-mcp-modal')
    await mcpModal.waitFor({ state: 'visible' })
    await mcpModal.getByRole('heading', { name: 'Hubungkan alat dari layanan lain', exact: true }).waitFor({ state: 'visible' })
    const advancedMCPSettings = mcpModal.getByTestId('remote-mcp-advanced-toggle')
    assert.equal(await advancedMCPSettings.getAttribute('aria-expanded'), 'false', 'New MCP connectors must open with advanced settings collapsed')
    const mcpName = mcpModal.locator('#remote-mcp-name')
    const mcpURL = mcpModal.locator('#remote-mcp-url')
    assert.equal(await mcpURL.count(), 1, 'The endpoint URL must stay visible in the simple setup')
    assert.equal(await mcpModal.locator('#remote-mcp-project').count(), 1, 'Project scope must stay visible in the simple setup')
    assert.equal(await mcpModal.locator('#remote-mcp-transport').count(), 0, 'Transport details must be hidden until advanced settings are opened')
    assert.equal(await mcpModal.locator('#remote-mcp-apikey').count(), 0, 'Credentials must be hidden until advanced settings are opened')
    await mcpModal.getByText('Hubungkan server MCP, lalu pilih proyek Cuan yang dapat memakai alatnya. Opsi masuk dan akses jaringan privat ada di pengaturan lanjutan.', { exact: true }).waitFor({ state: 'visible' })
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-connection-${width}.png`), fullPage: true })
    await advancedMCPSettings.click()
    assert.equal(await advancedMCPSettings.getAttribute('aria-expanded'), 'true', 'The advanced disclosure must expose its open state')
    await mcpModal.locator('#remote-mcp-transport').waitFor({ state: 'visible' })
    const privateNetworkToggle = mcpModal.locator('#remote-mcp-private-network')
    await privateNetworkToggle.waitFor({ state: 'visible' })
    await mcpModal.getByText('Konektor ini dapat menjangkau alamat privat di host Cuan. Aktifkan hanya untuk server MCP tepercaya.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await privateNetworkToggle.isChecked(), false, 'Private network access must remain off by default for a new connector')
    await privateNetworkToggle.check()
    const headerName = mcpModal.locator('#remote-mcp-header-name-0')
    const headerValue = mcpModal.locator('#remote-mcp-header-value-0')
    await mcpName.fill('Catatan proyek')
    await mcpURL.fill('https://mcp.example.test/mcp')
    await headerName.fill('X-API-Key')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await mcpModal.getByRole('alert').getByText('Isi nama dan nilai untuk setiap header tambahan.').waitFor({ state: 'visible' })
    await headerValue.fill('fixture-secret-value')
    assert.equal(await mcpModal.getByRole('alert').count(), 0, 'Correcting the custom header must clear the stale validation message')
    await mcpModal.getByRole('button', { name: 'Tambah header lain', exact: true }).click()
    const secondHeaderName = mcpModal.locator('#remote-mcp-header-name-1')
    await secondHeaderName.fill('X-API-Key')
    await mcpModal.locator('#remote-mcp-header-value-1').fill('fixture-tenant-value')
    assert.equal(await mcpModal.getByTestId('remote-mcp-header-row').count(), 2, 'MCP connector form must support multiple custom headers')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await mcpModal.getByRole('alert').getByText('Setiap header autentikasi harus memiliki nama yang unik.').waitFor({ state: 'visible' })
    await secondHeaderName.fill('X-Tenant-ID')
    assert.equal(await mcpModal.getByRole('alert').count(), 0, 'Correcting duplicate header names must clear the validation message')
    await mcpModal.getByRole('button', { name: 'Tambah header lain', exact: true }).waitFor({ state: 'visible' })
    await mcpModal.getByTestId('submit-remote-mcp-btn').waitFor({ state: 'visible' })
    await mcpModal.getByRole('button', { name: 'Batal', exact: true }).waitFor({ state: 'visible' })
    await mcpModal.getByText('Hubungkan server MCP, lalu pilih proyek Cuan yang dapat memakai alatnya. Opsi masuk dan akses jaringan privat ada di pengaturan lanjutan.', { exact: true }).waitFor({ state: 'visible' })
    await headerName.waitFor({ state: 'visible' })
    await headerValue.waitFor({ state: 'visible' })
    const modalBox = await mcpModal.boundingBox()
    assert.ok(modalBox && modalBox.x >= 0 && modalBox.y >= 0 && modalBox.x + modalBox.width <= width + 1,
      `MCP connection dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(modalBox)})`)
    const connectMCPResponse = page.waitForResponse(response => response.url().includes('/api/v1/apps/connect-remote') && response.request().method() === 'POST')
    await mcpModal.getByTestId('submit-remote-mcp-btn').click()
    await connectMCPResponse
    await mcpModal.waitFor({ state: 'detached' })
    assert.deepEqual(lastRemoteMCPPayload?.headers, {'X-API-Key':'fixture-secret-value','X-Tenant-ID':'fixture-tenant-value'}, 'Connector request must submit every custom authentication header')
    assert.equal(lastRemoteMCPPayload?.allow_private_network, true, 'Manual MCP connections must submit the explicit per-connector network permission')
    await page.getByRole('status').getByText('Konektor MCP berhasil terhubung.', { exact: true }).waitFor({ state: 'visible' })
    const contextCard = page.getByTestId('app-card-remote-mcp-example')
    await contextCard.getByText('Catatan proyek', { exact: true }).waitFor({ state: 'visible' })
    await contextCard.getByText('Menyediakan sumber informasi atau prompt bagi agen.', { exact: true }).waitFor({ state: 'visible' })
    await contextCard.getByTestId('app-capabilities-btn-remote-mcp-example').click()
    const contextDrawer = page.getByTestId('app-detail-drawer')
    await contextDrawer.getByRole('heading', { name: 'Tool yang dapat dijalankan', exact: true }).waitFor({ state: 'visible' })
    await contextDrawer.getByText('Konektor ini menyediakan sumber informasi atau prompt.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await contextDrawer.getByTestId('app-detail-capabilities-list').count(), 0, 'Context-only MCP connector must not advertise an executable tool')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-context-${width}.png`), fullPage: true })
    await contextDrawer.getByTestId('app-detail-drawer-close').click()
    await contextDrawer.waitFor({ state: 'hidden' })
    connectedContextApp=null
    checks.push({width,apps_skills_mcp_context_only:true})
    checks.push({width,apps_skills_mcp_custom_header_form:true})
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const oauthMCPModal = page.getByTestId('remote-mcp-modal')
    await oauthMCPModal.waitFor({ state: 'visible' })
    await oauthMCPModal.locator('#remote-mcp-name').fill('OAuth connector')
    await oauthMCPModal.locator('#remote-mcp-url').fill('https://oauth-mcp.example.test/mcp')
    await oauthMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await oauthMCPModal.locator('#remote-mcp-auth-mode').selectOption('oauth')
    const oauthPrivateNetworkToggle = oauthMCPModal.locator('#remote-mcp-private-network')
    await oauthPrivateNetworkToggle.waitFor({ state: 'visible' })
    await oauthPrivateNetworkToggle.check()
    await oauthMCPModal.getByText('Cuan akan membuka halaman masuk penyedia. Akses disimpan dengan aman di instalasi Cuan ini.', { exact: true }).waitFor({ state: 'visible' })
    assert.equal(await oauthMCPModal.locator('#remote-mcp-transport option[value="sse"]').isDisabled(), true, 'OAuth sign-in must keep the standard Streamable HTTP transport selected')
    assert.equal(await oauthMCPModal.locator('#remote-mcp-apikey').count(), 0, 'OAuth sign-in must not ask users to paste a token')
    assert.equal(await oauthMCPModal.getByTestId('remote-mcp-oauth-client-setup').locator('#remote-mcp-oauth-client-id').isVisible(), false, 'Pre-registered OAuth client details must stay collapsed by default')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').waitFor({ state: 'visible' })
    const oauthModalBox = await oauthMCPModal.boundingBox()
    assert.ok(oauthModalBox && oauthModalBox.x >= 0 && oauthModalBox.y >= 0 && oauthModalBox.x + oauthModalBox.width <= width + 1,
      `MCP OAuth dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(oauthModalBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-oauth-connection-${width}.png`), fullPage: true })
    const oauthClientSetup = oauthMCPModal.getByTestId('remote-mcp-oauth-client-setup')
    await oauthClientSetup.locator('summary').click()
    const oauthCallbackURL = oauthClientSetup.getByTestId('remote-mcp-oauth-callback-url')
    await oauthCallbackURL.waitFor({ state: 'visible' })
    assert.equal(await oauthCallbackURL.inputValue(), new URL('/api/v1/apps/connect-remote/oauth/callback', origin).href, 'The OAuth setup must show the callback URL owned by this Cuan installation')
    const oauthClientSecret = oauthClientSetup.getByTestId('remote-mcp-oauth-client-secret')
    await oauthClientSecret.fill('fixture-mcp-client-secret')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').click()
    await oauthMCPModal.getByRole('alert').getByText('Isi client ID OAuth sebelum secret-nya.', { exact: true }).waitFor({ state: 'visible' })
    await oauthClientSetup.getByTestId('remote-mcp-oauth-client-id').fill('fixture-mcp-client-id')
    assert.equal(await oauthMCPModal.getByRole('alert').count(), 0, 'Providing the client ID must clear the incomplete credential message')
    assert.equal(await oauthClientSecret.getAttribute('type'), 'password', 'Pre-registered OAuth client secrets must be masked')
    assert.equal((await page.locator('body').innerText()).includes('fixture-mcp-client-secret'), false, 'Pre-registered OAuth client secrets must not appear in page text')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-oauth-client-setup-${width}.png`), fullPage: true })
    const signInPopupPromise = page.waitForEvent('popup')
    await oauthMCPModal.getByTestId('submit-remote-mcp-btn').click()
    const signInPopup = await signInPopupPromise
    await oauthMCPModal.waitFor({ state: 'detached' })
    assert.deepEqual(lastRemoteMCPOAuthPayload, {
      name: 'OAuth connector', base_url: 'https://oauth-mcp.example.test/mcp', transport: 'http', allow_private_network: true,
      oauth_client_id: 'fixture-mcp-client-id', oauth_client_secret: 'fixture-mcp-client-secret',
    }, 'OAuth flow must submit only the generic MCP server configuration')
    await signInPopup.close().catch(() => undefined)
    checks.push({width,apps_skills_mcp_oauth_sign_in:true})
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const stdioMCPModal = page.getByTestId('remote-mcp-modal')
    await stdioMCPModal.waitFor({ state: 'visible' })
    await stdioMCPModal.getByRole('heading', { name: 'Hubungkan alat dari layanan lain', exact: true }).waitFor({ state: 'visible' })
    await stdioMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await stdioMCPModal.locator('#remote-mcp-transport').selectOption('stdio')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-private-network').count(), 0, 'Local stdio connections must not expose a remote-network permission')
    await stdioMCPModal.getByText('Jalankan layanan alat yang sudah terpasang di server Cuan.', { exact: true }).waitFor({ state: 'visible' })
    const stdioScopeAtTop = await stdioMCPModal.locator('#remote-mcp-project').boundingBox()
    const stdioModalAtTop = await stdioMCPModal.boundingBox()
    assert.ok(stdioScopeAtTop && stdioModalAtTop && stdioScopeAtTop.y >= stdioModalAtTop.y && stdioScopeAtTop.y + stdioScopeAtTop.height <= stdioModalAtTop.y + stdioModalAtTop.height,
      `Project scope must be visible in the simple MCP setup (scope=${JSON.stringify(stdioScopeAtTop)}, modal=${JSON.stringify(stdioModalAtTop)})`)
    await stdioMCPModal.locator('#remote-mcp-name').fill('Local MCP fixture')
    await stdioMCPModal.locator('#remote-mcp-command').fill('npx')
    await stdioMCPModal.locator('#remote-mcp-args').fill('-y\n@fixture/example-mcp')
    await stdioMCPModal.locator('#stdio-mcp-env-name-0').fill('API_KEY')
    await stdioMCPModal.locator('#stdio-mcp-env-value-0').fill('fixture-private-value')
    const secretFixtureFile = path.join(output, 'fixture-private-signing-key.pem')
    await fs.writeFile(secretFixtureFile, 'fixture-private-signing-key-content\n', {mode:0o600})
    await stdioMCPModal.locator('#stdio-mcp-secret-file-name-0').fill('SIGNING_KEY_FILE')
    const secretFileInput = stdioMCPModal.locator('#stdio-mcp-secret-file-value-0')
    await secretFileInput.setInputFiles(secretFixtureFile)
    await stdioMCPModal.getByRole('button', { name: 'Hapus file privat yang dipilih', exact: true }).waitFor({ state: 'visible' })
    assert.equal(await secretFileInput.evaluate(input => input.files?.[0]?.name), 'fixture-private-signing-key.pem', 'Selected private file must remain visible in the native file control')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-auth-mode').count(), 0, 'Local stdio connections must not show remote HTTP authentication')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-url').count(), 0, 'Local stdio connections must not ask for a remote URL')
    assert.equal(await stdioMCPModal.locator('#stdio-mcp-env-value-0').getAttribute('type'), 'password', 'Local MCP environment values must be masked')
    assert.equal(await stdioMCPModal.getByTestId('stdio-mcp-env-row').count(), 1, 'Local MCP form must expose environment variable rows')
    assert.equal(await stdioMCPModal.getByTestId('stdio-mcp-secret-files').count(), 1, 'Local MCP form must expose private credential file setup')
    assert.equal(await page.getByText('fixture-private-signing-key-content', { exact: true }).count(), 0, 'Private file contents must never be rendered into the settings UI')
    assert.equal(await stdioMCPModal.locator('#remote-mcp-project').count(), 1, 'Local MCP connectors must keep project scoping')
    const stdioModalBox = await stdioMCPModal.boundingBox()
    assert.ok(stdioModalBox && stdioModalBox.x >= 0 && stdioModalBox.y >= 0 && stdioModalBox.x + stdioModalBox.width <= width + 1,
      `Local MCP dialog must fit inside the ${width}px viewport (modal=${JSON.stringify(stdioModalBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-stdio-${width}.png`), fullPage: true })
    await stdioMCPModal.getByTestId('stdio-mcp-secret-files').scrollIntoViewIfNeeded()
    await secretFileInput.waitFor({ state: 'visible' })
    const secretFileBox = await secretFileInput.boundingBox()
    assert.ok(secretFileBox && secretFileBox.width > 0 && secretFileBox.height > 0, 'Private file picker must be visible in the local MCP setup')
    await page.screenshot({ path: path.join(output, `apps-skills-mcp-secret-files-${width}.png`), fullPage: true })
    if (width === 390) {
      await stdioMCPModal.getByTestId('remote-mcp-modal-content').evaluate((el) => { el.scrollTop = el.scrollHeight })
      const modalAfterScrollBox = await stdioMCPModal.boundingBox()
      const submitAfterScroll = stdioMCPModal.getByTestId('submit-remote-mcp-btn')
      await submitAfterScroll.waitFor({ state: 'visible' })
      const submitAfterScrollBox = await submitAfterScroll.boundingBox()
      assert.ok(submitAfterScrollBox && modalAfterScrollBox && submitAfterScrollBox.y + submitAfterScrollBox.height <= modalAfterScrollBox.y + modalAfterScrollBox.height,
        `The connect action must stay visible while the mobile stdio form is scrolled (button=${JSON.stringify(submitAfterScrollBox)}, modal=${JSON.stringify(modalAfterScrollBox)})`)
      if (shouldCapture(path.join(output, 'apps-skills-mcp-stdio-bottom-390.png'))) {
        await page.screenshot({ path: path.join(output, 'apps-skills-mcp-stdio-bottom-390.png'), fullPage: true })
      }
    }
    const connectStdioMCPResponse = page.waitForResponse(response => response.url().includes('/api/v1/apps/connect-remote') && response.request().method() === 'POST')
    await stdioMCPModal.getByTestId('submit-remote-mcp-btn').click()
    await connectStdioMCPResponse
    await stdioMCPModal.waitFor({ state: 'detached' })
    assert.equal(lastRemoteMCPPayload?.transport, 'stdio', 'Local process connector must select the stdio transport')
    assert.equal(lastRemoteMCPPayload?.allow_private_network, false, 'Local stdio connections must not submit remote-network access')
    assert.equal(lastRemoteMCPPayload?.command, 'npx', 'Local process connector must pass a command separately')
    assert.deepEqual(lastRemoteMCPPayload?.args, ['-y', '@fixture/example-mcp'], 'Local process connector must preserve one argument per line')
    assert.deepEqual(lastRemoteMCPPayload?.env, { API_KEY: 'fixture-private-value' }, 'Local process credentials must be passed as environment variables')
    assert.deepEqual(lastRemoteMCPPayload?.secret_files, { SIGNING_KEY_FILE: 'fixture-private-signing-key-content\n' }, 'Local MCP private file contents must be submitted through the encrypted connector setup')
    const stdioEndpoint = new URL(lastRemoteMCPPayload.base_url)
    assert.equal(stdioEndpoint.protocol, 'stdio:', 'Local stdio connector must use the encoded local-process endpoint scheme')
    assert.equal(stdioEndpoint.searchParams.get('cmd'), 'npx', 'Local stdio endpoint must persist the selected command')
    assert.deepEqual(stdioEndpoint.searchParams.getAll('arg'), ['-y', '@fixture/example-mcp'], 'Local stdio endpoint must persist every argument')
    await page.getByRole('button', { name: 'Hubungkan alat', exact: true }).click()
    const freshStdioMCPModal = page.getByTestId('remote-mcp-modal')
    await freshStdioMCPModal.getByTestId('remote-mcp-advanced-toggle').click()
    await freshStdioMCPModal.locator('#remote-mcp-transport').selectOption('stdio')
    assert.equal(await freshStdioMCPModal.locator('#stdio-mcp-secret-file-value-0').evaluate(input => input.files?.length || 0), 0, 'Closing a local MCP setup must clear selected credential file state')
    assert.equal(await freshStdioMCPModal.getByRole('button', { name: 'Hapus file privat yang dipilih', exact: true }).count(), 0, 'A new MCP setup must not retain the previous credential filename')
    await freshStdioMCPModal.getByRole('button', { name: 'Batal', exact: true }).click()
    await freshStdioMCPModal.waitFor({ state: 'detached' })
    checks.push({width,apps_skills_mcp_private_credential_file:true})
    await page.getByTestId('subtab-skills').click()
    await page.getByTestId('install-skill-btn').click()
    const installSkillModal = page.getByRole('dialog').filter({ has: page.getByRole('heading', { name: 'Pasang Skill Kustom', exact: true }) })
    await installSkillModal.waitFor({ state: 'visible' })
    await installSkillModal.locator('#skill-url').fill('https://skills.example.test/research/SKILL.md')
    const skillConnector = installSkillModal.locator('#skill-mcp-app')
    await skillConnector.waitFor({ state: 'visible' })
    await skillConnector.selectOption('remote-mcp-existing')
    assert.equal(await skillConnector.locator('option').count(), 2, 'Install Skill must offer only instructions-only and connected MCP choices')
    assert.equal(await installSkillModal.getByText('Skill ini akan memakai tool dari konektor tersebut. Endpoint dan kredensial tetap tersimpan di konektor.', { exact: true }).isVisible(), true, 'Connector attachment must explain endpoint and credential ownership')
    const skillInstallBox = await installSkillModal.boundingBox()
    assert.ok(skillInstallBox && skillInstallBox.x >= 0 && skillInstallBox.y >= 0 && skillInstallBox.x + skillInstallBox.width <= width + 1 && skillInstallBox.y + skillInstallBox.height <= width * 2.5,
      `Skill install dialog must remain reachable at ${width}px viewport (modal=${JSON.stringify(skillInstallBox)})`)
    await page.screenshot({ path: path.join(output, `apps-skills-install-with-mcp-${width}.png`), fullPage: true })
    lastSkillInstallPayload = null
    const installSkillResponse = page.waitForResponse(response => response.url().includes('/api/v1/skills/install') && response.request().method() === 'POST')
    await installSkillModal.getByTestId('submit-install-skill-btn').click()
    await installSkillResponse
    assert.deepEqual(lastSkillInstallPayload?.mcp_connector, { app_id: 'remote-mcp-existing' }, 'Skill install must attach only the existing connector ID, never duplicate its endpoint or credentials')
    checks.push({width,apps_skills_install_skill_attach_connected_mcp:true})
    await page.getByTestId('subtab-apps').click()
    checks.push({width,apps_skills_mcp_stdio_configuration:true})
    checks.push({width,apps_skills_google_sheets_oauth_setup_state:true})
    checks.push({width,apps_skills_google_drive_oauth_setup_state:true})
    checks.push({width,apps_skills_google_tasks_oauth_setup_state:true})
    checks.push({width,apps_skills_google_gmail_oauth_setup_state:true})
    checks.push({width,apps_skills_google_calendar_oauth_setup_state:true})
    checks.push({width,apps_skills_google_docs_oauth_setup_state:true})
    checks.push({width,apps_skills_google_chat_oauth_setup_state:true})
    checks.push({width,apps_skills_google_slides_oauth_setup_state:true})
    checks.push({width,apps_skills_google_people_oauth_setup_state:true})
    const chatCard=page.getByTestId('app-card-google_chat')
    await chatCard.scrollIntoViewIfNeeded()
    await chatCard.waitFor({state:'visible'})
    await page.getByTestId('app-card-google_chat').getByText('Google Chat',{exact:true}).waitFor({state:'visible'})
    const docsCard=page.getByTestId('app-card-google_docs')
    await docsCard.scrollIntoViewIfNeeded()
    await docsCard.waitFor({state:'visible'})
    await page.getByTestId('app-card-google_docs').getByText('Google Docs',{exact:true}).waitFor({state:'visible'})
    const slidesCard=page.getByTestId('app-card-google_slides')
    await slidesCard.scrollIntoViewIfNeeded()
    await slidesCard.waitFor({state:'visible'})
    await slidesCard.getByText('Google Slides',{exact:true}).waitFor({state:'visible'})
    const peopleCard=page.getByTestId('app-card-google_people')
    await peopleCard.scrollIntoViewIfNeeded()
    await peopleCard.waitFor({state:'visible'})
    await peopleCard.getByText('Google Contacts',{exact:true}).waitFor({state:'visible'})
    await page.screenshot({path:path.join(output,`apps-skills-workspace-${width}.png`),fullPage:true})
    await page.goto(new URL('/settings/apps-skills?google_chat_status=connected', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Chat berhasil terhubung dan siap dipakai Cuan.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_docs_status=connected_skill_disabled', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Docs berhasil terhubung. Skill-nya tetap nonaktif sesuai pengaturan Anda.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_slides_status=connected', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Slides berhasil terhubung dan siap dipakai Cuan.',{exact:true}).waitFor({state:'visible'})
    await page.goto(new URL('/settings/apps-skills?google_people_status=connected_skill_disabled', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByText('Google Contacts berhasil terhubung. Skill-nya tetap nonaktif sesuai pengaturan Anda.',{exact:true}).waitFor({state:'visible'})
    checks.push({width,apps_skills_google_oauth_skill_handoff:true})
    await page.goto(new URL('/settings', origin).href, { waitUntil: 'domcontentloaded' })
  }

  if(wantsArea('account')){
  const agentSettingsLink = settingsNav.getByRole('link', { name: /Asisten & Otak AI/ })
  const agentSettingsHref=await agentSettingsLink.getAttribute('href')
  assert.equal(agentSettingsHref,'/settings/agent','Settings navigation must link to the assistant and AI brain page')
  await page.goto(new URL(agentSettingsHref,origin).href,{waitUntil:'domcontentloaded'})
  const brainTab = page.getByRole('tab', { name: 'AI Brain', exact: true })
  const assistantTab = page.getByRole('tab', { name: 'Asisten', exact: true })
  const brainPanel = page.getByRole('tabpanel', { name: 'AI Brain', exact: true })
  const assistantPanel = page.getByRole('tabpanel', { name: 'Asisten', exact: true })
  const addBrain = page.locator('header').first().getByRole('button', { name: 'Tambah otak AI', exact: true })
  const redundantAddBrain = brainPanel.getByRole('button', { name: 'Tambah otak AI', exact: true })
  const assistantInput = assistantPanel.getByRole('textbox', { name: 'Nama asisten' })
  const saveAssistant = assistantPanel.getByRole('button', { name: 'Simpan perubahan' })
  const settingsTabs = page.getByRole('tablist', { name: 'Asisten & Otak AI' })
  const assertAgentTab = async (tab, panel) => {
    await settingsTabs.waitFor({ state: 'visible' })
    assert.deepEqual(await settingsTabs.getByRole('tab').allTextContents(), ['AI Brain', 'Asisten'])
    await page.locator('header').getByText('Asisten & Otak AI', { exact: true }).waitFor({ state: 'visible' })
    await panel.waitFor({ state: 'visible' })
    assert.equal(await tab.getAttribute('aria-selected'), 'true')
    assert.equal(await page.getByRole('tabpanel').count(), 1)
    const headerBox = await page.locator('header').first().boundingBox()
    const tabsBox = await settingsTabs.boundingBox()
    assert.ok(headerBox && tabsBox && tabsBox.y >= headerBox.y + headerBox.height - 1, `Tabs must sit unobstructed below header (tabs=${JSON.stringify(tabsBox)}, header=${JSON.stringify(headerBox)})`)
  }
  await assertAgentTab(brainTab, brainPanel)
  await addBrain.waitFor({ state: 'visible' })
  assert.equal(await addBrain.getAttribute('title'), 'Tambah otak AI')
  assert.equal(await addBrain.getAttribute('aria-label'), 'Tambah otak AI')
  assert.equal(await redundantAddBrain.count(), 0, 'Redundant Add brain button in content area must be removed when brains exist')
  const codexBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): Codex Personal$/ })
  const commandCodeBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): CommandCode Team$/ })
  const apiBrain = page.getByRole('button', { name: /^Edit (?:otak AI|brain): OpenCode API$/ })
  await codexBrain.getByText('codex@example.test', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await codexBrain.getByText('workspace-fixture').count(), 0, 'Codex should prefer email')
  await commandCodeBrain.getByText('cc-user-fixture', { exact: true }).waitFor({ state: 'visible' })
  await apiBrain.getByText(/Koneksi kunci API|API key connection/i).waitFor({ state: 'visible' })
  await page.screenshot({ path: path.join(output, `brain-identities-${width}.png`) })
  await page.evaluate(() => document.documentElement.classList.add('dark'))
  await page.waitForTimeout(120)
  await page.screenshot({ path: path.join(output, `brain-identities-dark-${width}.png`) })
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.waitForTimeout(60)
  await codexBrain.click()
  const codexUsageDialog = page.locator('dialog[open]')
  await codexUsageDialog.getByRole('meter', { name: /7 (hari|days)/ }).waitFor({ state: 'visible' })
  assert.equal(await codexUsageDialog.getByRole('meter', { name: /7 (hari|days)/ }).getAttribute('aria-valuenow'), '37')
  assert.equal(await codexUsageDialog.getByRole('meter', { name: /5 (jam|hours)/ }).getAttribute('aria-valuenow'), '82')
  await codexUsageDialog.getByText(/Terakhir diperiksa|Last checked/i).scrollIntoViewIfNeeded()
  await page.screenshot({ path: path.join(output, `codex-subscription-usage-${width}.png`) })
  await codexUsageDialog.getByRole('button', { name: 'Close drawer' }).click()
  await codexUsageDialog.waitFor({ state: 'hidden' })
  await commandCodeBrain.click()
  const brainDialog = page.locator('dialog[open]')
  await brainDialog.getByText('cc-user-fixture', { exact: true }).waitFor({ state: 'visible' })
  await page.screenshot({ path: path.join(output, `brain-identity-drawer-${width}.png`) })

  await brainDialog.getByRole('button', { name: 'Close drawer' }).click()
  await brainDialog.waitFor({ state: 'hidden' })

  await addBrain.click()
  const addDrawer = page.getByTestId('add-brain-drawer')
  for (const provider of ['OpenAI (Codex)', 'Google Gemini', 'Claude Code', 'CommandCode', 'OpenCode']) {
    await addDrawer.getByRole('button', { name: provider, exact: true }).waitFor({ state: 'visible' })
  }
  await addDrawer.getByRole('button', { name: 'Close drawer' }).click()
  await addDrawer.waitFor({ state: 'hidden' })

  await codexBrain.click()
  await codexUsageDialog.getByRole('button', { name: 'Uji balasan', exact: true }).waitFor({ state: 'visible' })
  await codexUsageDialog.getByRole('button', { name: 'Uji coba di terminal', exact: true }).waitFor({ state: 'visible' })
  const connectionCheck = page.waitForResponse(response => response.url().endsWith('/acct_codex/verify') && response.ok())
  await codexUsageDialog.getByRole('button', { name: 'Periksa koneksi', exact: true }).click()
  await connectionCheck
  const preferredModel = codexUsageDialog.getByLabel('Model pilihan', { exact: true })
  assert.equal(await preferredModel.locator('option[value=""]').textContent(), 'Otomatis')
  await preferredModel.selectOption('gpt-6.2-sol')
  const saveBrain = codexUsageDialog.getByRole('button', { name: 'Simpan perubahan', exact: true })
  await saveBrain.click()
  await saveBrain.and(page.locator(':disabled')).waitFor({ state: 'visible' })
  assert.equal(await preferredModel.inputValue(), 'gpt-6.2-sol')
  const failover = codexUsageDialog.getByRole('checkbox', { name: /Gunakan sebagai cadangan/ })
  const failoverSave = page.waitForResponse(response => response.url().endsWith('/acct_codex/failover') && response.ok())
  await failover.click()
  await failoverSave
  await failover.and(page.locator(':checked:enabled')).waitFor({ state: 'visible' })
  assert.equal(await failover.isChecked(), true)
  await codexUsageDialog.getByRole('button', { name: 'Close drawer' }).click()

  // Deep links exercise App.tsx redirects and the real settings detail branch.
  for (const [route, target] of [
    ['/agent', '/settings/agent'],
    ['/agents', '/settings/agent'],
    ['/settings/agents', '/settings/agents'],
    ['/settings/ai-providers', '/settings/ai-providers'],
    ['/account/agent', '/settings/agent'],
  ]) {
    await page.goto(new URL(route + '?tab=assistant', origin).href)
    await assertAgentTab(assistantTab, assistantPanel)
    assert.equal(new URL(page.url()).pathname, target)
    assert.equal(new URL(page.url()).searchParams.get('tab'), 'assistant')
  }
  await page.goto(new URL('/settings/agent?tab=unknown&keep=1', origin).href)
  await assertAgentTab(brainTab, brainPanel)
  await brainTab.press('ArrowRight')
  await assertAgentTab(assistantTab, assistantPanel)
  assert.equal(new URL(page.url()).search, '?tab=assistant&keep=1')
  await page.reload()
  await assertAgentTab(assistantTab, assistantPanel)
  await assistantInput.and(page.locator(':enabled')).waitFor({ state: 'visible' })
  await assistantPanel.getByText('4 terhubung · 0 menunggu kapasitas', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await assistantInput.inputValue(), 'cuan')
  assert.equal(await codexBrain.count(), 0)
  assert.equal(await addBrain.count(), 0, 'Header Add brain button must be hidden on Assistant tab')
  await page.screenshot({ path: path.join(output, `assistant-settings-${width}.png`) })
  await assistantInput.fill('Cuan Demo')
  await saveAssistant.click()
  await assistantPanel.getByRole('heading', { name: '@Cuan Demo', exact: true }).waitFor({ state: 'visible' })
  await page.reload()
  await assistantPanel.getByRole('heading', { name: '@Cuan Demo', exact: true }).waitFor({ state: 'visible' })
  assert.equal(await assistantInput.inputValue(), 'Cuan Demo')
  await page.goBack()
  await assertAgentTab(brainTab, brainPanel)
  assert.equal(new URL(page.url()).search, '?tab=unknown&keep=1')
  await apiBrain.click()
  await brainDialog.getByRole('button', { name: 'Putuskan koneksi', exact: true }).click()
  const disconnectDialog = page.getByRole('dialog', { name: 'Putuskan koneksi', exact: true })
  await disconnectDialog.getByRole('button', { name: 'Putuskan koneksi', exact: true }).click()
  await apiBrain.waitFor({ state: 'hidden' })

  // Fresh app load under an isolated Member identity.
  settingsRole = 'member'
  await page.goto(new URL('/settings/agent', origin).href)
  await assertAgentTab(brainTab, brainPanel)
  await codexBrain.waitFor({ state: 'visible' })
  assert.equal(await addBrain.count(), 0)
  await page.screenshot({ path: path.join(output, `brain-member-${width}.png`) })
  await codexBrain.click()
  await brainDialog.getByText('Cadangan & pengalihan', { exact: true }).waitFor({ state: 'visible' })
  assert.equal(await preferredModel.isDisabled(), true)
  assert.equal(await failover.isDisabled(), true)
  for (const name of ['Uji balasan', 'Simpan perubahan', 'Putuskan koneksi']) {
    assert.equal(await brainDialog.getByRole('button', { name, exact: true }).count(), 0)
  }
  await brainDialog.getByRole('button', { name: 'Close drawer' }).click()
  await assistantTab.click()
  await assertAgentTab(assistantTab, assistantPanel)
  assert.equal(await assistantInput.inputValue(), 'Cuan Demo')
  assert.equal(await assistantInput.isDisabled(), true)
  assert.equal(await saveAssistant.isDisabled(), true)
  await page.screenshot({ path: path.join(output, `assistant-settings-member-${width}.png`) })
  settingsRole = 'owner'
  assistantName = agents[0].name
  console.log(`Assistant & AI Brain: Owner/Member, aliases and tab history verified at ${width}px`)
  }

  // Verify project notification settings: channel list, event toggle, and test action
  await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  await page.goto(new URL('/projects/project/settings', origin).href, { waitUntil: 'domcontentloaded' })
  const notifyCard = page.getByTestId('notification-channels')
  await notifyCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await notifyCard.locator('h2').filter({ hasText: /Notifikasi|Notifications/ }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const notifyToggle = page.getByTestId('notify-events-toggle')
  await notifyToggle.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await notifyToggle.isChecked(), true, 'Task & deploy event toggle must reflect the persisted enabled state')
  const notifyRows = page.getByTestId('notification-channel-list').locator('li')
  await notifyRows.first().waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await notifyRows.count(), 1, 'Fixture channel must render as one row')
  assert.ok((await notifyRows.first().innerText()).includes('Telegram'), 'Channel row must name the selected channel')
  const notifyTest = notifyRows.first().getByRole('button', { name: /^(Test|Tes)$/ })
  await notifyTest.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await notifyCard.scrollIntoViewIfNeeded()
  await page.screenshot({ path: path.join(output, `settings-notify-light-${width}.png`) })
  const notifyCardBox = await notifyCard.boundingBox()
  assert.ok(notifyCardBox && notifyCardBox.height > 80, 'Notification section must occupy visible space, not collapse')
  await page.evaluate(()=>document.documentElement.classList.add('dark'))
  await page.waitForTimeout(120)
  await notifyCard.locator('h2').filter({ hasText: /Notifikasi|Notifications/ }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `settings-notify-dark-${width}.png`) })
  await page.getByTestId('notify-events-toggle').click()
  assert.equal(await page.getByTestId('notify-events-toggle').isChecked(), false, 'Toggle must switch off event delivery')
  await page.getByTestId('notify-events-toggle').click()
  assert.equal(await page.getByTestId('notify-events-toggle').isChecked(), true, 'Toggle must restore event delivery')
  await page.evaluate(()=>document.documentElement.classList.remove('dark'))
  }

  // Verify standalone /account route continues to show Personal Account without regression
  if(wantsArea('settings')){
    await page.goto(new URL('/settings/integrations', origin).href, { waitUntil: 'domcontentloaded' })
    const customTools = page.getByRole('region', { name: 'Tool tambahan untuk proyek' })
    await customTools.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await customTools.getByText('Hubungkan server MCP saat proyek membutuhkan tool dari layanan lain. Setiap instalasi Cuan mengatur server dan aksesnya sendiri.', { exact: true }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
    const manageTools = customTools.getByRole('link', { name: 'Atur aplikasi & skill' })
    assert.equal(new URL(await manageTools.getAttribute('href'), origin).pathname, '/settings/apps-skills', 'Generic MCP tools must lead to the shared Apps & Skills settings')
    await page.screenshot({ path: path.join(output, `settings-integrations-mcp-${width}.png`), fullPage: true })
    await manageTools.click()
    await page.getByTestId('add-remote-mcp-btn').waitFor({ state: 'visible', timeout: setupTimeoutMs })

    const instaboxRoute=new URL('/settings/integrations/instabox',origin).href
    const statusEndpoint=(res)=>new URL(res.url()).pathname==='/api/v1/settings/instabox/runner'
    const unconfigured=page.waitForResponse(statusEndpoint)
    await page.goto(instaboxRoute,{waitUntil:'domcontentloaded'})
    await unconfigured
    const controls=page.getByRole('region',{name:'Runner build Instabox'})
    await page.getByRole('heading',{name:'Instabox / Remote Browser'}).waitFor({state:'visible'})
    assert.equal(await controls.count(),0,'Unconfigured installations hide lifecycle controls')

    instaboxConfigured=true
    instaboxBusy=true
    await page.reload({waitUntil:'domcontentloaded'})
    await controls.waitFor({state:'visible'})
    await controls.getByText('Sedang bekerja',{exact:true}).waitFor({state:'visible'})
    const pause=controls.getByRole('button',{name:'Jeda',exact:true})
    assert.ok(await pause.isDisabled(),'A busy runner cannot be paused')
    instaboxBusy=false
    await controls.getByRole('button',{name:'Cek status'}).click()
    await controls.getByText('Siap menerima pekerjaan',{exact:true}).waitFor({state:'visible'})
    assert.ok(await pause.isEnabled())
    assert.ok((await pause.boundingBox()).height>=44)
    await page.screenshot({path:path.join(output,`settings-instabox-running-${width}.png`),fullPage:true})

    await pause.click()
    const wake=controls.getByRole('button',{name:'Bangunkan',exact:true})
    await wake.waitFor({state:'visible'})
    await controls.getByText('cuan-runner · Dijeda',{exact:true}).waitFor({state:'visible'})
    await page.screenshot({path:path.join(output,`settings-instabox-paused-${width}.png`),fullPage:true})
    await wake.click()
    await controls.getByText('Siap menerima pekerjaan',{exact:true}).waitFor({state:'visible'})
    assert.deepEqual(instaboxActions,['pause','wake'])
  }

  if(wantsArea('account')){
  await page.goto(new URL('/account', origin).href, { waitUntil: 'domcontentloaded' })
  await settingsNav.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await settingsSignOut.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const accountCategoryTitles = await settingsNav.locator('h3').allInnerTexts()
  assert.equal(accountCategoryTitles.length, 1, `/account must render only 1 category, got ${JSON.stringify(accountCategoryTitles)}`)
  assert.ok(/AKUN\s*PERSONAL|PERSONAL\s*ACCOUNT/i.test(accountCategoryTitles[0]), `/account category must be Personal Account, got "${accountCategoryTitles[0]}"`)
  if (width >= 1200) {
    const activeAccountItem = settingsNav.locator('a[aria-current="page"]')
    await activeAccountItem.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    assert.equal(await activeAccountItem.getAttribute('href'), '/account/profile', 'Desktop /account must activate Profile by default')
  }
  await page.screenshot({ path: path.join(output, `account-${width}.png`), fullPage: true })
  // Verify PersonalAccessTokensSection calm summary (2 active tokens and 0 active tokens)
  const savedPatTokens = patFixtureTokens
  try {
    await page.goto(new URL('/account/profile', origin).href, { waitUntil: 'domcontentloaded' })
    const patSection = page.getByTestId('personal-access-tokens-section')
    await patSection.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const patSummary = patSection.getByTestId('pat-active-count')
    await patSummary.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const twoText = (await patSummary.innerText()).trim()
    assert.ok(/2 token aktif|2 active tokens/i.test(twoText), `Expected 2 active tokens summary, got "${twoText}"`)
    await patSummary.scrollIntoViewIfNeeded()
    await patSection.screenshot({ path: path.join(output, `pat-summary-2-${width}.png`) })
    patFixtureTokens = []
    await page.goto(new URL('/account/profile', origin).href, { waitUntil: 'domcontentloaded' })
    await patSection.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    await patSummary.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const zeroText = (await patSummary.innerText()).trim()
    assert.ok(/Tidak ada token aktif|No active tokens/i.test(zeroText), `Expected empty token summary, got "${zeroText}"`)
    await patSummary.scrollIntoViewIfNeeded()
    await patSection.screenshot({ path: path.join(output, `pat-summary-0-${width}.png`) })
  } finally {
    patFixtureTokens = savedPatTokens
  }
  }

  // Verify circular TypingDots & bubble-contained InboxActivity (light & dark mode)
  if(wantsArea('inbox')&&!inboxTerminalOnly){
  await verifyResolutionApproval()
  const activityBubble = page.locator('[data-response-state="running"].wa-message-bubble.wa-incoming[data-bubble-tail="incoming"]')
  await activityBubble.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await activityBubble.scrollIntoViewIfNeeded()
  const typingDots = activityBubble.getByTestId('inbox-activity-typing-dots')
  await typingDots.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const stopReplyBtn = activityBubble.getByRole('button', { name: /Hentikan respons|Stop reply/i })
  await stopReplyBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const stopReplyVisibleText = (await stopReplyBtn.innerText()).trim()
  assert.equal(stopReplyVisibleText, '', `Stop button in progress bubble must be icon-only, got text "${stopReplyVisibleText}"`)
  const stopReplyAriaLabel = await stopReplyBtn.getAttribute('aria-label')
  const stopReplyTitle = await stopReplyBtn.getAttribute('title')
  assert.match(stopReplyAriaLabel || '', /^(Hentikan respons|Stop reply)$/i, `Stop button must have localized aria-label, got "${stopReplyAriaLabel}"`)
  assert.equal(stopReplyTitle, stopReplyAriaLabel, `Stop button title must match aria-label, got title="${stopReplyTitle}" aria-label="${stopReplyAriaLabel}"`)
  const stopReplyBox = await stopReplyBtn.boundingBox()
  assert.ok(stopReplyBox && stopReplyBox.width >= 44 && stopReplyBox.height >= 44, `Stop button touch target must be >= 44x44px, got ${stopReplyBox?.width}x${stopReplyBox?.height}`)
  const stopIconFill = await stopReplyBtn.locator('svg').first().evaluate(el => getComputedStyle(el).fill)
  assert.ok(stopIconFill && stopIconFill !== 'none' && stopIconFill !== 'rgba(0, 0, 0, 0)', `Stop icon must be filled (fill-current), got fill="${stopIconFill}"`)
  const detailBtn = activityBubble.getByRole('button', { name: /Detail/i })
  await detailBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const activityTextEl = activityBubble.getByTestId('inbox-activity-text')
  await activityTextEl.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const bubbleBox = await activityBubble.boundingBox()
  assert.ok(bubbleBox && bubbleBox.width >= 270, `Assistant progress bubble width must be >= 270px, got ${bubbleBox?.width}`)
  if (width >= 1200) {
    assert.ok(bubbleBox.width < width * 0.85, `Assistant progress bubble on desktop must not span full width, got ${bubbleBox.width}px`)
  }
  for (const [name, loc] of [['typingDots', typingDots], ['activityText', activityTextEl], ['detailBtn', detailBtn], ['stopReplyBtn', stopReplyBtn]]) {
    const elBox = await loc.boundingBox()
    assert.ok(
      elBox &&
        elBox.x >= bubbleBox.x - 1 &&
        elBox.x + elBox.width <= bubbleBox.x + bubbleBox.width + 1 &&
        elBox.y >= bubbleBox.y - 1 &&
        elBox.y + elBox.height <= bubbleBox.y + bubbleBox.height + 1,
      `${name} must be contained inside assistant chat bubble`,
    )
  }
  const dotStyles = await typingDots.locator('span').evaluateAll(els =>
    els.map(el => {
      const s = getComputedStyle(el)
      return {
        borderRadius: s.borderRadius,
        width: s.width,
        height: s.height,
        animationName: s.animationName,
      }
    })
  )
  assert.equal(dotStyles.length, 3, 'TypingDots must render 3 dot spans')
  for (const d of dotStyles) {
    assert.equal(d.borderRadius, '9999px', `Typing dot must be circular (9999px), got ${d.borderRadius}`)
    assert.equal(d.width, d.height, `Typing dot must be equal width and height, got ${d.width}x${d.height}`)
  }
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.waitForTimeout(100)
  await page.screenshot({ path: path.join(output, `typing-dots-${width}-light.png`) })
  await page.evaluate(() => document.documentElement.classList.add('dark'))
  await page.waitForTimeout(100)
  await page.screenshot({ path: path.join(output, `typing-dots-${width}-dark.png`) })

  // Completed reply attribution lives inside the reply bubble footer, on the
  // same row as the time and to its left — paired through reply_id=chat-1,
  // never as a separate line below the bubble or on the outgoing source.
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  const answeredRow=page.locator('[data-message-id="chat-1"]')
  const answeredBubble=answeredRow.locator('.wa-message-bubble').first()
  const answeredLabel=answeredBubble.locator('.wa-markdown-footer [data-testid="inbox-answered-by"]')
  await answeredLabel.waitFor({state:'visible',timeout:setupTimeoutMs})
  await answeredBubble.scrollIntoViewIfNeeded()
  assert.equal(await page.locator('[data-testid="inbox-answered-by"]').count(),1,'Answered-by label must appear exactly once in the agent room')
  const answeredText=(await answeredLabel.innerText()).trim()
  assert.match(answeredText,/^(Dijawab oleh|Answered by) Codex · gpt-6\.2-sol · medium$/, `Answered-by label must name the answering brain, got "${answeredText}"`)
  assert.equal(await page.locator('[data-message-id="source"] [data-testid="inbox-answered-by"]').count(),0,'Outgoing source message must never carry the answered-by label')
  const answeredBubbleBox=await answeredBubble.boundingBox()
  const answeredLabelBox=await answeredLabel.boundingBox()
  const answeredTimeBox=await answeredBubble.locator('.wa-message-meta time').boundingBox()
  assert.ok(answeredBubbleBox&&answeredLabelBox&&answeredTimeBox,'Answered bubble, label and time must all be visible before capture')
  assert.ok(
    answeredLabelBox.x>=answeredBubbleBox.x-1&&answeredLabelBox.x+answeredLabelBox.width<=answeredBubbleBox.x+answeredBubbleBox.width+1&&answeredLabelBox.y>=answeredBubbleBox.y-1&&answeredLabelBox.y+answeredLabelBox.height<=answeredBubbleBox.y+answeredBubbleBox.height+1,
    `Answered-by label must be inside the reply bubble at ${width}px (label=${JSON.stringify(answeredLabelBox)}, bubble=${JSON.stringify(answeredBubbleBox)})`,
  )
  assert.ok(answeredLabelBox.x+answeredLabelBox.width<=answeredTimeBox.x+1,`Answered-by label must sit left of the time at ${width}px (label=${JSON.stringify(answeredLabelBox)}, time=${JSON.stringify(answeredTimeBox)})`)
  assert.ok(answeredLabelBox.y<answeredTimeBox.y+answeredTimeBox.height&&answeredTimeBox.y<answeredLabelBox.y+answeredLabelBox.height,`Answered-by label and time must share one footer row at ${width}px`)
  const answeredLastParaBox=await answeredBubble.locator('.chat-markdown > p').last().boundingBox()
  assert.ok(answeredLastParaBox&&answeredTimeBox.y>=answeredLastParaBox.y+answeredLastParaBox.height-1,`Footer time must not overlap the last answer paragraph at ${width}px (para=${JSON.stringify(answeredLastParaBox)}, time=${JSON.stringify(answeredTimeBox)})`)
  assert.ok(answeredLabelBox.height<=48,`Answered-by label must stay one quiet line at ${width}px, got height=${answeredLabelBox.height}`)
  await page.screenshot({path:path.join(output,`answered-by-footer-${width}.png`)})
  await answeredLabel.click()
  const answeredDrawer=page.locator('dialog[data-slide-drawer]')
  await answeredDrawer.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.match(await answeredDrawer.getAttribute('aria-label')||'',/Detail respons|Response details/,'In-bubble answered-by label must open the response timeline')
  await answeredDrawer.getByTestId('slide-drawer-close').click()
  await answeredDrawer.waitFor({state:'hidden',timeout:setupTimeoutMs})

  // Verify message context menu UI, Edit message, Delete message, and non-owner restrictions
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.goto(new URL('/inbox/work-fixture', origin).href, { waitUntil: 'domcontentloaded' })
  const userMsgRow = page.locator('[data-message-id="reply-out"]')
  await userMsgRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await userMsgRow.scrollIntoViewIfNeeded()

  // Open context menu on user-owned message (via right-click / contextmenu so it works identically on desktop & touch)
  await userMsgRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
  const menuPanel = page.locator('[data-item-menu-panel][role="menu"]')
  await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  menuMetrics = await menuPanel.evaluate(el => {
    const s = getComputedStyle(el)
    const items = Array.from(el.querySelectorAll('[role="menuitem"]'))
    const firstItemRect = items[0]?.getBoundingClientRect()
    return {
      borderRadius: s.borderRadius,
      boxShadow: s.boxShadow,
      itemHeight: firstItemRect ? firstItemRect.height : 0,
      labels: items.map(i => i.textContent?.trim() || ''),
    }
  })
  assert.notEqual(menuMetrics.borderRadius, '0px', `Context menu must have rounded corners, got ${menuMetrics.borderRadius}`)
  assert.notEqual(menuMetrics.boxShadow, 'none', 'Context menu must have elevation shadow')
  assert.ok(menuMetrics.itemHeight >= 34 && menuMetrics.itemHeight <= 42, `Context menu item height should be compact & touch-friendly (34-42px), got ${menuMetrics.itemHeight}px`)
  assert.ok(menuMetrics.labels.includes('Edit pesan'), `User message menu must include 'Edit pesan', got ${JSON.stringify(menuMetrics.labels)}`)
  assert.ok(menuMetrics.labels.includes('Hapus pesan'), `User message menu must include 'Hapus pesan', got ${JSON.stringify(menuMetrics.labels)}`)
  await page.screenshot({ path: path.join(output, `message-context-menu-${width}.png`) })

  // Edit user message
  await menuPanel.getByRole('menuitem', { name: 'Edit pesan' }).click()
  const editTextarea = userMsgRow.locator('[data-message-edit-form] textarea')
  await editTextarea.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await editTextarea.fill('Sudut bubble chat diperbarui dan telah diedit.')
  await userMsgRow.locator('[data-message-edit-form]').getByRole('button', { name: /Simpan|Save/i }).click()
  await userMsgRow.getByText('Sudut bubble chat diperbarui dan telah diedit.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await userMsgRow.getByText('(diedit)').waitFor({ state: 'visible', timeout:setupTimeoutMs })

  // Verify edit persists across reload
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.locator('[data-message-id="reply-out"]').getByText('Sudut bubble chat diperbarui dan telah diedit.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.locator('[data-message-id="reply-out"]').getByText('(diedit)').waitFor({ state: 'visible', timeout:setupTimeoutMs })

  // Verify agent and system messages do NOT show Edit pesan / Hapus pesan
  for (const nonOwnerId of ['proposal-pending', 'room-ref']) {
    const nonOwnerRow = page.locator(`[data-message-id="${nonOwnerId}"]`)
    await nonOwnerRow.scrollIntoViewIfNeeded()
    await nonOwnerRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
    await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const nonOwnerLabels = await menuPanel.locator('[role="menuitem"]').allTextContents()
    assert.ok(!nonOwnerLabels.includes('Edit pesan'), `Non-owner message ${nonOwnerId} must NOT have Edit pesan`)
    assert.ok(!nonOwnerLabels.includes('Hapus pesan'), `Non-owner message ${nonOwnerId} must NOT have Hapus pesan`)
    await page.keyboard.press('Escape')
    await menuPanel.waitFor({ state: 'hidden', timeout:setupTimeoutMs })
  }

  // Verify message reply triggers & accessibility on customer room and direct agent/bot room
  if (width === 1440) {
    for (const roomCase of [
      { id: 'work-fixture', label: 'customer' },
      { id: 'c-agent', label: 'agent' },
    ]) {
      await page.goto(new URL(`/inbox/${roomCase.id}`, origin).href, { waitUntil: 'domcontentloaded' })
      const msgRow = page.locator('[data-message-id="reply-code-block"]')
      await msgRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await msgRow.scrollIntoViewIfNeeded()
      const triggerBtn = msgRow.locator('[data-item-menu]').first()
      // On desktop (hover: hover, pointer: fine), trigger stays hidden until hover/focus
      const idleStyle = await triggerBtn.evaluate(el => {
        const s = getComputedStyle(el)
        return { opacity: s.opacity, pointerEvents: s.pointerEvents }
      })
      assert.equal(idleStyle.opacity, '0', `Desktop ${roomCase.label} message trigger must stay hidden when idle`)
      assert.equal(idleStyle.pointerEvents, 'none', `Desktop ${roomCase.label} message trigger must be pointer-events-none when idle`)

      await msgRow.locator('.message-actions').first().hover()
      const hoverStyle = await triggerBtn.evaluate(el => {
        const s = getComputedStyle(el)
        return { opacity: s.opacity, pointerEvents: s.pointerEvents }
      })
      assert.equal(hoverStyle.opacity, '1', `Desktop ${roomCase.label} message trigger must reveal on hover`)
      assert.equal(hoverStyle.pointerEvents, 'auto', `Desktop ${roomCase.label} message trigger must be interactive on hover`)
      if (shouldCapture(path.join(output, `message-actions-desktop-${width}-${roomCase.label}.png`))) {
        await page.screenshot({ path: path.join(output, `message-actions-desktop-${width}-${roomCase.label}.png`) })
      }

      // Active text selection must prevent right-click from opening the menu
      const selectablePara = msgRow.locator('.wa-message-bubble p').first()
      await selectablePara.evaluate(el => {
        const range = document.createRange()
        range.selectNodeContents(el)
        const sel = window.getSelection()
        sel?.removeAllRanges()
        sel?.addRange(range)
      })
      await selectablePara.dispatchEvent('contextmenu', { button: 2, bubbles: true, cancelable: true })
      assert.equal(await menuPanel.count(), 0, `Right-click with active text selection must NOT open menu in ${roomCase.label}`)
      await page.evaluate(() => window.getSelection()?.removeAllRanges())

      // Right-click without selection opens menu
      await msgRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
      await menuPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await page.keyboard.press('Escape')
      await menuPanel.waitFor({ state: 'hidden', timeout: setupTimeoutMs })

      // Shift+F10 keyboard shortcut opens menu
      await msgRow.locator('.message-actions').first().dispatchEvent('keydown', { key: 'F10', shiftKey: true, bubbles: true, cancelable: true })
      await menuPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await page.keyboard.press('Escape')
      await menuPanel.waitFor({ state: 'hidden', timeout: setupTimeoutMs })
    }
    await page.goto(new URL('/inbox/work-fixture', origin).href, { waitUntil: 'domcontentloaded' })
  }

  if (width === 390) {
    const mobileTouchContext = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      isMobile: true,
    })
    await mobileTouchContext.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const mobilePage = await mobileTouchContext.newPage()
    mobilePage.setDefaultNavigationTimeout(setupTimeoutMs)
    mobilePage.setDefaultTimeout(setupTimeoutMs)
    try {
      await mobilePage.route('**/api/**', handleApiRoute)
      for (const roomCase of [
        { id: 'work-fixture', label: 'customer' },
        { id: 'c-agent', label: 'agent' },
      ]) {
        await mobilePage.goto(new URL(`/inbox/${roomCase.id}`, origin).href, { waitUntil: 'domcontentloaded' })
        const codeRow = mobilePage.locator('[data-message-id="reply-code-block"]')
        await codeRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        await codeRow.scrollIntoViewIfNeeded()

        // Confirm touch/coarse pointer media query is active
        const mediaInfo = await mobilePage.evaluate(() => ({
          hoverNone: matchMedia('(hover: none)').matches,
          pointerCoarse: matchMedia('(pointer: coarse)').matches,
        }))
        assert.ok(mediaInfo.hoverNone || mediaInfo.pointerCoarse, `Mobile touch context must emulate touch pointer (got ${JSON.stringify(mediaInfo)})`)

        // 1. Subtle "..." trigger must be visible and tappable on mobile (not opacity-0 / pointer-events-none)
        const triggerBtn = codeRow.locator('[data-item-menu]').first()
        const triggerStyle = await triggerBtn.evaluate(el => {
          const s = getComputedStyle(el)
          const r = el.getBoundingClientRect()
          return { opacity: parseFloat(s.opacity), pointerEvents: s.pointerEvents, width: r.width, height: r.height }
        })
        assert.ok(triggerStyle.opacity > 0.2 && triggerStyle.opacity <= 0.7, `Mobile ${roomCase.label} trigger should be subtly visible (0.2 < opacity <= 0.7), got ${triggerStyle.opacity}`)
        assert.equal(triggerStyle.pointerEvents, 'auto', `Mobile ${roomCase.label} trigger must have pointer-events: auto`)
        assert.ok(triggerStyle.width >= 40 && triggerStyle.height >= 40, `Mobile ${roomCase.label} trigger must have >=40px tap target, got ${triggerStyle.width}x${triggerStyle.height}`)

        // Tapping "..." opens menu with Quote message option
        await triggerBtn.tap()
        const mobileMenu = mobilePage.locator('[data-item-menu-panel][role="menu"]')
        await mobileMenu.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        const quoteOption = mobileMenu.getByRole('menuitem', { name: /Kutip pesan|Quote message/i })
        await quoteOption.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        if (shouldCapture(path.join(output, `message-actions-mobile-390-${roomCase.label}.png`))) {
          await mobilePage.screenshot({ path: path.join(output, `message-actions-mobile-390-${roomCase.label}.png`) })
        }
        await quoteOption.tap()
        const composerInput = mobilePage.locator('textarea.wa-input, textarea.calm-input').first()
        await composerInput.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        const quotedValue = await composerInput.inputValue()
        assert.ok(quotedValue.includes('> '), `Tapping Quote message must insert Markdown quote in ${roomCase.label}, got: ${JSON.stringify(quotedValue)}`)
        await composerInput.fill('')

        // 2. Long-press 620ms & swipe checks using real Chromium touch input (CDP)
        const mobileCdp = await mobileTouchContext.newCDPSession(mobilePage)
        const dispatchTouchSwipe = async ({ startX, startY, dx, dy = 0, holdMs = 0 }) => {
          await mobileCdp.send('Input.dispatchTouchEvent', {
            type: 'touchStart',
            touchPoints: [{ x: Math.round(startX), y: Math.round(startY), id: 1 }],
          })
          if (holdMs > 0) await mobilePage.waitForTimeout(holdMs)
          if (dx !== 0 || dy !== 0) {
            const steps = 8
            for (let i = 1; i <= steps; i++) {
              await mobileCdp.send('Input.dispatchTouchEvent', {
                type: 'touchMove',
                touchPoints: [{
                  x: Math.round(startX + (dx * i) / steps),
                  y: Math.round(startY + (dy * i) / steps),
                  id: 1,
                }],
              })
              await mobilePage.waitForTimeout(16)
            }
          }
          await mobileCdp.send('Input.dispatchTouchEvent', {
            type: 'touchEnd',
            touchPoints: [],
          })
          await mobilePage.waitForTimeout(80)
        }

        const safeText = codeRow.locator('.wa-message-bubble p').first()
        const safeBox = await safeText.boundingBox()
        assert.ok(safeBox, 'Safe text element must have bounding box')
        await dispatchTouchSwipe({ startX: safeBox.x + safeBox.width / 2, startY: safeBox.y + safeBox.height / 2, dx: 0, holdMs: 620 })
        assert.equal(await mobileMenu.count(), 0, `620ms touch long-press on message bubble must NOT hijack native text selection in ${roomCase.label}`)

        // 3. Swipe left inside <pre> code block must NOT trigger swipe-to-reply
        const preEl = codeRow.locator('pre').first()
        await preEl.scrollIntoViewIfNeeded()
        const preBox = await preEl.boundingBox()
        assert.ok(preBox, 'Code block <pre> must have bounding box')
        await dispatchTouchSwipe({ startX: preBox.x + Math.min(180, preBox.width - 30), startY: preBox.y + preBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left inside code block must NOT trigger reply in ${roomCase.label}`)

        // 4. Swipe left inside .chat-table must NOT trigger swipe-to-reply
        const tableRow = mobilePage.locator('[data-message-id="reply-wide-table"]')
        await tableRow.scrollIntoViewIfNeeded()
        const tableEl = tableRow.locator('.chat-table').first()
        const tableBox = await tableEl.boundingBox()
        assert.ok(tableBox, 'Wide table .chat-table must have bounding box')
        await dispatchTouchSwipe({ startX: tableBox.x + Math.min(180, tableBox.width - 30), startY: tableBox.y + tableBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left inside wide table must NOT trigger reply in ${roomCase.label}`)

        // 5. Swipe left near screen edge (<=24px) must NOT trigger swipe-to-reply
        const edgeRow = mobilePage.locator('[data-message-id="chat-0"]')
        await edgeRow.scrollIntoViewIfNeeded()
        const edgeBox = await edgeRow.locator('.wa-message-bubble').first().boundingBox()
        assert.ok(edgeBox, 'Normal bubble must have bounding box')
        await dispatchTouchSwipe({ startX: 390 - 10, startY: edgeBox.y + edgeBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left from screen edge must NOT trigger reply in ${roomCase.label}`)

        // 6. Swipe left in safe bubble area MUST trigger swipe-to-reply
        await dispatchTouchSwipe({ startX: edgeBox.x + edgeBox.width * 0.6, startY: edgeBox.y + edgeBox.height / 2, dx: -110 })
        const swipedQuote = await composerInput.inputValue()
        assert.ok(swipedQuote.includes('> '), `Swipe left in safe area must insert Markdown quote in ${roomCase.label}, got: ${JSON.stringify(swipedQuote)}`)
        await composerInput.fill('')
        await mobileCdp.detach()
      }
    } finally {
      await mobileTouchContext.close()
    }
  }

  // Delete user message with confirmation and verify persistence across reload
  const userMsgAfterReload = page.locator('[data-message-id="reply-out"]')
  await userMsgAfterReload.scrollIntoViewIfNeeded()
  await userMsgAfterReload.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
  await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await menuPanel.getByRole('menuitem', { name: 'Hapus pesan' }).click()
  const confirmDeleteBtn = page.locator('[data-confirm-delete-message]')
  await confirmDeleteBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await confirmDeleteBtn.click()
  await userMsgAfterReload.waitFor({ state: 'detached', timeout:setupTimeoutMs })
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.locator('[data-message-id="proposal-pending"]').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await page.locator('[data-message-id="reply-out"]').count(), 0, 'Deleted message must remain deleted after reload')

  // Verify secret_input masked password field inside assistant bubble, submission, and zero plaintext exposure
  const secretMsgRow = page.locator('[data-message-id="secret-prompt"]')
  await secretMsgRow.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await secretMsgRow.scrollIntoViewIfNeeded()
  const secretCard = secretMsgRow.locator('[data-testid="secret-input-card"]')
  await secretCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const secretField = secretCard.locator('[data-testid="secret-input-field"]')
  const secretSubmit = secretCard.locator('[data-testid="secret-input-submit"]')
  assert.equal(await secretField.getAttribute('type'), 'password', 'Secret input must render as type="password"')
  assert.ok(await secretSubmit.isVisible(), 'Secret input submit button must be visible')
  const secretBubbleBox = await secretMsgRow.locator('.wa-message-bubble').boundingBox()
  const secretCardBox = await secretCard.boundingBox()
  assert.ok(
    secretBubbleBox && secretCardBox &&
      secretCardBox.x >= secretBubbleBox.x - 1 &&
      secretCardBox.x + secretCardBox.width <= secretBubbleBox.x + secretBubbleBox.width + 1,
    'SecretInputCard must be contained inside assistant chat bubble',
  )
  await page.screenshot({ path: path.join(output, `secret-input-pending-${width}.png`) })

  await secretField.fill('sk-tebar-fixture-secret-999')
  await secretCard.locator('[data-testid="secret-input-toggle"]').click()
  assert.equal(await secretField.getAttribute('type'), 'text', 'Toggle must reveal secret when clicked')
  await secretCard.locator('[data-testid="secret-input-toggle"]').click()
  assert.equal(await secretField.getAttribute('type'), 'password', 'Toggle must mask secret again')
  await secretSubmit.click()
  await secretCard.locator('[data-testid="secret-input-submitted"]').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const bodyTextAfterSecret = await page.evaluate(() => document.body.innerText)
  assert.ok(!bodyTextAfterSecret.includes('sk-tebar-fixture-secret-999'), 'Raw secret must NEVER appear in chat DOM after submit')
  await page.screenshot({ path: path.join(output, `secret-input-submitted-${width}.png`) })

  // Verify generic MCP elicitation form renders and submits through the authenticated continuation route.
  const mcpPromptRow=page.locator('[data-message-id="mcp-input-prompt"]')
  await mcpPromptRow.waitFor({state:'visible',timeout:setupTimeoutMs})
  await mcpPromptRow.scrollIntoViewIfNeeded()
  const mcpInputCard=mcpPromptRow.locator('[data-testid="mcp-input-card"]')
  await mcpInputCard.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-pending-${width}.png`)})
  await mcpInputCard.locator('[data-testid="mcp-input-format"]').selectOption('Markdown')
  await mcpInputCard.locator('[data-testid="mcp-input-destination"]').fill('halaman utama')
  await mcpInputCard.locator('[data-testid="mcp-input-submit"]').click()
  await mcpInputCard.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-submitted-${width}.png`)})

  const mcpURLRow=page.locator('[data-message-id="mcp-url-input-prompt"]')
  await mcpURLRow.waitFor({state:'visible',timeout:setupTimeoutMs})
  await mcpURLRow.evaluate(el=>el.scrollIntoView({block:'start',behavior:'instant'}))
  const mcpURLCard=mcpURLRow.locator('[data-testid="mcp-input-card"]')
  await mcpURLCard.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-url-pending-${width}.png`)})
  const [providerPage]=await Promise.all([page.waitForEvent('popup'),mcpURLCard.getByRole('button',{name:'Buka situs provider'}).click()])
  await providerPage.getByText('Authorization complete.').waitFor({state:'visible',timeout:setupTimeoutMs})
  await providerPage.close()
  await mcpURLCard.getByRole('button',{name:'Saya sudah selesai'}).click()
  await mcpURLCard.locator('[data-testid="mcp-input-submit"]').click()
  await mcpURLCard.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-url-submitted-${width}.png`)})

  // Verify DevNull Daily Ship Log proposal renders inline image preview + 1-click ApprovalCard
  const devnullRow = page.locator('[data-message-id="devnull-proposal"]')
  await devnullRow.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullRow.scrollIntoViewIfNeeded()
  const devnullImg = devnullRow.locator('img[alt="s70-desktop-inbox-mail.png"]')
  await devnullImg.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const devnullImgReady = await devnullImg.evaluate((el) => el.complete && el.naturalWidth > 0)
  assert.ok(devnullImgReady, 'DevNull proposal image preview must load with naturalWidth > 0')
  const devnullCard = devnullRow.locator('[data-testid="approval-card"]')
  await devnullCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText('Posting Daily Ship Log ke dev-null.sh').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText('Menyetujui akan langsung memposting draft di atas ke dev-null.sh.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText(/open-source v1\.0/).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByRole('button', { name: 'Setuju & Posting' }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByRole('button', { name: /Ubah rencana|Change plan/i }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullImg.scrollIntoViewIfNeeded()
  await devnullRow.screenshot({ path: path.join(output, `devnull-proposal-preview-${width}.png`) })

  // Verify Quick Reply (Canned Responses) Zap picker & cross-device slash autocomplete sync on mobile & desktop
  const cannedTrigger = page.locator('#compose-panel button[aria-haspopup="dialog"]')
  await cannedTrigger.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await cannedTrigger.click()
  await page.getByText('/halo').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `quick-reply-popover-${width}.png`) })
  await page.keyboard.press('Escape')
  await page.getByText('/halo').waitFor({ state: 'hidden', timeout:setupTimeoutMs })

  // Simulate adding a template from another device (e.g. phone) while this tab stays open
  fixtureCannedResponses.unshift({
    id: 'canned-promo-hp',
    shortcut: 'promo-hp',
    title: 'Promo dari HP',
    content: 'Halo! Ini promo terbaru dari HP.',
    category: 'sales',
    created_at: now,
    updated_at: new Date(Date.parse(now) + 120000).toISOString(),
  })
  const quickReplyComposer = page.locator('[data-primary-composer]')
  // Type like a user: clear any preserved draft with the keyboard, then
  // real keystrokes. A synthetic fill can leave the controlled component's
  // state ahead of the DOM (observed: DOM value '/promo', no slash
  // activation fetch, no popup), and a preserved draft that already ends
  // in a slash token would suppress the activation transition entirely.
  await quickReplyComposer.click()
  await page.keyboard.press('Control+a')
  await page.keyboard.press('Backspace')
  await quickReplyComposer.pressSequentially('/promo')
  const slashMatchBtn = page.locator('#compose-panel button', { hasText: '/promo-hp' })
  await slashMatchBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `quick-reply-slash-${width}.png`) })
  await slashMatchBtn.click()
  assert.equal(await quickReplyComposer.inputValue(), 'Halo! Ini promo terbaru dari HP.', 'Selecting synced slash template must fill composer')
  await quickReplyComposer.fill('')

  // Simulate another template added while tab was unfocused, then tab regains focus
  fixtureCannedResponses.unshift({
    id: 'canned-followup',
    shortcut: 'followup',
    title: 'Follow Up Pelanggan',
    content: 'Apakah ada kendala lain yang bisa kami bantu?',
    category: 'support',
    created_at: now,
    updated_at: new Date(Date.parse(now) + 180000).toISOString(),
  })
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await cannedTrigger.click()
  await page.getByText('/followup').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.keyboard.press('Escape')
  }

  // Verify isolated task-session room header and message actor badge use the
  // generic single-assistant label, never the retired @qa persona.
  if(wantsArea('inbox','session')){
  await page.goto(new URL('/inbox/c-qa-isolated', origin).href, { waitUntil: 'domcontentloaded' })
  await page.locator('[data-testid="header-task-actor-badge"]:has-text("@cuan")').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.locator('[data-testid="message-task-actor-label"]:has-text("@cuan")').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await page.locator('[data-testid="header-task-actor-badge"]:has-text("@qa")').count(),0,'Header must not display legacy @qa actor badge')
  assert.equal(await page.locator('[data-testid="message-task-actor-label"]:has-text("@qa")').count(),0,'Message actor label must not display legacy @qa')
  await page.screenshot({ path: path.join(output, `task-session-actor-${width}.png`) })

  // Verify held publication status does NOT show green "Selesai" in header or approval bubble
  await page.goto(new URL('/inbox/c-pub-held', origin).href, { waitUntil: 'domcontentloaded' })
  const pubBadge = page.locator('[data-testid="composer-tasks-badge"]')
  await pubBadge.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await pubBadge.getAttribute('data-status'), 'attention', 'Held publication header badge must not show done/green')
  const pubBtn = page.locator('[data-testid="assigned-task-btn"]')
  await pubBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await pubBtn.getAttribute('data-task-status'), 'Release pending', 'Held publication approval button must show Release pending')
  const pubBtnText = (await pubBtn.textContent() || '').trim()
  assert.equal(pubBtnText, 'Rilis tertahan', `Expected "Rilis tertahan", got ${JSON.stringify(pubBtnText)}`)
  await page.screenshot({ path: path.join(output, `publication-held-${width}.png`) })

  // Project identity: a room bound to a project names that project on the second
  // line, before the status/preview. Unbound rooms keep their existing second line.
  // Runs last so its navigation cannot consume the one-shot system-update toast.
  }
  if(wantsArea('inbox')){
  await page.goto(new URL('/inbox/work-fixture',origin).href,{waitUntil:'domcontentloaded'})
  await page.evaluate(dark=>document.documentElement.classList.toggle('dark',dark),width===1920)
  {
    if(width<1200){
      const back=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
      if(await back.count()>0&&await back.isVisible()){await back.click();await page.waitForTimeout(200)}
    }
    // The project-bound room runs a task, so it lives in Dikerjakan, not the
    // default Diskusi tab. Open that workflow tab before asserting its row.
    const projectList=page.locator('.inbox-list:visible').first()
    await projectList.waitFor({state:'visible'})
    await projectList.locator('[data-list-tabs] button[role="tab"]').filter({hasText:'Dikerjakan'}).first().click()
    const boundRow=page.locator('[data-testid="conversation-item"]:visible').filter({hasText:'Penyederhanaan Timeline Task Chat'}).first()
    await boundRow.waitFor({state:'visible'})
    const projectChip=boundRow.locator('[data-testid="conversation-project-name"]')
    await projectChip.waitFor({state:'visible'})
    assert.equal((await projectChip.innerText()).trim(),'cuan','Bound Inbox row must show the project name')
    const secondLine=await boundRow.locator('p.line-clamp-1').first().innerText()
    assert.ok(secondLine.startsWith('cuan · '),`Project name must lead the second line before the preview, got ${JSON.stringify(secondLine)}`)
    const chipStyle=await projectChip.evaluate(el=>({weight:getComputedStyle(el).fontWeight,background:getComputedStyle(el).backgroundColor,radius:getComputedStyle(el).borderRadius}))
    assert.ok(Number(chipStyle.weight)<=500,`Project name must be thin text, got weight ${chipStyle.weight}`)
    assert.ok(['rgba(0, 0, 0, 0)','transparent'].includes(chipStyle.background),`Project name must not be a badge/pill, got ${chipStyle.background}`)
    const rowBox=await boundRow.boundingBox()
    assert.ok(rowBox && rowBox.x>=-1 && rowBox.x+rowBox.width<=width+1,`Bound Inbox row must fit ${width}px`)
    await page.screenshot({path:path.join(output,`inbox-project-list-${width}.png`)})

    const unboundRow=page.locator('[data-testid="conversation-item"]:visible').filter({hasText:'Peringatan Kapasitas Server'}).first()
    await unboundRow.waitFor({state:'visible'})
    assert.equal(await unboundRow.locator('[data-testid="conversation-project-name"]').count(),0,'Unbound Inbox row must not render a project name')

    // Chat Room header: project name sits under the assistant name only when bound.
    await page.goto(new URL('/inbox/c-agent',origin).href,{waitUntil:'domcontentloaded'})
    await page.locator('[data-primary-composer]').waitFor({state:'visible'})
    assert.equal(await page.locator('#compose-public-tab').count(),0,'Direct agent conversations must not show customer reply modes')
    assert.equal(await page.locator('#compose-internal-tab').count(),0,'Direct agent conversations must not show customer reply modes')
    const boundHeader=page.locator('[data-testid="chat-room-project-name"]')
    await boundHeader.waitFor({state:'visible'})
    assert.equal((await boundHeader.innerText()).trim(),'cuan','Bound Chat Room header must show the project name')
    const headerName=page.locator('.wa-chat-header h2').first()
    const nameBox=await headerName.boundingBox(),projectBox=await boundHeader.boundingBox()
    assert.ok(projectBox && nameBox && projectBox.y>=nameBox.y+nameBox.height-2,'Project sub-text must sit below the assistant name')
    assert.ok(projectBox.x>=nameBox.x-1 && projectBox.x+projectBox.width<=width+1,'Project sub-text must stay within the header')
    await page.screenshot({path:path.join(output,`chat-room-project-header-${width}.png`)})

    await page.goto(new URL('/inbox/c-review',origin).href,{waitUntil:'domcontentloaded'})
    await page.locator('.wa-chat-header h2').first().waitFor({state:'visible'})
    assert.equal(await page.locator('[data-testid="chat-room-project-name"]').count(),0,'Unbound Chat Room header must not render a project sub-text')
    await page.screenshot({path:path.join(output,`chat-room-unbound-header-${width}.png`)})
  }

  // Inbox header active terminal shortcut: 0, 1, and many active terminals on mobile (390px) & desktop
  {
    activeTerminalSessionsFixture=[]
    await page.goto(new URL('/inbox/work-fixture',origin).href,{waitUntil:'domcontentloaded'})
    await page.evaluate(dark=>document.documentElement.classList.toggle('dark',dark),width===1920)
    if(width<1200){
      const back=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
      if(await back.count()>0&&await back.isVisible()){await back.click();await page.waitForTimeout(200)}
    }
    const inboxList=page.locator('.inbox-list:visible').first()
    await inboxList.waitFor({state:'visible'})
    const searchToggleBtn=inboxList.locator('header button[aria-controls="inbox-search-toolbar"]').first()
    await searchToggleBtn.waitFor({state:'visible'})

    // Condition 0: hidden when no active terminals exist
    await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
    await page.waitForTimeout(150)
    assert.equal(await inboxList.locator('[data-inbox-terminal-trigger]').count(),0,`Inbox header terminal icon must stay hidden when 0 terminals are active (${width}px)`)
    await page.screenshot({path:path.join(output,`inbox-terminal-0-${width}.png`)})

    // Condition 1: single active terminal -> icon beside Search toggle without chevron or count badge; click opens terminal directly
    activeTerminalSessionsFixture=[
      {id:'runner-sess-att-backend',task_id:'term-backend',attempt_id:'att-backend',title:'Perbaiki API checkout & sinkronisasi stok',project_id:'proj-api',project_name:'Backend API',source_room_id:'c-agent',room_name:'Penyederhanaan Timeline Task Chat',agent_name:'agent_cuan',status:'running',is_dedicated:false},
    ]
    await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
    const termTrigger=inboxList.locator('[data-inbox-terminal-trigger]')
    await termTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await termTrigger.locator('[data-inbox-terminal-count]').count(),0,`Single active terminal must not show multi-count badge (${width}px)`)
    assert.equal(await termTrigger.locator('svg[class*="chevron"]').count(),0,`Inbox terminal icon must not include a chevron (${width}px)`)
    const [termBox,searchBox,inboxHeaderBox]=await Promise.all([
      termTrigger.boundingBox(),
      searchToggleBtn.boundingBox(),
      inboxList.locator('header[data-page-header]').first().boundingBox(),
    ])
    assert.ok(termBox&&searchBox&&inboxHeaderBox,`Header controls must have bounding boxes (${width}px)`)
    assert.ok(termBox.height>=44&&termBox.width>=44,`Terminal trigger must satisfy 44px touch target (${width}px)`)
    assert.ok(termBox.x+termBox.width<=searchBox.x+1,`Terminal trigger (${termBox.x+termBox.width}) must sit beside Search toggle (${searchBox.x}) without overlap (${width}px)`)
    assert.ok(termBox.x>=inboxHeaderBox.x&&searchBox.x+searchBox.width<=inboxHeaderBox.x+inboxHeaderBox.width+1,`Header actions must fit cleanly inside Inbox header (${width}px)`)
    await page.screenshot({path:path.join(output,`inbox-terminal-1-${width}.png`)})

    await termTrigger.click()
    const openedTerminalPanel=page.locator('[data-testid="inbox-work-panel"][data-work-view="terminal"]')
    await openedTerminalPanel.waitFor({state:'visible',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('[data-work-title]',{hasText:'Perbaiki API checkout & sinkronisasi stok'}).waitFor({state:'visible',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`inbox-terminal-1-opened-${width}.png`)})
    await openedTerminalPanel.locator('[data-work-back]').first().click()
    await openedTerminalPanel.waitFor({state:'detached',timeout:setupTimeoutMs})

    // Condition Many: >1 active terminals -> compact count badge, no chevron, popover with task + room/project context
    activeTerminalSessionsFixture=[
      {id:'sess-work',task_id:'work',attempt_id:'attempt',title:baseTask.title,project_id:'project',project_name:'Website',source_room_id:room,room_name:'Website pelanggan',agent_name:'agent_cuan',harness:'Codex',model_id:'gpt-6.2-sol',model_label:'GPT 6.2 Sol',brain_label:'@cuan',status:'running',is_dedicated:false},
      {id:'project-term-proj-website--term-website',task_id:'term-website',attempt_id:'att-website',title:'Terminal · Website Utama',project_id:'proj-website',project_name:'Website Utama',agent_name:'agent_cuan',harness:'OpenCode',model_id:'deepseek-chat',model_label:'DeepSeek Chat',brain_label:'@tim5',status:'running',is_dedicated:true},
      {id:'runner-sess-att-backend',task_id:'term-backend',attempt_id:'att-backend',title:'Perbaiki API checkout & sinkronisasi stok',project_id:'proj-api',project_name:'Backend API',agent_name:'agent_cuan',harness:'Codex',model_id:'gpt-6.1-terra',model_label:'GPT 6.1 Terra',brain_label:'@cuan',status:'running',is_dedicated:false},
    ]
    await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
    const countBadge=termTrigger.locator('[data-inbox-terminal-count]')
    await countBadge.waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal((await countBadge.innerText()).trim(),'3',`Count badge must show 3 active terminals (${width}px)`)
    assert.equal(await termTrigger.locator('svg[class*="chevron"]').count(),0,`Multi-terminal trigger must not include a chevron (${width}px)`)
    const headerSearchBtn=inboxList.locator('header button[aria-controls="inbox-search-toolbar"]').first()
    const termRest=await termTrigger.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');const r=el.getBoundingClientRect();return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',x:r.x,width:r.width}})
    if(await headerSearchBtn.count()>0){
      const searchRest=await headerSearchBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');const r=el.getBoundingClientRect();return{bg:s.backgroundColor,color:s.color,text:el.innerText.trim(),strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',x:r.x,width:r.width}})
      assert.equal(searchRest.text,'',`Header IconButton must stay icon-only without label (${width}px)`)
      assert.equal(searchRest.bg,'rgba(0, 0, 0, 0)',`Header IconButton must have transparent background at rest (${width}px)`)
      assert.equal(termRest.bg,'rgba(0, 0, 0, 0)',`Terminal IconButton must have transparent background at rest (${width}px)`)
      await headerSearchBtn.hover()
      await page.waitForTimeout(180)
      const searchHover=await headerSearchBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');const r=el.getBoundingClientRect();return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',x:r.x,width:r.width}})
      const termDuringSearchHover=await termTrigger.evaluate(el=>{const r=el.getBoundingClientRect();return{x:r.x,width:r.width}})
      assert.equal(searchHover.bg,'rgba(0, 0, 0, 0)',`Header IconButton must not show gray background on hover (${width}px)`)
      assert.equal(searchHover.strokeWidth,searchRest.strokeWidth,`Header IconButton stroke-width must stay uniform on hover (${width}px: rest=${searchRest.strokeWidth}, hover=${searchHover.strokeWidth})`)
      assert.equal(searchHover.x,searchRest.x,`Header IconButton must not shift horizontally on hover (${width}px)`)
      assert.equal(searchHover.width,searchRest.width,`Header IconButton width must not change on hover (${width}px)`)
      assert.equal(termDuringSearchHover.x,termRest.x,`Sibling terminal icon must not shift when Search toggle is hovered (${width}px)`)
      if(width>=1200){
        assert.notEqual(searchHover.color,searchRest.color,`Header IconButton contrast must increase on hover (${width}px)`)
      }
      await inboxList.locator('header').screenshot({path:path.join(output,`inbox-header-hover-${width}.png`)})
      await page.mouse.move(0,0)

      // Keyboard focus-visible: Tab from terminal trigger to Search toggle button
      await termTrigger.focus()
      await page.keyboard.press('Tab')
      await page.waitForTimeout(180)
      const searchFocus=await headerSearchBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');return{isFocused:document.activeElement===el,focusVisible:el.matches(':focus-visible'),bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:'',boxShadow:s.boxShadow,outlineStyle:s.outlineStyle}})
      assert.ok(searchFocus.isFocused&&searchFocus.focusVisible,`Tab must place keyboard focus-visible on header Search IconButton (${width}px)`)
      assert.equal(searchFocus.bg,'rgba(0, 0, 0, 0)',`Focused IconButton must not show gray background (${width}px)`)
      assert.equal(searchFocus.strokeWidth,searchRest.strokeWidth,`Focused IconButton stroke-width must stay uniform (${width}px: rest=${searchRest.strokeWidth}, focus=${searchFocus.strokeWidth})`)
      assert.notEqual(searchFocus.color,searchRest.color,`Focused IconButton contrast must increase (${width}px)`)
      assert.ok(searchFocus.boxShadow!=='none'||searchFocus.outlineStyle!=='none',`Focused IconButton must display visible focus ring (${width}px)`)
      await inboxList.locator('header').screenshot({path:path.join(output,`inbox-header-focus-${width}.png`)})
      await page.evaluate(()=>document.activeElement instanceof HTMLElement&&document.activeElement.blur())

      // Dark mode verification on header IconButton (rest vs hover, then restore light mode)
      await page.mouse.move(0,0)
      await page.waitForTimeout(250) // let the 150ms stroke transition settle back to rest
      await page.evaluate(()=>document.documentElement.classList.add('dark'))
      const darkRest=await headerSearchBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:''}})
      assert.equal(darkRest.bg,'rgba(0, 0, 0, 0)',`Dark mode IconButton must have transparent background at rest (${width}px)`)
      assert.ok(parseFloat(darkRest.strokeWidth)<2.6,`Dark mode IconButton stroke-width must stay at rest weight (${width}px: rest=${darkRest.strokeWidth})`)
      await headerSearchBtn.hover()
      await page.waitForTimeout(250)
      const darkHover=await headerSearchBtn.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:''}})
      assert.equal(darkHover.bg,'rgba(0, 0, 0, 0)',`Dark mode IconButton must not show gray background on hover (${width}px)`)
      assert.equal(darkHover.strokeWidth,darkRest.strokeWidth,`Dark mode IconButton stroke-width must stay uniform on hover (${width}px)`)
      if(width>=1200){
        assert.notEqual(darkHover.color,darkRest.color,`Dark mode IconButton contrast must increase on hover (${width}px)`)
      }
      await inboxList.locator('header').screenshot({path:path.join(output,`inbox-header-hover-dark-${width}.png`)})
      await page.mouse.move(0,0)
      await page.evaluate(()=>document.documentElement.classList.remove('dark'))
    }
    await termTrigger.click()
    await page.waitForTimeout(180)
    const termActive=await termTrigger.evaluate(el=>{const s=getComputedStyle(el);const svg=el.querySelector('svg');return{bg:s.backgroundColor,color:s.color,strokeWidth:svg?getComputedStyle(svg).strokeWidth:''}})
    assert.equal(termActive.bg,'rgba(0, 0, 0, 0)',`Active terminal IconButton must stay free of gray background (${width}px)`)
    assert.equal(termActive.strokeWidth,termRest.strokeWidth,`Active terminal IconButton stroke-width must stay uniform (${width}px)`)
    assert.notEqual(termActive.color,termRest.color,`Active terminal IconButton contrast must increase (${width}px)`)
    const termMenu=inboxList.locator('[data-inbox-terminal-menu]')
    await termMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
    const menuBox=await termMenu.boundingBox()
    assert.ok(menuBox&&menuBox.x>=0&&menuBox.x+menuBox.width<=width,`Terminal popover must fit inside ${width}px viewport (got x=${menuBox?.x}, w=${menuBox?.width})`)
    assert.equal(await termMenu.locator('[role="menuitem"]').count(),3,`Popover must list all 3 active terminals (${width}px)`)
    const workMenuItem=termMenu.locator('[data-inbox-terminal-item="work"]')
    assert.ok((await workMenuItem.innerText()).includes('Website pelanggan · Website'),`Work item must show room & project context (${width}px)`)
    assert.ok((await workMenuItem.innerText()).includes('Codex · GPT 6.2 Sol'),`Work item must show serving harness & model (${width}px)`)
    const dedicatedMenuItem=termMenu.locator('[data-inbox-terminal-item="term-website"]')
    assert.ok((await dedicatedMenuItem.innerText()).includes('Website Utama'),`Dedicated item must show project title (${width}px)`)
    assert.ok((await dedicatedMenuItem.innerText()).includes('Terminal project · OpenCode · DeepSeek Chat'),`Dedicated item must show harness & model after project-terminal context (${width}px)`)
    const backendMenuItem=termMenu.locator('[data-inbox-terminal-item="term-backend"]')
    assert.ok((await backendMenuItem.innerText()).includes('Backend API'),`Backend item must show project context (${width}px)`)
    assert.ok((await backendMenuItem.innerText()).includes('Backend API · Codex · GPT 6.1 Terra'),`Backend item must show project context followed by harness & model (${width}px)`)
    await page.screenshot({path:path.join(output,`inbox-terminal-many-${width}.png`)})

    await dedicatedMenuItem.click()
    await termMenu.waitFor({state:'detached',timeout:setupTimeoutMs})
    await openedTerminalPanel.waitFor({state:'visible',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('[data-work-title]',{hasText:'Website Utama'}).waitFor({state:'visible',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('.xterm').waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`inbox-terminal-many-opened-${width}.png`)})

    if(width<1200){
      await openedTerminalPanel.locator('[data-work-back]').first().click()
      await openedTerminalPanel.waitFor({state:'detached',timeout:setupTimeoutMs})
    }
    await termTrigger.click()
    await termMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
    await termMenu.locator('[data-inbox-terminal-item="term-backend"]').click()
    await termMenu.waitFor({state:'detached',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('[data-work-title]',{hasText:'Perbaiki API checkout & sinkronisasi stok'}).waitFor({state:'visible',timeout:setupTimeoutMs})
    await openedTerminalPanel.locator('[data-work-back]').first().click()
    await openedTerminalPanel.waitFor({state:'detached',timeout:setupTimeoutMs})
    activeTerminalSessionsFixture=[]

    // Chat room header (InboxView.tsx) contextual terminal shortcut:
    // - <1200px: visible when active, hidden when 0, popover z-30 stacks above ComposerTasks (z-10)
    // - >=1200px: hidden duplicate so only InboxSubPanel shortcut is visible
    {
      await page.goto(new URL('/inbox/work-fixture',origin).href,{waitUntil:'domcontentloaded'})
      await page.evaluate(dark=>document.documentElement.classList.toggle('dark',dark),width===1920)
      const chatHeader=page.locator('.wa-chat-header').first()
      await chatHeader.waitFor({state:'visible',timeout:setupTimeoutMs})

      // 0 active terminals: no trigger or empty wrapper in chat header
      activeTerminalSessionsFixture=[]
      await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
      await page.waitForTimeout(150)
      assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]').count(),0,`Chat header terminal icon must stay absent when 0 terminals are active (${width}px)`)
      assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(),0,`No terminal icon should be visible when 0 terminals are active (${width}px)`)

      // 1 active terminal
      activeTerminalSessionsFixture=[
        {id:'runner-sess-att-backend',task_id:'term-backend',attempt_id:'att-backend',title:'Perbaiki API checkout & sinkronisasi stok',project_id:'proj-api',project_name:'Backend API',source_room_id:'c-agent',room_name:'Penyederhanaan Timeline Task Chat',agent_name:'agent_cuan',status:'running',is_dedicated:false},
      ]
      await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
      if(width<1200){
        const chatTermTrigger=chatHeader.locator('[data-inbox-terminal-trigger]')
        await chatTermTrigger.waitFor({state:'visible',timeout:setupTimeoutMs})
        assert.equal(await chatTermTrigger.locator('[data-inbox-terminal-count]').count(),0,`Single active terminal in chat header must not show count badge (${width}px)`)
        assert.equal(await chatTermTrigger.locator('svg[class*="chevron"]').count(),0,`Chat header terminal icon must not include a chevron (${width}px)`)
        const [chatTermBox,chatHeaderBox]=await Promise.all([
          chatTermTrigger.boundingBox(),
          chatHeader.boundingBox(),
        ])
        assert.ok(chatTermBox&&chatHeaderBox,`Chat header and terminal trigger must have bounding boxes (${width}px)`)
        assert.ok(chatTermBox.width>=44&&chatTermBox.height>=44,`Chat header terminal trigger must satisfy 44px touch target (${width}px)`)
        assert.ok(chatTermBox.x>=chatHeaderBox.x&&chatTermBox.x+chatTermBox.width<=chatHeaderBox.x+chatHeaderBox.width+1,`Chat header terminal trigger must fit cleanly inside header (${width}px)`)
        assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(),1,`Exactly 1 terminal trigger must be visible at ${width}px`)
        const resolveBtn=chatHeader.locator('button[aria-label*="Resolve"], button[aria-label*="Selesaikan"], button[aria-label*="Reopen"], button[aria-label*="Buka kembali"]').first()
        if(await resolveBtn.count()>0&&await resolveBtn.isVisible()){
          const resolveBox=await resolveBtn.boundingBox()
          assert.ok(resolveBox&&chatTermBox.x+chatTermBox.width<=resolveBox.x+1,`Chat header terminal trigger must sit left of ConversationResolutionAction (${width}px)`)
        }
        await page.screenshot({path:path.join(output,`chat-header-terminal-1-${width}.png`)})
        await chatTermTrigger.click()
        await openedTerminalPanel.waitFor({state:'visible',timeout:setupTimeoutMs})
        await openedTerminalPanel.locator('[data-work-title]',{hasText:'Perbaiki API checkout & sinkronisasi stok'}).waitFor({state:'visible',timeout:setupTimeoutMs})
        await openedTerminalPanel.locator('[data-work-back]').first().click()
        await openedTerminalPanel.waitFor({state:'detached',timeout:setupTimeoutMs})
      }else{
        await page.locator('.inbox-list [data-inbox-terminal-trigger]').first().waitFor({state:'visible',timeout:setupTimeoutMs})
        assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]:visible').count(),0,`Chat header duplicate terminal trigger must be hidden at ${width}px`)
        assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(),1,`Exactly 1 terminal trigger must be visible on desktop (${width}px)`)
        await page.screenshot({path:path.join(output,`chat-header-terminal-desktop-${width}.png`)})
      }

      // >1 active terminals (3): popover from chat header must render above ComposerTasks (z-10)
      activeTerminalSessionsFixture=[
        {id:'sess-work',task_id:'work',attempt_id:'attempt',title:baseTask.title,project_id:'project',project_name:'Website',source_room_id:room,room_name:'Website pelanggan',agent_name:'agent_cuan',harness:'Codex',model_id:'gpt-6.2-sol',model_label:'GPT 6.2 Sol',brain_label:'@cuan',status:'running',is_dedicated:false},
        {id:'project-term-proj-website--term-website',task_id:'term-website',attempt_id:'att-website',title:'Terminal · Website Utama',project_id:'proj-website',project_name:'Website Utama',agent_name:'agent_cuan',harness:'OpenCode',model_id:'deepseek-chat',model_label:'DeepSeek Chat',brain_label:'@tim5',status:'running',is_dedicated:true},
        {id:'runner-sess-att-backend',task_id:'term-backend',attempt_id:'att-backend',title:'Perbaiki API checkout & sinkronisasi stok',project_id:'proj-api',project_name:'Backend API',agent_name:'agent_cuan',harness:'Codex',model_id:'gpt-6.1-terra',model_label:'GPT 6.1 Terra',brain_label:'@cuan',status:'running',is_dedicated:false},
      ]
      await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
      if(width<1200){
        const chatTermTrigger=chatHeader.locator('[data-inbox-terminal-trigger]')
        await chatTermTrigger.locator('[data-inbox-terminal-count]').waitFor({state:'visible',timeout:setupTimeoutMs})
        assert.equal((await chatTermTrigger.locator('[data-inbox-terminal-count]').innerText()).trim(),'3',`Chat header badge must show 3 active terminals (${width}px)`)
        await chatTermTrigger.click()
        const chatTermMenu=chatHeader.locator('[data-inbox-terminal-menu]')
        await chatTermMenu.waitFor({state:'visible',timeout:setupTimeoutMs})
        const [chatHeaderBox,chatMenuBox,taskBannerBox]=await Promise.all([
          chatHeader.boundingBox(),
          chatTermMenu.boundingBox(),
          page.locator('[data-testid="task-banner"]').first().boundingBox().catch(()=>null),
        ])
        assert.ok(chatMenuBox&&chatMenuBox.x>=0&&chatMenuBox.x+chatMenuBox.width<=width,`Chat header terminal popover must fit inside ${width}px viewport`)
        assert.ok(chatHeaderBox&&chatMenuBox.y>=chatHeaderBox.y+chatHeaderBox.height-4,`Chat header terminal popover must anchor right below chat header (${width}px)`)
        if(taskBannerBox){
          const overlapCheck=await page.evaluate(({menuRect,bannerRect})=>{
            const x=Math.max(menuRect.x,bannerRect.x)+Math.min(menuRect.width,bannerRect.width)/2
            const y=Math.max(menuRect.y,bannerRect.y)+Math.max(2,Math.min(menuRect.y+menuRect.height,bannerRect.y+bannerRect.height)-Math.max(menuRect.y,bannerRect.y))/2
            const el=document.elementFromPoint(x,y)
            return Boolean(el&&el.closest('[data-inbox-terminal-menu]'))
          },{menuRect:chatMenuBox,bannerRect:taskBannerBox})
          assert.ok(overlapCheck,`Chat header terminal popover (z-30) must paint above ComposerTasks banner (z-10) without being covered (${width}px)`)
        }
        await page.screenshot({path:path.join(output,`chat-header-terminal-many-${width}.png`)})
        await chatTermMenu.locator('[data-inbox-terminal-item="term-website"]').click()
        await chatTermMenu.waitFor({state:'detached',timeout:setupTimeoutMs})
        await openedTerminalPanel.waitFor({state:'visible',timeout:setupTimeoutMs})
        await openedTerminalPanel.locator('[data-work-title]',{hasText:'Website Utama'}).waitFor({state:'visible',timeout:setupTimeoutMs})
        await openedTerminalPanel.locator('[data-work-back]').first().click()
        await openedTerminalPanel.waitFor({state:'detached',timeout:setupTimeoutMs})
      }else{
        assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]:visible').count(),0,`Chat header duplicate terminal trigger must stay hidden with many terminals (${width}px)`)
        assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(),1,`Exactly 1 terminal trigger must be visible with many terminals on desktop (${width}px)`)
      }
      activeTerminalSessionsFixture=[]
      await page.evaluate(()=>window.dispatchEvent(new Event('focus')))
      await page.waitForTimeout(100)
      if(width<1200){
        const back=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
        if(await back.count()>0&&await back.isVisible()){await back.click();await page.waitForTimeout(200)}
        await inboxList.waitFor({state:'visible',timeout:setupTimeoutMs})
      }
    }

    // Verify simplified Inbox search bar: header Search toggles open/close with active state,
    // no separate outer Close (X) button next to filter, and in-input Clear button appears only when typing.
    assert.equal(await searchToggleBtn.getAttribute('aria-expanded'),'false',`Inbox search toggle must start collapsed (${width}px)`)
    assert.equal(await searchToggleBtn.getAttribute('aria-pressed'),'false',`Inbox search toggle must start unpressed (${width}px)`)
    const searchRestColor=await searchToggleBtn.evaluate(el=>getComputedStyle(el).color)
    const searchRestBg=await searchToggleBtn.evaluate(el=>getComputedStyle(el).backgroundColor)
    await searchToggleBtn.click()
    const searchToolbar=inboxList.locator('#inbox-search-toolbar')
    await searchToolbar.waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await searchToggleBtn.getAttribute('aria-expanded'),'true',`Inbox search toggle must mark aria-expanded=true when open (${width}px)`)
    assert.equal(await searchToggleBtn.getAttribute('aria-pressed'),'true',`Inbox search toggle must mark aria-pressed=true when open (${width}px)`)
    const searchOpenColor=await searchToggleBtn.evaluate(el=>getComputedStyle(el).color)
    const searchOpenBg=await searchToggleBtn.evaluate(el=>getComputedStyle(el).backgroundColor)
    assert.notEqual(searchOpenColor,searchRestColor,`Header Search button must show distinct active color when open (${width}px)`)
    assert.notEqual(searchOpenBg,searchRestBg,`Header Search button must show distinct active background when open (${width}px)`)
    assert.equal(await searchToolbar.locator('summary[aria-label="Filter by project"], summary[aria-label="Filter berdasarkan project"]').count(),1,`Search toolbar must render project filter trigger (${width}px)`)
    assert.equal(await searchToolbar.locator('button[aria-label="Close"], button[aria-label="Tutup"]').count(),0,`Search toolbar must not render a redundant outer Close button (${width}px)`)
    assert.equal(await searchToolbar.locator('button[aria-label="Clear search"], button[aria-label="Hapus pencarian"]').count(),0,`In-input Clear button must be hidden when query is empty (${width}px)`)
    await page.screenshot({path:path.join(output,`inbox-search-open-empty-${width}.png`)})

    const searchInput=searchToolbar.locator('input[type="search"]').first()
    await searchInput.fill('Website')
    const clearSearchBtn=searchToolbar.locator('button[aria-label="Clear search"], button[aria-label="Hapus pencarian"]').first()
    await clearSearchBtn.waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.screenshot({path:path.join(output,`inbox-search-open-typed-${width}.png`)})
    await clearSearchBtn.click()
    assert.equal(await searchInput.inputValue(),'',`Clicking in-input Clear button must clear the search query (${width}px)`)
    assert.equal(await searchToolbar.locator('button[aria-label="Clear search"], button[aria-label="Hapus pencarian"]').count(),0,`In-input Clear button must hide again once query is empty (${width}px)`)
    assert.equal(await searchToolbar.isVisible(),true,`Clearing query must keep search toolbar open (${width}px)`)

    // Tapping header Search button closes the toolbar; Escape also closes it
    await searchToggleBtn.click()
    await searchToolbar.waitFor({state:'detached',timeout:setupTimeoutMs})
    assert.equal(await searchToggleBtn.getAttribute('aria-expanded'),'false',`Tapping header Search button again must close toolbar (${width}px)`)
    await searchToggleBtn.click()
    await searchToolbar.waitFor({state:'visible',timeout:setupTimeoutMs})
    await searchInput.press('Escape')
    await searchToolbar.waitFor({state:'detached',timeout:setupTimeoutMs})
  }
  }
  // Media menu (/media): searchable cross-room file inventory. Fixture
  // observations only — real components/API shape, isolated data.
  if(wantsArea('media')){
   await page.goto(new URL('/media',origin).href,{waitUntil:'domcontentloaded'})
   const mediaView=page.locator('[data-testid="media-view"]')
   await mediaView.waitFor({state:'visible',timeout:setupTimeoutMs})
   const rows=page.locator('[data-testid="media-row"]')
   await page.waitForFunction(()=>document.querySelectorAll('[data-testid="media-row"]').length>=5,null,{timeout:setupTimeoutMs})
   assert.equal(await rows.count(),50,'media list first page holds 50 of 65 fixture files')
   const rowText=await page.locator('[data-testid="media-list"]').innerText()
   assert(rowText.includes('CV Mohammad Masbuchin.pdf'),'media list shows the CV pdf')
   assert(rowText.includes('arsip-lama.pdf'),'media list shows the orphan file without room context')
   assert(rowText.includes('Visitor #3f8a91'),'media list shows customer room context')
   if(width===1920&&shouldCapture(`${output}/media-list-1920.png`))await page.screenshot({path:path.join(output,'media-list-1920.png')})
   if(width===390&&shouldCapture(`${output}/media-list-390.png`))await page.screenshot({path:path.join(output,'media-list-390.png')})
   // Search narrows the list via the real backend-shaped query.
   const mediaSearch=page.getByPlaceholder(/Search files|Cari file/)
   await mediaSearch.fill('cv')
   await page.waitForFunction(()=>document.querySelectorAll('[data-testid="media-row"]').length===1,null,{timeout:setupTimeoutMs})
   assert((await rows.first().innerText()).includes('CV Mohammad Masbuchin.pdf'),'search narrows to the CV file')
   if(width===1920&&shouldCapture(`${output}/media-search-1920.png`))await page.screenshot({path:path.join(output,'media-search-1920.png')})
   if(width===390&&shouldCapture(`${output}/media-search-390.png`))await page.screenshot({path:path.join(output,'media-search-390.png')})
   await mediaSearch.fill('')
   await page.waitForFunction(()=>document.querySelectorAll('[data-testid="media-row"]').length>=50,null,{timeout:setupTimeoutMs})
   // Row touch target opens the detail drawer with preview, download and
   // the copy-public-link affordance (public_url present in fixture).
   await rows.filter({hasText:'CV Mohammad Masbuchin'}).first().click()
   const drawer=page.locator('[data-testid="media-detail-drawer"]')
   await drawer.waitFor({state:'visible',timeout:setupTimeoutMs})
   const drawerText=await drawer.innerText()
   assert(drawerText.includes('CV Mohammad Masbuchin.pdf'),'drawer shows the file name')
   assert(drawerText.includes('Download')||drawerText.includes('Unduh'),'drawer offers authenticated download')
   assert(drawerText.includes('Copy public link')||drawerText.includes('Salin link publik'),'drawer offers copy public link when public_url exists')
   if(width===1920&&shouldCapture(`${output}/media-drawer-1920.png`))await page.screenshot({path:path.join(output,'media-drawer-1920.png')})
   if(width===390&&shouldCapture(`${output}/media-drawer-390.png`))await page.screenshot({path:path.join(output,'media-drawer-390.png')})
   await page.keyboard.press('Escape')
   // No public link configured: drawer shows the calm unavailable text and
   // no copy button (public_url absent in this fixture row).
   await rows.filter({hasText:'arsip-lama.pdf'}).first().click()
   await drawer.waitFor({state:'visible',timeout:setupTimeoutMs})
   const noPublicText=await drawer.innerText()
   assert(noPublicText.includes('Link publik tidak tersedia untuk file ini')||noPublicText.includes('Public link unavailable for this file'),'drawer shows calm no-public-link text when public_url is absent')
   assert(!noPublicText.includes('Salin link publik')&&!noPublicText.includes('Copy public link'),'no copy-public-link button without public_url')
   if(width===1920&&shouldCapture(`${output}/media-drawer-nopublic-1920.png`))await page.screenshot({path:path.join(output,'media-drawer-nopublic-1920.png')})
   if(width===390&&shouldCapture(`${output}/media-drawer-nopublic-390.png`))await page.screenshot({path:path.join(output,'media-drawer-nopublic-390.png')})
   await page.keyboard.press('Escape')
   // Load more reaches the remaining 15 fixture files (65 total).
   await page.getByRole('button',{name:/Load more|Muat lainnya|Muat lagi/}).click()
   await page.waitForFunction(()=>document.querySelectorAll('[data-testid="media-row"]').length===65,null,{timeout:setupTimeoutMs})
   // Deep-link /media?file=<id> reopens the same file's drawer.
   await page.goto(new URL('/media?file=media-pdf-1',origin).href,{waitUntil:'domcontentloaded'})
   await page.locator('[data-testid="media-detail-drawer"]').waitFor({state:'visible',timeout:setupTimeoutMs})
   assert((await page.locator('[data-testid="media-detail-drawer"]').innerText()).includes('CV Mohammad Masbuchin.pdf'),'deep-link opens the file drawer')
   await page.keyboard.press('Escape')
   // Deep-link beyond the first 50: filler files sit on page two, and the
   // drawer must still resolve the id.
   await page.goto(new URL('/media?file=media-filler-59',origin).href,{waitUntil:'domcontentloaded'})
   await page.locator('[data-testid="media-detail-drawer"]').waitFor({state:'visible',timeout:setupTimeoutMs})
   assert((await page.locator('[data-testid="media-detail-drawer"]').innerText()).includes('arsip-filler-59.pdf'),'deep-link resolves a file beyond the first 50')
   // ?q= seeds the search box and narrows the list on arrival.
   await page.goto(new URL('/media?q=cv',origin).href,{waitUntil:'domcontentloaded'})
   await page.waitForFunction(()=>document.querySelectorAll('[data-testid="media-row"]').length===1,null,{timeout:setupTimeoutMs})
   assert.equal(await page.getByPlaceholder(/Search files|Cari file/).inputValue(),'cv','?q= seeds the media search box')
   if(width===390){
    // Mobile placement contract: Media lives in the menu drawer, the
    // 5-pillar bottom nav is unchanged.
    const pillars=await page.locator('.bottom-navigation > button[data-testid^="bottom-nav-"]').count()
    assert.equal(pillars,5,'mobile bottom nav keeps its 5 pillars on /media')
    assert.equal(await page.locator('[data-testid="bottom-nav-media"]').count(),0,'no media pillar in bottom nav')
   }
  }
  // Audit pemeliharaan (task_836b4fd3afb7): densest 11px screens. Each
  // capture asserts the real control is visible first; a landing/login or
  // empty shell never counts as coverage.
  if(!selectedAreaSet){
   await page.goto(new URL('/contacts?view=broadcast',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByRole('tab',{name:/Tulis Broadcast|Write Broadcast/}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.ok((await page.locator('body').innerText()).includes('Broadcast'),'broadcast panel must render its heading')
   await page.screenshot({path:path.join(output,`audit-broadcast-${width}.png`)})
   await page.goto(new URL('/projects/project/deployments',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByText('0a6eef84',{exact:false}).first().waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.ok((await page.locator('body').innerText()).includes('Deployment'),'deployments view must render its tab')
   await page.screenshot({path:path.join(output,`audit-deployments-${width}.png`)})
  }
  if(!selectedAreaSet||wantsArea('tasks','inbox','session')){
   await page.goto(new URL('/audit-peek',origin).href,{waitUntil:'domcontentloaded'})
   await page.locator('[aria-label="Task detail"]').waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.screenshot({path:path.join(output,`audit-task-peek-${width}.png`)})
   try{
    await page.getByText(/Tidak berlaku|Not applicable/).first().waitFor({state:'visible',timeout:10000})
   }catch(error){
    throw new Error(`not-applicable criterion did not render: ${errors.slice(-5).join('\n')}\n${(await page.locator('body').innerText()).slice(-2400)}`,{cause:error})
   }
   const peekText=await page.locator('body').innerText()
   assert.ok(peekText.includes('tidak menghasilkan perubahan kode'),`not-applicable criteria must show its recorded reason; visible text: ${peekText.slice(-2400)}`)
  }
  checks.push({
   width,
   ...(box ? {
    composer_task_disclosure:true,composer_task_autoscroll:true,last_task_visible:true,no_chat_task_card:true,
    full_terminal_height:terminalBox?.height,panel_width:box.width,
    composer_alignment:true,multiline_autoexpand:true,
    inbox_composer_app_theme:inboxSurfaces,
   } : {}),
   ...(wantsArea('session') ? { session_loading_running_completed:true,back_preserves_draft_and_scroll:true,terminal_composer_dark_island:terminalSurfaces } : {}),
   ...(wantsArea('studio') ? { studio_autoexpand:true } : {}),
   ...(wantsArea('settings') ? { settings_verified:true } : {}),
   ...(wantsArea('account') ? { account_verified:true } : {}),
   ...(wantsArea('media') ? { media_verified:true } : {}),
   ...(menuMetrics ? { typing_dots_circular:true,message_context_menu_ui:menuMetrics,message_edit_and_delete:true,secret_input_card:true,canned_responses_cross_device_sync:true } : {}),
   ...(wantsArea('inbox','session') ? { task_session_actor_badge:true,publication_held_status_aligned:true } : {}),
   ...(!selectedAreaSet ? { audit_dense_screens:true } : {}),
  })
  await context.close()
  await browser.close()
  browser=null
 }
 await fs.writeFile(path.join(output,'verification.json'),JSON.stringify({source:'Actual application React components; isolated API fixtures, not live task evidence',checks},null,2))
 console.log(JSON.stringify(checks))
}finally{await browser?.close();await server.close()}
