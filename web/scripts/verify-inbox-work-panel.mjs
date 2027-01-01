// Real React components with isolated API fixtures. Never customer/live evidence.
import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import {createHash} from 'node:crypto'
import {createServer} from 'vite'
import {chromiumLaunchOptions, loadChromium} from './lib/playwright.mjs'
import {createCaptureFilter, ensureOutputDir, equivalentCssColor} from './fixtures/inbox-harness.mjs'
import {createContactsFixture} from './fixtures/inbox-contacts-data.mjs'
import {createMediaFixture} from './fixtures/inbox-media-data.mjs'
import {runInboxTerminalChecks} from './fixtures/inbox-terminal-checks.mjs'
import {runStudioChecks} from './fixtures/studio-checks.mjs'
import {runSettingsAndAccountChecks} from './fixtures/settings-checks.mjs'
import {runSessionChecks} from './fixtures/session-checks.mjs'
import {runInboxActivityChecks} from './fixtures/inbox-activity-checks.mjs'
import {runMediaChecks} from './fixtures/media-checks.mjs'
import {runTaskSessionActorChecks} from './fixtures/task-session-actor-checks.mjs'
const chromium=loadChromium()
const output=await ensureOutputDir(process.argv[2])
// A present-but-empty wanted list means "capture nothing" (e.g. a
// diagrams-only verify-ui run); only an unset variable captures everything.
// Screenshot writes are gated here, never the assertions above each capture.
const shouldCapture=createCaptureFilter()
async function assertAgentAvatarsUseBot(scope, label) {
  const avatars = scope.locator('[data-avatar-type="agent"]')
  const count = await avatars.count()
  assert.ok(count > 0, `${label} must show at least one agent avatar`)
  for (let index = 0; index < count; index += 1) {
    assert.equal(await avatars.nth(index).locator('svg.lucide-bot').count(), 1, `${label} agent avatar ${index + 1} must render the robot icon`)
  }
}
const devnullPreviewPng=await fs.readFile(path.resolve('screenshots/s70-desktop-inbox-mail.png'))
const now='2026-11-06T05:00:00Z',room='work-fixture'
const longScrollRoom='c-long-scroll'
const longScrollContact={id:longScrollRoom,conversation_id:longScrollRoom,name:'Perbaiki lebar gelembung Inbox desktop',type:'agent',agent_id:'agent_cuan',project_id:'project',project_name:'cuan',status:'active',last_message:'Pesan terakhir #57 — viewport harus mendarat di sini.',last_message_at:now,unread_count:0}
const resolveApprovalRoomIDs=['097fe49e-0321-49eb-837e-8a6251b65ab0','77cc9052-c513-4895-8230-25bde00607ae']
const resolutionTaskID="msg_05e4e111-2ef1-4cec-afec-27aba9482746"
const resolutionTaskNote="Periksa arsip yang sudah tercatat dan tuntaskan task terkait jika buktinya lengkap. Status percakapan tidak diubah."
const resolveApprovalRequestID='9d31b95b-a183-42bf-ab4e-abbc9974a7cb'
const {contact, extraContacts, contactsList:baseContactsList}=createContactsFixture(room, now)
const contactsList=process.env.CUAN_INBOX_AUTOSCROLL_ONLY==='1'
  ? [...baseContactsList,longScrollContact]
  : baseContactsList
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
  {id:'task-review',title:'Optimasi & Pembersihan Ruang Penyimpanan',status:'review',priority:'normal',project_id:'project',project_name:'Website',source_room_id:room,created_at:new Date(Date.parse(now)-5000).toISOString(),updated_at:now,latest_attempt:{id:'attempt-review',task_id:'task-review',status:'failed',agent_name:'agent_cuan',runner_id:'runner',finished_at:now},attempts:[{id:'attempt-review',task_id:'task-review',status:'failed',started_at:now,finished_at:now}],latest_progress:'Menunggu pemeriksaan',summary:'Identified disk usage bottlenecks (89% used, 9.0 GiB free)...'},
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
const longScrollOlderMessages=Array.from({length:12},(_,i)=>message('long-older-'+(i+1),'Pesan arsip lama #'+(i+1)+' yang dimuat lewat pagination.',{room_id:longScrollRoom,created_at:new Date(Date.parse(now)-(69-i)*60000).toISOString()}))
const longScrollMessages=[
  ...Array.from({length:24},(_,i)=>message('long-pre-'+(i+1),'Pesan awal #'+(i+1)+' pada percakapan panjang.',{room_id:longScrollRoom,created_at:new Date(Date.parse(now)-(57-i)*60000).toISOString()})),
  message('long-media-25','Hari ini di Cuan, fokus kami sederhana: membuat asisten kerja terasa makin ringan saat dipakai sehari-hari, lebih mudah dihubungkan ke layanan bisnis yang sudah Anda pakai, dan jauh lebih tenang saat menangani pekerjaan panjang.\n\nSelama ini, menghubungkan alat eksternal atau Google Workspace masih terasa terlalu teknis—dan ketika percakapan di Inbox makin panjang atau koneksi sempat tersendat, lampiran maupun progres kerja berisiko terputus. Dalam 24 jam terakhir, kami membereskan fondasi itu langsung dari akarnya.\n\nParagraf tambahan satu untuk memastikan kontrol Baca selengkapnya tampil pada gelembung panjang.\n\nParagraf tambahan dua untuk mendorong tinggi gelembung melampaui batas preview awal.\n\nParagraf tambahan tiga agar perubahan tinggi konten setelah font dan gambar selesai dimuat benar-benar teruji di browser.\n\nParagraf tambahan empat sebagai penutup pesan panjang.',{
    room_id:longScrollRoom,
    created_at:new Date(Date.parse(now)-33*60000).toISOString(),
    attachments:[{id:'long-scroll-img',name:'s70-desktop-inbox-mail.png',type:'image/png',size:devnullPreviewPng.length,url:'/api/v1/chat/attachments/long-scroll-img'}],
    approval_plan:{title:'Posting Daily Ship Log Cuan ke dev-null.sh',description:'Publikasikan naskah Daily Ship Log 24 jam terakhir di atas ke dev-null.sh.',approve_label:'Setujui',execution_category:'ops'},
    approval_request_id:'long-scroll-approve-1',
    approval_accepted:true,
  }),
  ...Array.from({length:31},(_,i)=>message('long-post-'+(i+26),'Tindak lanjut #'+(i+26)+' setelah gambar dan kartu persetujuan.',{room_id:longScrollRoom,created_at:new Date(Date.parse(now)-(32-i)*60000).toISOString()})),
  message('long-last-57','Pesan terakhir #57 — viewport harus mendarat di sini.',{room_id:longScrollRoom,created_at:now}),
].map((item,index)=>({...item,id:index+1}))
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
  const active=location.pathname==='/inbox'?undefined:location.pathname.startsWith('/inbox/c-long-scroll')?${JSON.stringify(longScrollContact)}:location.pathname.startsWith('/inbox/c-pub-held')?(contactsList.find(c=>c.id==='c-pub-held')||contact):location.pathname.startsWith('/inbox/c-qa-isolated')?(contactsList.find(c=>c.id==='c-qa-isolated')||contact):location.pathname.startsWith('/inbox/c-agent')?(contactsList.find(c=>c.id==='c-agent')||contact):location.pathname.startsWith('/inbox/c-review')?(contactsList.find(c=>c.id==='c-review')||contact):contact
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
  const inboxProjectsFixture=[{id:'project',name:'cuan'}];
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
 if(req.url==='/inbox'||req.url.startsWith('/inbox?')||req.url.startsWith('/fixture-schedules')||req.url.startsWith('/inbox/work-fixture')||req.url.startsWith('/inbox/c-long-scroll')||req.url.startsWith('/inbox/c-agent')||req.url.startsWith('/inbox/c-qa-isolated')||req.url.startsWith('/inbox/c-pub-held')||req.url.startsWith('/inbox/c-review')||/^\/tasks\/[^/]+\/sessions\//.test(req.url)||/^\/projects\/[^/]+\/tasks\//.test(req.url)||/^\/projects\/[^/]+\/deployments(\?|$)/.test(req.url)||req.url.startsWith('/studio')||req.url.startsWith('/contacts')||req.url.startsWith('/audit-peek')||req.url.startsWith('/settings/')||req.url.startsWith('/projects/project/settings')){res.setHeader('Content-Type','text/html');res.end(await server.transformIndexHtml(req.url,'<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/__work_entry.jsx"></script></body></html>'))}
 else next()
})}}]})
await server.listen()
const origin=server.resolvedUrls.local[0]
// Vite transforms modules on first request. On a small, busy runner the cold
// entry transform can exceed Playwright's 30s navigation default, which used to
// fail the whole visual gate and burn the attempt (an esbuild deadlock followed
// the aborted first navigation). Warm the entry before any browser starts.
await server.transformRequest('/__work_entry.jsx')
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
 const inboxAutoscrollOnly=process.env.CUAN_INBOX_AUTOSCROLL_ONLY==='1'
 const inboxHeaderOnly=process.env.CUAN_INBOX_HEADER_ONLY==='1'
 const inboxErrorsOnly=process.env.CUAN_INBOX_ERRORS_ONLY==='1'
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
 for(const width of (inboxHeaderOnly?[390,1440]:inboxErrorsOnly?[390]:((projectTerminalOnly||schedulesOnly||resolutionApprovalOnly||inboxTabsOnly||inboxTerminalOnly||process.env.CUAN_WORKFLOW_NATIVE==='1')?(wants1920Capture?[390,1440,1920]:[390,1440]):[390,1440,1920]))){
  // Each viewport starts with the same task state. The completion scenario
  // only changes the responses for its own browser context.
  let workTaskOverride=null
  browser=process.env.CUAN_REMOTE_BROWSER_URL
    ? await chromium.connectOverCDP(process.env.CUAN_REMOTE_BROWSER_URL)
    : await chromium.launch(chromiumLaunchOptions())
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
   Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async()=>{}}})
  })
  const page=await context.newPage(),errors=[],domNestingWarnings=[],expectedHttpErrors=[],observedHttpErrors=[],consoleErrors=[]
  const expectedErrorRequests=new Map()
  const fulfillExpectedError=(route,response,reason)=>{
    const request=route.request(),key=`${request.method()} ${new URL(request.url()).pathname}`
    expectedErrorRequests.set(request,{key,status:response.status,reason})
    return route.fulfill(response)
  }
  const assertExpectedErrorsObserved=()=>{
    // Match by exact Request identity so a duplicate background fetch dropped
    // silently by Chromium during navigation/unmount (emitting neither
    // 'response' nor 'requestfailed' nor a console error) never shifts FIFO
    // expectations or masks an unexercised negative fixture.
    const observedKeys=new Set(expectedHttpErrors.map(({method,url,expected_status,reason})=>`${method} ${url} ${expected_status} ${reason}`))
    const unobserved=[...expectedErrorRequests.values()].filter(({key,status,reason})=>!observedKeys.has(`${key} ${status} ${reason}`))
    assert.deepEqual(unobserved,[],`Every expected negative fixture response must be observed by the browser: ${JSON.stringify(unobserved)}`)
  }
  const assertExpectedHttpErrors=()=>{
    const responseKey=({status,method,url})=>`${method} ${url} ${status}`
    assert.deepEqual(
      observedHttpErrors.map(responseKey).sort(),
      expectedHttpErrors.map(responseKey).sort(),
      'Every HTTP error must come from an explicitly expected fixture request',
    )
  }
  page.on('response',response=>{
    if(response.status()>=400)observedHttpErrors.push({status:response.status(),method:response.request().method(),url:new URL(response.url()).pathname})
    const request=response.request(),expected=expectedErrorRequests.get(request)
    if(expected){
      expectedErrorRequests.delete(request)
      expectedHttpErrors.push({status:response.status(),expected_status:expected.status,reason:expected.reason,method:request.method(),url:new URL(response.url()).pathname})
    }
  })
  page.on('console',message=>{
    if(message.type()==='error')consoleErrors.push(message.text())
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
  const fixtureTerminalQuickReplies=[
   {id:'term-qr-continue',shortcut:'lanjut',title:'Lanjutkan',content:'Lanjutkan langkah berikutnya dan verifikasi hasilnya.',created_at:now,updated_at:now},
   {id:'term-qr-test',shortcut:'test',title:'Jalankan test',content:'Jalankan test terkait dan tampilkan hasilnya.',created_at:now,updated_at:now}
  ]
  page.on('pageerror',error=>errors.push(error.stack || error.message))
  const conversationSnapshotFor=(reqId,activeRequests=[],beforeId=null)=>{
   if(inboxHeaderOnly&&(reqId==='c-agent'||reqId==='c-review'))return {messages:[],tasks:[],requests:[]}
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
   if(reqId===longScrollRoom){
    if(beforeId){
     return {messages:longScrollOlderMessages,tasks:[],requests:[],has_more:false}
    }
    return {messages:longScrollMessages,tasks:[],requests:[],has_more:true}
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
  let scheduledTasksFixture=null
  let lastDuplicatePayload=null
  const resetScheduledTasksFixture=()=>{
    const nextRun=new Date(Date.now()+19*60_000).toISOString()
    scheduledTasksFixture=[
      {id:'weekly-review',title:'Ringkasan mingguan',prompt:'Rangkum pekerjaan tim.',project_id:'proj-cuan',enabled:true,last_status:'success',next_run_at:nextRun,created_at:now,schedule_type:'daily',time_of_day:'09:00',timezone:'Asia/Jakarta'},
      {id:'support-review',title:'Periksa Inbox dukungan',prompt:'Catat percakapan yang perlu ditinjau.',enabled:true,last_status:'failed',next_run_at:nextRun,created_at:now,schedule_type:'daily',time_of_day:'09:00',timezone:'Asia/Jakarta'},
      {id:'report-paused',title:'Laporan bulanan',prompt:'Buat ringkasan laporan bulanan.',enabled:false,last_status:'success',next_run_at:nextRun,created_at:now,schedule_type:'daily',time_of_day:'09:00',timezone:'Asia/Jakarta'},
    ]
    lastDuplicatePayload=null
  }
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
  const contactsCsvFixture=[
   {id:'csv-alpha',name:'=Alpha, Admin',email:'alpha@example.test',type:'customer',product:'Website',conversation_id:'csv-alpha',tags:['priority'],updated_at:now},
   {id:'csv-beta',name:'Beta Admin',email:'beta@example.test',type:'customer',product:'Added manually',is_manual:true,conversation_id:'csv-beta',tags:['prospect'],updated_at:now},
   {id:'csv-archived',name:'Archived Admin',email:'archived@example.test',type:'customer',product:'Website',conversation_id:'csv-archived',tags:['priority'],updated_at:now},
  ]
  let notificationsEmpty=false
  const handleApiRoute=async route=>{
   const pathname=new URL(route.request().url()).pathname
   if(!pathname.startsWith('/api/'))return route.continue()
   let data={}
   const taskDetailMatch=pathname.match(/^\/api\/v1\/tasks\/([^/]+)$/)
   if(taskDetailMatch&&route.request().method()==='GET'){
    const taskId=decodeURIComponent(taskDetailMatch[1])
    taskDetailRequests.set(taskId,(taskDetailRequests.get(taskId)||0)+1)
   }
   if(pathname==='/api/v1/notifications'&&route.request().method()==='GET'){
    data=notificationsEmpty?{items:[],unread_count:0}:{items:[
      {id:'notif-approval',kind:'approval',title:'Review website proposal',context:'Website',summary:'Approval requested for the new navigation.',status:'Needs approval',href:'/tasks/task-review',created_at:now,read:false},
      {id:'notif-blocker',kind:'blocker',title:'Reply needs attention',context:'Customer support',summary:'A reply could not finish.',status:'Needs attention',href:'/inbox/work-fixture',created_at:now,read:true},
      {id:'notif-completed',kind:'completed',title:'Deploy completed',context:'Website',summary:'Release verification finished.',status:'Completed',href:'/tasks/task-1',created_at:now,read:true},
      {id:'notif-customer',kind:'customer',title:'New customer message',context:'Live chat',summary:'Question about invoice-73.',status:'Customer message',href:'/inbox/work-fixture',created_at:now,read:false},
    ],unread_count:2}
   }
   else if(pathname==='/api/v1/tasks/audit-readonly-peek'&&route.request().method()==='GET'){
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
     if(!scheduledTasksFixture)resetScheduledTasksFixture()
     if(route.request().method()==='POST'){
       const body=route.request().postDataJSON()||{}
       lastDuplicatePayload=body
       const created={
         ...body,
         id:`sched-copy-${scheduledTasksFixture.length+1}`,
         enabled:body.enabled!==false,
         created_at:now,
         last_status:'idle',
         next_run_at:body.enabled===false?null:new Date(Date.now()+19*60_000).toISOString(),
       }
       scheduledTasksFixture=[...scheduledTasksFixture,created]
       return route.fulfill({status:201,contentType:'application/json',body:JSON.stringify(created)})
     }
     data={tasks:scheduledTasksFixture}
   }
   else if(pathname==='/api/v1/settings/shared-env'){
     data={keys:['NERD_API_SECRET','NEW_VPS_SSH_PASSWORD']}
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
     return fulfillExpectedError(route,{status:500,contentType:'text/plain',body:'preview unavailable'},'gallery preview failure state')
   }
   else if(pathname==='/api/v1/chat/attachments/mix-1'||pathname==='/api/v1/chat/attachments/mix-4'){
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
   else if(pathname==='/api/v1/chat/attachments/long-scroll-img'){
     await new Promise(resolve=>setTimeout(resolve,300))
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
   else if(pathname==='/api/v1/chat/attachments/devnull-img'||/\/chat\/attachments\/(img-|desain-)/.test(pathname)){
     return route.fulfill({status:200,contentType:'image/png',body:devnullPreviewPng})
   }
    else if(pathname==='/api/v1/media'){
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(mediaFixtureList(route.request().url()))})
    }
    else if(pathname==='/api/v1/chat/attachments/media-orphan-1'){
     return fulfillExpectedError(route,{status:503,contentType:'text/plain',body:'download unavailable'},'media download failure state')
    }
    else if(pathname.startsWith('/api/v1/chat/attachments/media-')){
     return route.fulfill({status:200,contentType:'application/octet-stream',body:'fixture download'})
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
       return fulfillExpectedError(route,{status:409,contentType:'application/json',body:JSON.stringify({error:'This recommendation is no longer current. Check the latest task result before approving.'})},'stale approval conflict state')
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
     const beforeId=new URL(route.request().url()).searchParams.get('before_id')
     const convSnap=conversationSnapshotFor(reqId,activeRequests,beforeId)
     data={messages:convSnap.messages,tasks:convSnap.tasks,contact:matchedContact,requests:convSnap.requests,...(convSnap.has_more!==undefined?{has_more:convSnap.has_more}:{})}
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
      latest_attempt:{id:'attempt-review',task_id:'task-review',status:'failed',agent_name:'agent_cuan',runner_id:'runner',finished_at:now},
      latest_progress:'Menunggu pemeriksaan',summary:'Pembersihan cache berhasil dieksekusi.',
      attempts:[{id:'attempt-review',task_id:'task-review',status:'failed',started_at:now,finished_at:now}],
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
   else if(pathname==='/api/v1/item-preferences'&&new URL(route.request().url()).searchParams.get('kind')==='contact')data={items:{'csv-archived':{archived_at:now}}}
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
   else if(pathname==='/api/v1/contacts/search'){
    const q=new URL(route.request().url()).searchParams.get('q')
    if(q==='fixture-error')return fulfillExpectedError(route,{status:500,contentType:'application/json',body:JSON.stringify({error:'Fixture search failed'})},'search API failure state')
    if(q==='slow-fixture')await new Promise(resolve=>setTimeout(resolve,600))
    const haystack=value=>[value.name,value.email,...(value.tags||[])].join(' ').toLowerCase()
    data={contacts:contactsCsvFixture.filter(c=>haystack(c).includes(q.toLowerCase())),has_more:false}
   }
   else if(pathname==='/api/v1/contacts'&&route.request().method()==='GET'){
    const loadingFixture=new URL(page.url()).searchParams.get('contacts-fixture')==='loading'
    const emptyFixture=new URL(page.url()).searchParams.get('contacts-fixture')==='empty'
    if(loadingFixture)await new Promise(resolve=>setTimeout(resolve,600))
    data={contacts:emptyFixture?[]:contactsCsvFixture}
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
   else if(/^\/api\/(v1\/)?terminal\/quick-replies$/.test(pathname)){
    if(route.request().method()==='POST'){
     const body=route.request().postDataJSON()||{}
     const id=(body.id&&String(body.id).trim())||`term-qr-${Date.now()}`
     const existing=fixtureTerminalQuickReplies.find(x=>x.id===id)
     if(existing)return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(existing)})
     const created={id,title:String(body.title||'').trim(),content:String(body.content||'').trim(),shortcut:String(body.shortcut||'').trim().replace(/^\/+/,''),created_at:now,updated_at:now}
     fixtureTerminalQuickReplies.unshift(created)
     return route.fulfill({status:201,contentType:'application/json',body:JSON.stringify(created)})
    }
    return route.fulfill({status:200,contentType:'application/json',headers:{'Cache-Control':'no-store'},body:JSON.stringify({quick_replies:fixtureTerminalQuickReplies,total:fixtureTerminalQuickReplies.length})})
   }
   else if(/^\/api\/(v1\/)?terminal\/quick-replies\/[^/]+$/.test(pathname)){
    const qrId=decodeURIComponent(pathname.split('/').pop()||'')
    const idx=fixtureTerminalQuickReplies.findIndex(x=>x.id===qrId)
    if(route.request().method()==='DELETE'){
     if(idx===-1)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'Quick reply not found'})})
     fixtureTerminalQuickReplies.splice(idx,1)
     return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({ok:true})})
    }
    if(idx===-1)return route.fulfill({status:404,contentType:'application/json',body:JSON.stringify({error:'Quick reply not found'})})
    const body=route.request().postDataJSON()||{}
    const updated={...fixtureTerminalQuickReplies[idx],title:String(body.title||'').trim(),content:String(body.content||'').trim(),shortcut:String(body.shortcut||'').trim().replace(/^\/+/,''),updated_at:now}
    fixtureTerminalQuickReplies[idx]=updated
    return route.fulfill({status:200,contentType:'application/json',body:JSON.stringify(updated)})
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
  if(inboxHeaderOnly){
   await page.goto(new URL('/inbox/c-agent',origin).href,{waitUntil:'domcontentloaded'})
   const boundHeader=page.locator('[data-testid="chat-room-project-name"]')
   await boundHeader.waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal((await boundHeader.innerText()).trim(),'cuan',`Bound Chat Room header must use the consistent project label (${width}px)`)
   const headerName=page.locator('.wa-chat-header h2').first()
   await headerName.waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal((await headerName.innerText()).trim(),'@cuan',`Agent Chat Room header must show its agent label (${width}px)`)
   await page.getByText('Menyambung ulang…',{exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.evaluate(()=>window.__cuanFlushToastTimers?.())
   await page.locator('[data-testid="system-update-toast"]').waitFor({state:'hidden',timeout:setupTimeoutMs})
   await assertAgentAvatarsUseBot(page.locator('.wa-chat-header'),`Bound agent chat header ${width}px`)
   await page.screenshot({path:path.join(output,`chat-room-project-header-${width}.png`)})
   await page.goto(new URL('/inbox/c-review',origin).href,{waitUntil:'domcontentloaded'})
   await page.locator('.wa-chat-header h2').first().waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await page.locator('[data-testid="chat-room-project-name"]').count(),0,`Unbound Chat Room header must not render a project label (${width}px)`)
   await page.screenshot({path:path.join(output,`chat-room-unbound-header-${width}.png`)})
   assert.deepEqual(errors,[],`Inbox header fixture must mount without browser exceptions (${width}px)`)
   assert.deepEqual(consoleErrors,[],`Inbox header fixture must not produce browser console errors (${width}px): ${JSON.stringify(observedHttpErrors)}`)
   checks.push({width,inbox_bound_and_unbound_headers:true,project_label:'cuan',agent_label:'@cuan'})
   await context.close()
   await browser.close()
   browser=null
   continue
  }
  if(inboxErrorsOnly){
   await page.goto(new URL('/inbox/c-agent',origin).href,{waitUntil:'domcontentloaded'})
   console.log(`Inbox negative-response fixture opened at ${width}px`)
   const mixedGallery=page.locator('[data-testid="attachment-gallery"]:has(button[aria-label*="mix-art.svg"])')
   await mixedGallery.waitFor({state:'visible',timeout:setupTimeoutMs})
   console.log('Inbox mixed attachment gallery is visible')
   await mixedGallery.locator('button').first().click()
   const previewDialog=page.locator('dialog[open]')
   await previewDialog.waitFor({state:'visible',timeout:setupTimeoutMs})
   const mixNext=previewDialog.getByTestId('gallery-next')
   await mixNext.click()
   await mixNext.click()
   await previewDialog.locator('div[role="alert"]').filter({hasText:'Gagal memuat pratinjau file'}).waitFor({state:'visible',timeout:setupTimeoutMs})
   console.log('Expected broken-image preview state is visible')
   await page.screenshot({path:path.join(output,`inbox-gallery-error-3of4-${width}.png`)})
   await previewDialog.locator('button[aria-label="Tutup"], button[aria-label="Close"]').first().click()
   await previewDialog.waitFor({state:'hidden',timeout:setupTimeoutMs})
   const expiredCard=page.locator('[data-testid="approval-card"]').filter({hasText:'Lanjutkan pemeriksaan berkala'})
   await expiredCard.waitFor({state:'visible',timeout:setupTimeoutMs})
   await expiredCard.getByRole('button',{name:/Approve|Setujui/i}).click()
   await page.getByText('Rekomendasi persetujuan ini sudah tidak berlaku karena status tugas telah diperbarui.').waitFor({state:'visible',timeout:setupTimeoutMs})
   console.log('Expected stale-approval response state is visible')
   const consoleErrorStatuses=consoleErrors.map(text=>text.match(/status of (\d{3})/)?.[1]).filter(Boolean).map(Number).sort((a,b)=>a-b)
   const expectedErrorStatuses=expectedHttpErrors.map(response=>response.status).sort((a,b)=>a-b)
   assert.equal(consoleErrorStatuses.length,consoleErrors.length,'Every browser console error must identify an HTTP response status')
   assert.ok(expectedHttpErrors.every(response=>response.status===response.expected_status),'Expected negative fixture responses must return their declared HTTP status')
   assertExpectedErrorsObserved()
   assertExpectedHttpErrors()
   assert.deepEqual(consoleErrorStatuses,expectedErrorStatuses,'Browser console HTTP errors must match only explicitly expected negative fixture responses')
   assert.deepEqual(errors,[],`Inbox negative response states must not cause browser exceptions (${width}px)`)
   checks.push({width,inbox_expected_error_responses:expectedHttpErrors})
   await context.close()
   await browser.close()
   browser=null
   continue
  }
  if(wantsArea('notifications')){
   await page.goto(new URL('/notifications',origin).href,{waitUntil:'domcontentloaded'})
   const search=page.getByRole('searchbox',{name:/Search notifications|Cari notifikasi/})
   const kind=page.getByRole('combobox',{name:/Notification type|Jenis notifikasi/})
   await search.waitFor({state:'visible',timeout:setupTimeoutMs})
   await kind.waitFor({state:'visible',timeout:setupTimeoutMs})
   const rows=page.locator('ul.divide-y > li')
   await page.waitForFunction(()=>document.querySelectorAll('ul.divide-y > li').length===4,undefined,{timeout:setupTimeoutMs})
   await kind.selectOption('customer')
   await search.fill('invoice-73')
   await page.getByRole('navigation',{name:/Notification filters|Filter notifikasi/}).getByRole('link',{name:/Unread|Belum dibaca/}).click()
   await page.waitForFunction(()=>new URL(location.href).searchParams.get('filter')==='unread'&&new URL(location.href).searchParams.get('kind')==='customer'&&new URL(location.href).searchParams.get('q')==='invoice-73',undefined,{timeout:setupTimeoutMs})
   assert.equal(await rows.count(),1,'unread + customer kind + search should match only the customer notification')
   assert.match(await rows.first().innerText(),/invoice-73/,'the combined result contains the searched customer message')
   assert.ok(await search.isVisible()&&await kind.isVisible(),'search and kind controls are visible before the filtered capture')
   await page.screenshot({path:path.join(output,`notifications-filtered-${width}.png`)})
   await search.fill('no-such-notification')
   await page.getByText(/No notifications match|Tidak ada notifikasi yang cocok/).waitFor({state:'visible',timeout:setupTimeoutMs})
   const reset=page.getByRole('button',{name:/Show all notifications|Tampilkan semua notifikasi/})
   await reset.waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await page.getByRole('button', {name:/Show all notifications|Tampilkan semua notifikasi/}).count(),1,'empty filtered state offers one reset button')
   await page.screenshot({path:path.join(output,`notifications-empty-${width}.png`)})
   await reset.click()
   await page.waitForFunction(()=>location.pathname==='/notifications'&&!location.search,undefined,{timeout:setupTimeoutMs})
   await page.waitForFunction(()=>document.querySelector('input[type="search"]')?.value===''&&document.querySelector('#notification-kind-filter')?.value==='all',undefined,{timeout:setupTimeoutMs})
   assert.equal(await search.inputValue(),'','reset clears the search field')
   assert.equal(await kind.inputValue(),'all','reset clears the kind filter')
   assert.equal(await rows.count(),4,'reset restores all notifications and the All status')
   notificationsEmpty=true
   try{
    await page.goto(new URL('/notifications?filter=unread&kind=customer&q=invoice-73',origin).href,{waitUntil:'domcontentloaded'})
    await search.waitFor({state:'visible',timeout:setupTimeoutMs})
    await page.getByText(/No notifications match|Tidak ada notifikasi yang cocok/).waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await page.getByText(/You’re all caught up|Semua sudah diperiksa/).count(),0,'empty API list with active filters shows no-match copy instead of caught-up state')
    const emptyReset=page.getByRole('button',{name:/Show all notifications|Tampilkan semua notifikasi/})
    await emptyReset.waitFor({state:'visible',timeout:setupTimeoutMs})
    assert.equal(await emptyReset.count(),1,'empty API list with active filters offers exactly one reset button')
    await emptyReset.click()
    await page.waitForFunction(()=>location.pathname==='/notifications'&&!location.search,undefined,{timeout:setupTimeoutMs})
    await page.waitForFunction(()=>document.querySelector('input[type="search"]')?.value===''&&document.querySelector('#notification-kind-filter')?.value==='all',undefined,{timeout:setupTimeoutMs})
    assert.equal(await search.inputValue(),'','empty-source reset clears the search field')
    assert.equal(await kind.inputValue(),'all','empty-source reset clears the kind filter')
    await page.getByText(/You’re all caught up|Semua sudah diperiksa/).waitFor({state:'visible',timeout:setupTimeoutMs})
   }finally{
    notificationsEmpty=false
   }
  }
  if(wantsArea('contacts')){
   page.setDefaultTimeout(10000)
   let csvDownloadCount=0,contactPageErrors=[]
   page.on('download',()=>{csvDownloadCount++})
   page.on('pageerror',error=>contactPageErrors.push(error.message))
   const parseCsvRows=text=>{
    const input=text.replace(/^\uFEFF/,'');const rows=[];let row=[],field='',quoted=false
    for(let i=0;i<input.length;i++){
     const char=input[i]
     if(quoted){if(char==='"'&&input[i+1]==='"'){field+='"';i++}else if(char==='"')quoted=false;else field+=char;continue}
     if(char==='"'){quoted=true;continue}
     if(char===','){row.push(field);field='';continue}
     if(char==='\r'&&input[i+1]==='\n'){row.push(field);rows.push(row);row=[];field='';i++;continue}
     if(char==='\n'||char==='\r'){row.push(field);rows.push(row);row=[];field='';continue}
     field+=char
    }
    if(field||row.length){row.push(field);rows.push(row)}
    return rows
   }
   const assertCsvNames=async(expected,context)=>{
    await page.waitForFunction(count=>document.querySelectorAll('.contact-list-row').length===count,expected.length,{timeout:setupTimeoutMs})
    const visible=await page.locator('.contact-list-row [data-list-row-content] > span:nth-child(2) > span:first-child').allTextContents()
    const before=csvDownloadCount,downloadPromise=page.waitForEvent('download')
    await exportButton.click();const download=await downloadPromise
    assert.match(download.suggestedFilename(),/^kontak-\d{4}-\d{2}-\d{2}\.csv$/,`${context}: dated filename`)
    const csv=await fs.readFile(await download.path(),'utf8')
    assert.ok(csv.startsWith('\uFEFF'),`${context}: UTF-8 BOM`)
    const rows=parseCsvRows(csv)
    assert.deepEqual(rows[0],['Nama','Email','Label','Sumber','Status','Terakhir Diperbarui','Catatan'],`${context}: localized column order`)
    assert.deepEqual(rows.slice(1).map(row=>row[0]),expected,`${context}: CSV rows exactly match the visible contacts`)
    assert.deepEqual(visible,expected.map(name=>name.replace(/^'=Alpha, Admin$/,"=Alpha, Admin")),`${context}: visible contacts match fixture expectation`)
    assert.equal(csvDownloadCount,before+1,`${context}: one download`)
    if(context==='label filter')assert.ok(rows[1][0].startsWith("'=Alpha"),'Formula-leading name is protected in the actual CSV download')
   }
   await page.goto(new URL('/contacts',origin).href,{waitUntil:'domcontentloaded'})
   const exportButton=page.getByRole('button',{name:'Unduh kontak sebagai CSV'})
   await exportButton.waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.getByRole('heading',{name:/Kontak|Contacts/}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isEnabled(),true,'CSV download is enabled when contacts are visible')
   const header=page.locator('aside[aria-label="Daftar kontak"] header').first()
   assert.equal(await header.count(),1,'Contacts header must be present')
   const controls=await header.locator('button').evaluateAll((buttons)=>buttons.map((button)=>{
    const rect=button.getBoundingClientRect();return {left:rect.left,right:rect.right,top:rect.top,bottom:rect.bottom}
   }))
   assert.ok(controls.every((box)=>box.left>=0&&box.right<=width&&box.bottom>box.top),'Contacts header controls must fit the viewport without clipping')
   await page.screenshot({path:path.join(output,`contacts-list-${width}.png`)})
   await assertCsvNames(["'=Alpha, Admin",'Beta Admin'],'default list')
   await page.getByRole('button',{name:'Cari kontak'}).click()
   await page.getByRole('button',{name:'Filter'}).click()
   await page.getByRole('combobox',{name:'Filter berdasarkan tag'}).selectOption('priority')
   await assertCsvNames(["'=Alpha, Admin"],'label filter')
   await page.goto(new URL('/contacts',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByRole('button',{name:'Cari kontak'}).click()
   await page.getByRole('button',{name:'Filter'}).click()
   await page.getByRole('combobox',{name:'Filter berdasarkan sumber'}).selectOption('Added manually')
   await assertCsvNames(['Beta Admin'],'source filter')
   await page.goto(new URL('/contacts',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByRole('button',{name:'Cari kontak'}).click()
   await page.getByRole('button',{name:'Filter'}).click()
   await page.getByRole('button',{name:'Kontak diarsipkan'}).click()
   await assertCsvNames(['Archived Admin'],'archived status filter')
   await page.goto(new URL('/contacts',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByRole('button',{name:'Cari kontak'}).click()
   const searchInput=page.getByRole('searchbox',{name:'Cari kontak dan catatan'})
   await searchInput.fill('Alpha')
   await page.locator('.contact-list-row').filter({hasText:'Alpha, Admin'}).waitFor({state:'visible',timeout:setupTimeoutMs})
   await assertCsvNames(["'=Alpha, Admin"],'search filter')
   await searchInput.fill('no-results')
   await page.getByText('Tidak ada kontak yang cocok.',{exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isDisabled(),true,'CSV download must disable when search returns no contacts')
   let disabledCount=csvDownloadCount
   await exportButton.evaluate(button=>button.click());await page.waitForTimeout(50)
   assert.equal(csvDownloadCount,disabledCount,'Disabled empty-result click must not download')
   await searchInput.fill('fixture-error')
   await page.getByRole('alert').waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isDisabled(),true,'CSV download must disable when contact search fails')
   disabledCount=csvDownloadCount
   await exportButton.evaluate(button=>button.click());await page.waitForTimeout(50)
   assert.equal(csvDownloadCount,disabledCount,'Disabled error-state click must not download')
   await searchInput.fill('slow-fixture')
   await page.getByText('Mencari…',{exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isDisabled(),true,'CSV download must disable while searching')
   disabledCount=csvDownloadCount
   await exportButton.evaluate(button=>button.click());await page.waitForTimeout(50)
   assert.equal(csvDownloadCount,disabledCount,'Disabled searching click must not download')
   await page.goto(new URL('/contacts?contacts-fixture=loading',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByText('Memuat kontak…',{exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isDisabled(),true,'CSV download must disable while loading contacts')
   disabledCount=csvDownloadCount
   await exportButton.evaluate(button=>button.click());await page.waitForTimeout(50)
   assert.equal(csvDownloadCount,disabledCount,'Disabled loading click must not download')
   await page.goto(new URL('/contacts?contacts-fixture=empty',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByText('Belum ada kontak',{exact:true}).waitFor({state:'visible',timeout:setupTimeoutMs})
   assert.equal(await exportButton.isDisabled(),true,'CSV download must disable for a genuinely empty contact list')
   disabledCount=csvDownloadCount
   await exportButton.evaluate(button=>button.click());await page.waitForTimeout(50)
   assert.equal(csvDownloadCount,disabledCount,'Disabled empty-list click must not download')
   assert.deepEqual(contactPageErrors,[],'Disabled click attempts must not cause runtime errors')
  }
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
  if(inboxAutoscrollOnly){
   await page.goto(new URL('/inbox/c-agent?scroll-switch-fixture=1',origin).href,{waitUntil:'domcontentloaded'})
   await page.locator('.wa-chat-header h2').first().waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.evaluate(()=>window.__cuanFlushToastTimers?.())
   await page.locator('[data-testid="system-update-toast"]').waitFor({state:'hidden',timeout:setupTimeoutMs})
   if(width<1200){
    const back=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
    await back.waitFor({state:'visible',timeout:setupTimeoutMs})
    await back.click()
   }
   const longScrollRow=page.locator('[data-testid="conversation-item"]:visible').filter({hasText:'Perbaiki lebar gelembung Inbox desktop'}).first()
   await longScrollRow.waitFor({state:'visible',timeout:setupTimeoutMs})
   await longScrollRow.click()
   await page.waitForURL(url=>url.pathname.startsWith('/inbox/c-long-scroll'),{timeout:setupTimeoutMs})
   const longList=page.locator('.inbox-message-list')
   await longList.waitFor({state:'visible',timeout:setupTimeoutMs})
   await longList.getByText('Pesan terakhir #57 — viewport harus mendarat di sini.').waitFor({state:'attached',timeout:setupTimeoutMs})
   await page.waitForFunction(()=>{
    const img=document.querySelector('.inbox-message-list img[alt="s70-desktop-inbox-mail.png"]')
    return Boolean(img&&img.complete&&img.naturalHeight>0)
   },undefined,{timeout:setupTimeoutMs})
   await longList.locator('button:has-text("Baca selengkapnya"), button:has-text("Read more")').first().waitFor({state:'attached',timeout:setupTimeoutMs})
   await longList.getByText('Posting Daily Ship Log Cuan ke dev-null.sh').first().waitFor({state:'attached',timeout:setupTimeoutMs})
   await longList.getByText(/Disetujui|Approved/).first().waitFor({state:'attached',timeout:setupTimeoutMs})
   const bottomMetrics=await longList.evaluate(el=>({scrollTop:el.scrollTop,scrollHeight:el.scrollHeight,clientHeight:el.clientHeight,distance:el.scrollHeight-el.scrollTop-el.clientHeight}))
   assert.ok(bottomMetrics.distance<=20,`Room switch with async image and approval card must land at bottom at ${width}px: ${JSON.stringify(bottomMetrics)}`)
   const lastMessageBox=await longList.locator('[data-message-id="long-last-57"]').boundingBox()
   const listBox=await longList.boundingBox()
   assert.ok(lastMessageBox&&listBox&&lastMessageBox.y>=listBox.y-1&&lastMessageBox.y+lastMessageBox.height<=listBox.y+listBox.height+20,`Message #57 must be in the viewport after room switch at ${width}px: message=${JSON.stringify(lastMessageBox)}, list=${JSON.stringify(listBox)}`)
   const scrollBtnWrapper=page.locator('[data-testid="scroll-to-bottom-button"]').locator('..').locator('..')
   assert.equal(await scrollBtnWrapper.getAttribute('aria-hidden'),'true',`Scroll-to-bottom button must be hidden at bottom after room switch at ${width}px`)
   assert.equal(await page.locator('[data-testid="scroll-to-bottom-badge"]').count(),0,`No stale scroll-to-bottom badge after room switch at ${width}px`)
   await page.screenshot({path:path.join(output,`inbox-autoscroll-bottom-${width}.png`)})
   await longList.evaluate(el=>{el.scrollTop=400;el.dispatchEvent(new Event('scroll'))})
   await page.waitForFunction(()=>Math.abs(document.querySelector('.inbox-message-list')?.scrollTop-400)<=20)
   assert.equal(await scrollBtnWrapper.getAttribute('aria-hidden'),'false',`Scroll-to-bottom button must appear after manual upward scroll at ${width}px`)
   await page.screenshot({path:path.join(output,`inbox-autoscroll-scrolled-up-${width}.png`)})
   await longList.evaluate(el=>{el.scrollTop=0;el.dispatchEvent(new Event('scroll'))})
   const loadOlderBtn=longList.getByRole('button',{name:/Muat pesan sebelumnya|Load older messages/}).first()
   await loadOlderBtn.waitFor({state:'visible',timeout:setupTimeoutMs})
   const beforeLoadMetrics=await longList.evaluate(el=>({scrollTop:el.scrollTop,scrollHeight:el.scrollHeight}))
   await loadOlderBtn.click()
   await longList.getByText('Pesan arsip lama #1 yang dimuat lewat pagination.').waitFor({state:'attached',timeout:setupTimeoutMs})
   const afterLoadMetrics=await longList.evaluate(el=>({scrollTop:el.scrollTop,scrollHeight:el.scrollHeight,distance:el.scrollHeight-el.scrollTop-el.clientHeight}))
   const expectedScrollTop=beforeLoadMetrics.scrollTop+(afterLoadMetrics.scrollHeight-beforeLoadMetrics.scrollHeight)
   assert.ok(afterLoadMetrics.scrollHeight>beforeLoadMetrics.scrollHeight,`Pagination must increase scrollHeight at ${width}px`)
   assert.ok(Math.abs(afterLoadMetrics.scrollTop-expectedScrollTop)<=20,`Pagination anchor must remain stable at ${width}px: expected=${expectedScrollTop}, got=${JSON.stringify(afterLoadMetrics)}`)
   assert.ok(afterLoadMetrics.distance>200,`Pagination must not yank the viewport to bottom at ${width}px: ${JSON.stringify(afterLoadMetrics)}`)
   await page.goto(new URL('/inbox/c-agent?scroll-switch-fixture=1',origin).href,{waitUntil:'domcontentloaded'})
   const modeSwitch=page.getByRole('switch',{name:/Aktifkan Mode Terminal|Enable Terminal mode/})
   await modeSwitch.waitFor({state:'visible',timeout:setupTimeoutMs})
   const modeList=page.locator('.inbox-message-list')
   await modeList.waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.waitForFunction(()=>{
    const list=document.querySelector('.inbox-message-list')
    return Boolean(list&&list.scrollHeight>list.clientHeight+100)
   },undefined,{timeout:setupTimeoutMs})
   await modeList.evaluate(el=>{el.scrollTop=0;el.dispatchEvent(new Event('scroll'))})
   await page.waitForFunction(()=>document.querySelector('.inbox-message-list')?.scrollTop===0)
   await modeSwitch.click()
   const terminalSwitch=page.getByRole('switch',{name:/Mode Terminal aktif, ganti ke chat|Terminal mode on, switch to chat/})
   await terminalSwitch.waitFor({state:'visible',timeout:setupTimeoutMs})
   await page.locator('.xterm-screen').first().waitFor({state:'visible',timeout:setupTimeoutMs})
   await terminalSwitch.click()
   await modeSwitch.waitFor({state:'visible',timeout:setupTimeoutMs})
   await modeList.waitFor({state:'visible',timeout:setupTimeoutMs})
   const toggleBottomMetrics=await modeList.evaluate(el=>({scrollTop:el.scrollTop,scrollHeight:el.scrollHeight,clientHeight:el.clientHeight,distance:el.scrollHeight-el.scrollTop-el.clientHeight}))
   assert.ok(toggleBottomMetrics.distance<=20,`Switching Terminal to Chat must return to the latest message at ${width}px: ${JSON.stringify(toggleBottomMetrics)}`)
   const latestMessage=modeList.locator('[data-message-id]').last()
   const latestBox=await latestMessage.boundingBox(),modeListBox=await modeList.boundingBox()
   assert.ok(latestBox&&modeListBox&&latestBox.y+latestBox.height<=modeListBox.y+modeListBox.height+20,`Latest message must be visible after Terminal to Chat at ${width}px`)
   assert.equal(await modeSwitch.getAttribute('aria-checked'),'false',`Chat mode switch must be visible and active at ${width}px`)
   if(shouldCapture(path.join(output,`inbox-terminal-to-chat-bottom-${width}.png`)))await page.screenshot({path:path.join(output,`inbox-terminal-to-chat-bottom-${width}.png`)})
   checks.push({width,inbox_autoscroll_room_switch:true,async_content_bottom:true,manual_scroll_preserved:true,pagination_anchor_preserved:true,terminal_to_chat_scroll_bottom:true,terminal_chat_toggle_visible:true})
   await context.close()
   await browser.close()
   browser=null
   continue
  }
  if(schedulesOnly||shouldCapture(path.join(output,`schedules-${width}.png`))){
   resetScheduledTasksFixture()
   await page.goto(new URL('/fixture-schedules',origin).href,{waitUntil:'domcontentloaded'})
   await page.getByText('Ringkasan mingguan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Periksa Inbox dukungan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Laporan bulanan',{exact:true}).waitFor({state:'visible'})
   const searchbox=page.getByRole('searchbox',{name:'Cari jadwal...'})
   await searchbox.waitFor({state:'visible'})
   for(const label of ['Berhasil','Gagal','Dijeda'])await page.locator(`[data-status-dot][title="${label}"]`).waitFor({state:'visible'})
   assert.equal(await page.getByText(/Jalan berikutnya:.*mnt/).count(),2,'Only active routines show a next run')
   await page.screenshot({path:path.join(output,`schedules-${width}.png`)})

   // Duplicate flow: expand active source routine, click Duplikat, verify disabled copy with clear label
   await page.getByText('Ringkasan mingguan',{exact:true}).click()
   await page.getByRole('button',{name:'Duplikat'}).click()
   await page.getByText('Ringkasan mingguan (Salinan)',{exact:true}).waitFor({state:'visible'})
   assert.ok(lastDuplicatePayload,'Duplicate must POST to /api/system/scheduler/tasks')
   assert.equal(lastDuplicatePayload.enabled,false,'Duplicate must be created disabled by default')
   assert.equal(lastDuplicatePayload.prompt,'Rangkum pekerjaan tim.','Duplicate must copy prompt')
   assert.equal(lastDuplicatePayload.project_id,'proj-cuan','Duplicate must copy project_id')
   assert.equal(lastDuplicatePayload.time_of_day,'09:00','Duplicate must copy time_of_day')
   assert.equal(lastDuplicatePayload.timezone,'Asia/Jakarta','Duplicate must copy timezone')
   assert.equal(await page.getByText(/Jalan berikutnya:.*mnt/).count(),2,'Duplicated paused routine must not add a next run')
   const dupOverflow=await page.evaluate(()=>document.documentElement.scrollWidth>document.documentElement.clientWidth+1)
   assert.equal(dupOverflow,false,`Schedules view must not overflow horizontally at ${width}px`)
   if(schedulesOnly||shouldCapture(path.join(output,`schedules-duplicated-${width}.png`))){
    await page.screenshot({path:path.join(output,`schedules-duplicated-${width}.png`)})
   }

   // Case-insensitive search filter
   await searchbox.fill('inbox')
   await page.getByText('Periksa Inbox dukungan',{exact:true}).waitFor({state:'visible'})
   assert.equal(await page.getByText('Ringkasan mingguan',{exact:true}).count(),0,'Search must filter non-matching rows')

   // Empty state + clear search button
   await searchbox.fill('tidak-ada-jadwal-xyz')
   await page.getByText('Tidak ada jadwal yang cocok dengan pencarian Anda.',{exact:true}).waitFor({state:'visible'})
   const clearBtn=page.getByRole('button',{name:'Hapus pencarian'}).last()
   await clearBtn.waitFor({state:'visible'})
   if(schedulesOnly||shouldCapture(path.join(output,`schedules-search-empty-${width}.png`))){
    await page.screenshot({path:path.join(output,`schedules-search-empty-${width}.png`)})
   }
   await clearBtn.click()
   await page.getByText('Ringkasan mingguan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Periksa Inbox dukungan',{exact:true}).waitFor({state:'visible'})
   await page.getByText('Ringkasan mingguan (Salinan)',{exact:true}).waitFor({state:'visible'})
   assert.equal(await searchbox.inputValue(),'','Clear search must reset query')

   checks.push({width,schedules_status_and_countdown:true,schedules_duplicate_disabled:true,schedules_search_and_clear:true})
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
      await assertAgentAvatarsUseBot(inboxList, 'Mobile Inbox active list')
      const tabBar=inboxList.locator('[data-list-tabs]')
      const tabs=tabBar.locator('button[role="tab"]')
      assert.deepEqual(await tabs.allInnerTexts(),['Aktif','Selesai'],'Inbox main tabs must be Aktif and Selesai')
      assert.equal(await tabs.nth(0).getAttribute('aria-selected'),'true','Aktif must be the default selected tab')
      assert.ok(await tabBar.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Two workflow tabs must fit without horizontal scrolling at 390px')
      await page.screenshot({path:path.join(output,'inbox-mobile-tabbar-clean-390.png')})
      for(const tab of await tabs.all()){
        assert.ok((await tab.boundingBox()).height>=44,'Workflow tab must keep a 44px touch target')
        assert.ok(await tab.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Workflow tab label must not be clipped at 390px')
      }
      // Aktif is the default: idle chats, approval waits, stopped work, queued, running, review and release all appear together.
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Biar kami aktifkan")').count()>=1,'Aktif must contain the idle customer chat')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Belum bisa dilanjutkan karena akses repositori")').count()>=1,'Aktif must show the specific blocker in the preview row')
      assert.ok((await inboxList.locator('[data-testid="conversation-item"]:has-text("Perbaiki Login Tertahan") p[title]').getAttribute('title'))?.includes('akses repositori belum tersedia'),'Stopped work preview must retain its full reason for inspection')
      const emptyBlockedRow=inboxList.locator('[data-testid="conversation-item"]').filter({hasText:'Pekerjaan Tertahan Tanpa Pesan'})
      await emptyBlockedRow.waitFor({state:'visible'})
      const emptyBlockedPreview=(await emptyBlockedRow.locator('p').last().innerText()).trim()
      assert.ok(emptyBlockedPreview.includes('Pekerjaan tertahan'),`Failed room with empty-message sentinel must render "Pekerjaan tertahan", got ${JSON.stringify(emptyBlockedPreview)}`)
      assert.ok(!/no messages yet/i.test(emptyBlockedPreview),`Failed room must not render "No messages yet.", got ${JSON.stringify(emptyBlockedPreview)}`)
      assert.equal(await emptyBlockedRow.locator('p').last().getAttribute('title'),null,'Failed room with empty-message sentinel must not leak placeholder text in title tooltip')
      const populatedTaskRoom=inboxList.locator('[data-testid="conversation-item"]').filter({hasText:'Task Test Conversation'})
      await populatedTaskRoom.waitFor({state:'visible'})
      assert.equal(await populatedTaskRoom.getByTestId('task-session-actor-badge').textContent(),'@cuan')
      assert.equal(await inboxList.locator('[data-testid="task-session-actor-badge"]:has-text("@qa")').count(),0,'Mobile list must not display legacy @qa actor badge')
      await inboxList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({state:'visible'})
      assert.ok(await inboxList.locator('[data-avatar="true"]:has-text("WP")').count()>=1,'Aktif must contain the running conversation')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Sedang dikerjakan")').count()>=1,'Aktif must show "Sedang dikerjakan" for active running task')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Memeriksa hasil")').count()>=1,'Aktif must show "Memeriksa hasil" for active substage matching task card')
      assert.ok(await inboxList.locator('[data-testid="conversation-item"]:has-text("Siap ditinjau")').count()>=1,'Aktif must show "Siap ditinjau" for review task')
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
      assert.equal(await mobileReviewItem.locator('[data-testid="workflow-status-indicator"] svg.lucide-circle-alert, [data-testid="workflow-status-indicator"] svg.lucide-alert-circle').count(),0,'Review-only item with a failed historical attempt must not show a red attention icon')
      await page.waitForTimeout(300)
      await page.screenshot({path:path.join(output,'inbox-active-390.png')})
      // Open a conversation from Aktif and return; Aktif stays selected.
      await mobileReviewItem.click()
      await page.waitForURL(u => u.pathname.startsWith('/inbox/c-review'))
      const mobileBackBtn = page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
      await mobileBackBtn.waitFor({state:'visible'})
      await mobileBackBtn.click()
      await page.waitForURL(u => u.pathname === '/inbox')
      await page.locator('.inbox-list:visible button[role="tab"]:nth-child(1)[aria-selected="true"]').first().waitFor({state:'visible'})
      assert.equal(await tabs.nth(0).getAttribute('aria-selected'),'true','Returning to contacts on mobile must keep Aktif selected')
      // Done: finished work and resolved history.
      await tabs.nth(1).click()
      await page.waitForURL(u => u.searchParams.get('tab') === 'done')
      await page.waitForFunction(() => document.querySelector('.inbox-list [data-list-tabs] button[role="tab"]:nth-child(2)')?.getAttribute('aria-selected') === 'true')
      assert.equal(await tabs.nth(1).getAttribute('aria-selected'),'true','Selesai must be selected after clicking it')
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
      await tabs.nth(1).click()
      await page.waitForURL(u => u.searchParams.get('tab') === 'done')
      await page.waitForFunction(() => document.querySelector('.inbox-list [data-list-tabs] button[role="tab"]:nth-child(2)')?.getAttribute('aria-selected') === 'true')
      assert.equal(await tabs.nth(1).getAttribute('aria-selected'),'true','Selesai must stay selected after a manual resolve')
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
    await assertAgentAvatarsUseBot(desktopList, 'Desktop Inbox active list')
    const desktopTabs = desktopList.locator('[data-list-tabs] button[role="tab"]')
    assert.deepEqual(await desktopTabs.allInnerTexts(),['Aktif','Selesai'],'Desktop Inbox tabs must be Aktif and Selesai')
    assert.ok(await desktopList.locator('[data-list-tabs]').evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Two workflow tabs must fit on desktop without horizontal scrolling')
    for(const tab of await desktopTabs.all()){
      assert.ok(await tab.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Workflow tab label must not be clipped on desktop')
    }
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("FP")').count()>=1,'Desktop Aktif must display FP monogram')
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("AZ")').count()>=1,'Desktop Aktif must display AZ monogram')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Biar kami aktifkan")').count()>=1,'Desktop Aktif must fall back to last_message for idle contact')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Kontras Ikon Hover Navbar")').count()>=1,'Desktop Aktif must show reopened completed conversation with post-completion feedback')
    const desktopEmptyBlockedRow=desktopList.locator('[data-testid="conversation-item"]').filter({hasText:'Pekerjaan Tertahan Tanpa Pesan'})
    await desktopEmptyBlockedRow.waitFor({state:'visible'})
    const desktopEmptyBlockedPreview=(await desktopEmptyBlockedRow.locator('p').last().innerText()).trim()
    assert.ok(desktopEmptyBlockedPreview.includes('Pekerjaan tertahan'),`Desktop failed room with empty-message sentinel must render "Pekerjaan tertahan", got ${JSON.stringify(desktopEmptyBlockedPreview)}`)
    assert.ok(!/no messages yet/i.test(desktopEmptyBlockedPreview),`Desktop failed room must not render "No messages yet.", got ${JSON.stringify(desktopEmptyBlockedPreview)}`)
    assert.equal(await desktopEmptyBlockedRow.locator('p').last().getAttribute('title'),null,'Desktop failed room with empty-message sentinel must not leak placeholder text in title tooltip')
    const populatedTaskRoom=desktopList.locator('[data-testid="conversation-item"]').filter({hasText:'Task Test Conversation'})
    await populatedTaskRoom.waitFor({state:'visible'})
    assert.equal(await populatedTaskRoom.getByTestId('task-session-actor-badge').textContent(),'@cuan')
    assert.equal(await desktopList.locator('[data-testid="task-session-actor-badge"]:has-text("@qa")').count(),0,'Desktop sidebar must not display legacy @qa actor badge')
    await desktopList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({state:'visible'})
    assert.ok(await desktopList.locator('[data-avatar="true"]:has-text("WP")').count()>=1,'Desktop Aktif must display WP monogram')
    assert.ok(await desktopList.locator('[data-testid="conversation-item"]:has-text("Sedang dikerjakan")').count()>=1,'Desktop Aktif must show "Sedang dikerjakan" for active running task')
    const desktopQueuedItem = desktopList.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first()
    assert.ok(await desktopQueuedItem.locator('[data-testid="workflow-status-indicator"] svg.lucide-clock3').count() >= 1, 'Desktop queued item must show neutral clock icon')
    assert.equal(await desktopQueuedItem.locator('circle[stroke-dasharray="2.5 1.5"]').count(), 0, 'Desktop queued item must not show dashed amber ring')
    await page.waitForTimeout(300)
    await page.screenshot({path:path.join(output,`inbox-active-${width}.png`)})
    await desktopTabs.nth(1).click()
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
    // other query params, supports back/forward, persists across reload, maps
    // legacy ?tab=working safely to Aktif, and falls back on invalid tab.
    if (width === 1440) {
      const urlPage = await context.newPage()
      try {
        await urlPage.goto(new URL('/inbox?message=msg-1', origin).href)
        const list = urlPage.locator('.conversation-sidebar .inbox-list')
        const urlTabs = list.locator('[data-list-tabs] button[role="tab"]')
        await urlTabs.first().waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Default /inbox must select Aktif')
        await urlTabs.nth(1).click()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'done')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'done', 'Clicking Selesai must set ?tab=done')
        assert.equal(new URL(urlPage.url()).searchParams.get('message'), 'msg-1', 'Switching to Selesai must preserve other query params')
        await urlPage.goBack()
        await urlPage.waitForURL(u => !u.searchParams.has('tab'))
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Browser back must select Aktif tab')
        await urlPage.goForward()
        await urlPage.waitForURL(u => u.searchParams.get('tab') === 'done')
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.get('tab'), 'done', 'Browser forward must return to ?tab=done')
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Browser forward must select Selesai tab')
        await urlTabs.nth(0).click()
        await urlPage.waitForURL(u => !u.searchParams.has('tab'))
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(new URL(urlPage.url()).searchParams.has('tab'), false, 'Clicking Aktif must clear ?tab= back to default')
        assert.equal(new URL(urlPage.url()).searchParams.get('message'), 'msg-1', 'Clearing ?tab= must preserve other query params')
        await urlPage.goto(new URL('/inbox?tab=working', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Legacy /inbox?tab=working must map safely to Aktif')
        await list.locator('[data-testid="conversation-item"]:has-text("Menunggu antrean")').first().waitFor({ state: 'visible' })
        await urlPage.goto(new URL('/inbox?tab=done', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(2)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(1).getAttribute('aria-selected'), 'true', 'Reloading /inbox?tab=done must keep Selesai selected')
        await list.locator('[data-testid="conversation-item"]:has-text("Hasil Pemeriksaan Terbaru")').first().waitFor({ state: 'visible' })
        await urlPage.goto(new URL('/inbox/work-fixture?tab=working', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Legacy /inbox/:roomId?tab=working must map safely to Aktif')
        await urlPage.goto(new URL('/inbox?tab=unknown', origin).href)
        await list.locator('[data-list-tabs] button[role="tab"]:nth-child(1)[aria-selected="true"]').waitFor({ state: 'visible' })
        assert.equal(await urlTabs.nth(0).getAttribute('aria-selected'), 'true', 'Invalid ?tab= must safely fall back to Aktif')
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
  if (width >= 768) {
    const headerBox = await page.locator('.wa-chat-header, .calm-chat-header').first().boundingBox()
    assert.ok(headerBox && toastBox.y >= headerBox.y + headerBox.height, `Desktop system toast must not overlap chat header (toast y=${toastBox?.y}, header bottom=${headerBox ? headerBox.y + headerBox.height : 'missing'})`)
    const composerBox = await page.locator('[data-inbox-composer]').first().boundingBox()
    assert.ok(composerBox && toastBox.y + toastBox.height <= composerBox.y, `Desktop system toast must clear chat composer (toast bottom=${toastBox ? toastBox.y + toastBox.height : 'missing'}, composer top=${composerBox?.y})`)
  }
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
  assert.equal(await reviewCard.locator('svg.lucide-circle-alert, svg.lucide-alert-circle').count(), 0, 'Task in review with a failed historical attempt must not display a red attention icon')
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
  const cssColorAlpha = (value) => {
    const normalized = String(value || '').trim().toLowerCase()
    if (!normalized || normalized === 'transparent') return 0
    const slashMatch = normalized.match(/\/\s*([\d.]+)(%?)\s*\)$/)
    if (slashMatch) {
      const raw = Number(slashMatch[1])
      return slashMatch[2] === '%' ? raw / 100 : raw
    }
    const rgbaMatch = normalized.match(/^rgba?\([^,]+,[^,]+,[^,]+,\s*([\d.]+)\s*\)$/)
    if (rgbaMatch) return Number(rgbaMatch[1])
    return 1
  }
  for(const button of await choices.getByRole('button').all()) {
   assert.ok((await button.boundingBox()).height>=44)
   const style=await button.evaluate(el=>({
     testId:el.getAttribute('data-testid'),
     radius:getComputedStyle(el).borderRadius,
     background:getComputedStyle(el).backgroundColor,
   }))
   assert.equal(style.radius,'0px')
   // Enforce PromptChoiceChips surface contract: "Others" stays transparent,
   // while primary (bg-primary/12) and secondary (bg-muted/10) stay subtly translucent
   // (reject opaque or heavy-alpha pills such as #ffffff or rgba(..., 0.9)).
   const alpha = cssColorAlpha(style.background)
   const maxAlpha = style.testId === 'prompt-choice-other' ? 0 : 0.25
   assert.ok(
     Number.isFinite(alpha) && alpha >= 0 && alpha <= maxAlpha,
     `Choice button background too opaque: ${JSON.stringify({ ...style, alpha, maxAlpha })}`,
   )
  }
  await page.screenshot({ path: path.join(output, `inbox-prompt-choices-${width}.png`) })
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
  // Verify completed task terminal: stays open and unblurred by default; summary modal is opt-in via Ringkasan
  sessionStatus='succeeded'
  workTaskOverride={
    ...baseTask,
    status:'done',
    summary:'Perubahan berhasil diterapkan dan semua pengujian terkait lulus bersih.',
    completed_at:now,
    latest_attempt:{...attempt,status:'succeeded',finished_at:now},
  }
  const completionModal=panel.getByTestId('terminal-completion-modal')
  await panel.getByTestId('terminal-reopen-summary').waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await panel.locator('[data-terminal-blurred="true"]').count(),0,`Completed terminal output must stay unblurred by default (${width}px)`)
  assert.equal(await panel.getByText('Menyambungkan ulang',{exact:false}).count(),0,`Reconnect banner must stay hidden in log view (${width}px)`)
  assert.equal(await panel.getByPlaceholder('Ketik perintah atau input...').count(),0,`Terminal composer must stay hidden in log view (${width}px)`)
  await page.waitForTimeout(250)
  assert.equal(await panel.locator('header [data-terminal-status-badge]').count(),1,`Terminal header must show stopped/completed status badge (${width}px)`)
  await page.screenshot({path:path.join(output,`terminal-completed-logs-${width}.png`)})
  await panel.getByTestId('terminal-reopen-summary').click()
  await completionModal.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.equal(await panel.locator('[data-terminal-blurred="true"]').count(),1,`Terminal output must blur when summary modal is opened (${width}px)`)
  assert.ok((await panel.getByTestId('terminal-completion-summary').textContent())?.includes('Perubahan berhasil diterapkan'),`Completion modal must show clean summary (${width}px)`)
  await page.screenshot({path:path.join(output,`terminal-completed-${width}.png`)})
  await panel.getByTestId('terminal-completion-view-logs').click()
  await completionModal.waitFor({state:'detached',timeout:setupTimeoutMs})
  assert.equal(await panel.locator('[data-terminal-blurred="true"]').count(),0,`Terminal output must unblur when viewing logs (${width}px)`)
  await panel.getByTestId('terminal-reopen-summary').click()
  await completionModal.waitFor({state:'visible',timeout:setupTimeoutMs})
  await panel.getByTestId('terminal-completion-back').click()
  await panel.waitFor({state:'detached',timeout:setupTimeoutMs})
  }
  if (wantsArea('session')) {
    const sessionState = {
      get workTaskOverride() { return workTaskOverride }, set workTaskOverride(v) { workTaskOverride = v },
      get sessionStatus() { return sessionStatus }, set sessionStatus(v) { sessionStatus = v },
      get sessionLoading() { return sessionLoading }, set sessionLoading(v) { sessionLoading = v },
      get terminalReadOnly() { return terminalReadOnly }, set terminalReadOnly(v) { terminalReadOnly = v },
      get terminalTakeovers() { return terminalTakeovers },
      get terminalHandshakeMode() { return terminalHandshakeMode }, set terminalHandshakeMode(v) { terminalHandshakeMode = v },
      get terminalHandshakeDelayMs() { return terminalHandshakeDelayMs }, set terminalHandshakeDelayMs(v) { terminalHandshakeDelayMs = v },
      get pendingTerminalHandshake() { return pendingTerminalHandshake }, set pendingTerminalHandshake(v) { pendingTerminalHandshake = v },
      get releaseSession() { return releaseSession }, set releaseSession(v) { releaseSession = v },
      get activeTerminalSessionsFixture() { return activeTerminalSessionsFixture }, set activeTerminalSessionsFixture(v) { activeTerminalSessionsFixture = v },
      get interruptedTerminalLive() { return interruptedTerminalLive }, set interruptedTerminalLive(v) { interruptedTerminalLive = v },
      get interruptedTerminalSocket() { return interruptedTerminalSocket },
      get interruptedTerminalDials() { return interruptedTerminalDials },
      get taskRefreshStateRequests() { return taskRefreshStateRequests },
      get taskDetailRequests() { return taskDetailRequests },
      get receivedTerminalInputs() { return receivedTerminalInputs },
      get receivedTerminalGrids() { return receivedTerminalGrids },
      get receivedTerminalResizes() { return receivedTerminalResizes },
    }
    await runSessionChecks({ page, output, origin, width, setupTimeoutMs, errors, baseTask, interruptedTerminalId, restartError, terminalSurfaces, verifyProjectTerminalFirstOpen, state: sessionState })
  }
  // Verify StudioView canvas and auto-expand at /studio
  if(wantsArea('studio')){
    await runStudioChecks({
      page,
      output,
      origin,
      width,
      getLastStudioGoalPayload: () => lastStudioGoalPayload,
      resetLastStudioGoalPayload: () => { lastStudioGoalPayload = null },
    })
  }

  const settingsNav = page.locator('nav[aria-label="Navigasi pengaturan"], nav[aria-label="Settings navigation"]')
  const settingsSignOut = settingsNav.getByTestId('settings-sign-out')
  // Verify Settings page: Workspace & System at top, Personal Account & Sign out at bottom, General active on desktop
  if (wantsArea('settings') || wantsArea('account')) {
    const settingsState = {
      get settingsRole() { return settingsRole }, set settingsRole(v) { settingsRole = v },
      get instaboxConfigured() { return instaboxConfigured }, set instaboxConfigured(v) { instaboxConfigured = v },
      get instaboxBusy() { return instaboxBusy }, set instaboxBusy(v) { instaboxBusy = v },
      get instaboxActions() { return instaboxActions },
      get assistantName() { return assistantName }, set assistantName(v) { assistantName = v },
      get lastRemoteMCPPayload() { return lastRemoteMCPPayload },
      get connectedContextApp() { return connectedContextApp }, set connectedContextApp(v) { connectedContextApp = v },
      get lastRemoteMCPOAuthPayload() { return lastRemoteMCPOAuthPayload },
      get lastSkillInstallPayload() { return lastSkillInstallPayload }, set lastSkillInstallPayload(v) { lastSkillInstallPayload = v },
      get lastGoogleOAuthConfigPayload() { return lastGoogleOAuthConfigPayload },
      get patFixtureTokens() { return patFixtureTokens }, set patFixtureTokens(v) { patFixtureTokens = v },
    }
    await runSettingsAndAccountChecks({ page, output, origin, width, checks, shouldCapture, setupTimeoutMs, wantsArea, settingsNav, settingsSignOut, agents, state: settingsState })
  }
  // Verify circular TypingDots & bubble-contained InboxActivity (light & dark mode)
  if (wantsArea('inbox') && !inboxTerminalOnly) {
    const activityState = { get menuMetrics() { return menuMetrics }, set menuMetrics(v) { menuMetrics = v } }
    await runInboxActivityChecks({ page, output, origin, width, now, setupTimeoutMs, shouldCapture, verifyResolutionApproval, fixtureCannedResponses, handleApiRoute, browser, context, state: activityState })
  }

  if(wantsArea('inbox','session')){
    await runTaskSessionActorChecks({ page, output, origin, width, setupTimeoutMs })
  }

  // Project identity: a room bound to a project names that project on the second
  // line, before the status/preview. Unbound rooms keep their existing second line.
  // Runs last so its navigation cannot consume the one-shot system-update toast.
  if(wantsArea('inbox')){
  await page.goto(new URL('/inbox/work-fixture',origin).href,{waitUntil:'domcontentloaded'})
  await page.evaluate(dark=>document.documentElement.classList.toggle('dark',dark),width===1920)
  {
    if(width<1200){
      const back=page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
      if(await back.count()>0&&await back.isVisible()){await back.click();await page.waitForTimeout(200)}
    }
    // The project-bound room runs a task and now stays in the default Aktif tab.
    const projectList=page.locator('.inbox-list:visible').first()
    await projectList.waitFor({state:'visible'})
    await projectList.locator('[data-list-tabs] button[role="tab"]').filter({hasText:'Aktif'}).first().click()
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
    await assertAgentAvatarsUseBot(page.locator('.wa-chat-header'), `Agent chat header ${width}px`)
    const nameBox=await headerName.boundingBox(),projectBox=await boundHeader.boundingBox()
    assert.ok(projectBox && nameBox && projectBox.y>=nameBox.y+nameBox.height-2,'Project sub-text must sit below the assistant name')
    assert.ok(projectBox.x>=nameBox.x-1 && projectBox.x+projectBox.width<=width+1,'Project sub-text must stay within the header')
    await page.screenshot({path:path.join(output,`chat-room-project-header-${width}.png`)})

    await page.goto(new URL('/inbox/c-qa-isolated',origin).href,{waitUntil:'domcontentloaded'})
    await page.locator('.wa-chat-header h2').first().waitFor({state:'visible'})
    await assertAgentAvatarsUseBot(page.locator('.wa-chat-header'), `Agent chat header without a configured avatar ${width}px`)

    await page.goto(new URL('/inbox/c-review',origin).href,{waitUntil:'domcontentloaded'})
    await page.locator('.wa-chat-header h2').first().waitFor({state:'visible'})
    assert.equal(await page.locator('[data-testid="chat-room-project-name"]').count(),0,'Unbound Chat Room header must not render a project sub-text')
    await page.screenshot({path:path.join(output,`chat-room-unbound-header-${width}.png`)})

    await page.goto(new URL('/inbox/c-long-scroll',origin).href,{waitUntil:'domcontentloaded'})
    // Long room (57 messages) with delayed async image, collapsible text, and approved card:
    // direct opening must land at the latest message without a stale badge.
    const longList=page.locator('.inbox-message-list')
    await longList.waitFor({state:'visible',timeout:setupTimeoutMs})
    await longList.getByText('Pesan terakhir #57 — viewport harus mendarat di sini.').waitFor({state:'attached',timeout:setupTimeoutMs})
    await page.waitForFunction(()=>{
      const img=document.querySelector('.inbox-message-list img[alt="s70-desktop-inbox-mail.png"]')
      return Boolean(img && img.complete && img.naturalHeight>0)
    },undefined,{timeout:setupTimeoutMs})
    // Explicitly assert collapsible "Baca selengkapnya" and approved card rendered in the long thread.
    const readMoreBtn=longList.locator('button:has-text("Baca selengkapnya"), button:has-text("Read more")').first()
    await readMoreBtn.waitFor({state:'attached',timeout:setupTimeoutMs})
    assert.ok(await readMoreBtn.count()>=1,`Long message collapsible "Baca selengkapnya" button must be rendered at ${width}px`)
    const approvalCard=longList.getByText('Posting Daily Ship Log Cuan ke dev-null.sh').first()
    await approvalCard.waitFor({state:'attached',timeout:setupTimeoutMs})
    await longList.getByText(/Disetujui|Approved/).first().waitFor({state:'attached',timeout:setupTimeoutMs})
    await page.waitForTimeout(150)
    const bottomMetrics=await longList.evaluate(el=>({
      scrollTop:el.scrollTop,
      scrollHeight:el.scrollHeight,
      clientHeight:el.clientHeight,
      distance:el.scrollHeight-el.scrollTop-el.clientHeight,
    }))
    assert.ok(bottomMetrics.distance<=20,`Long room with async image and approval card must land at bottom on open at ${width}px, got ${JSON.stringify(bottomMetrics)}`)
    const lastMessageBox=await longList.locator('[data-message-id="long-last-57"]').boundingBox()
    const listBox=await longList.boundingBox()
    assert.ok(lastMessageBox&&listBox&&lastMessageBox.y>=listBox.y-1&&lastMessageBox.y+lastMessageBox.height<=listBox.y+listBox.height+20,`Message #57 must be visible at the bottom on open at ${width}px: message=${JSON.stringify(lastMessageBox)}, list=${JSON.stringify(listBox)}`)
    const scrollBtnWrapper=page.locator('[data-testid="scroll-to-bottom-button"]').locator('..').locator('..')
    assert.equal(await scrollBtnWrapper.getAttribute('aria-hidden'),'true',`Scroll-to-bottom button must be hidden at bottom on open at ${width}px`)
    assert.equal(await page.locator('[data-testid="scroll-to-bottom-badge"]').count(),0,`No stale scroll-to-bottom unread badge on open at ${width}px`)
    await page.screenshot({path:path.join(output,`inbox-autoscroll-bottom-${width}.png`)})

    // User scrolling up manually must be respected (not yanked back down).
    await longList.evaluate(el=>{
      el.scrollTop=400
      el.dispatchEvent(new Event('scroll'))
    })
    await page.waitForTimeout(250)
    const afterUpScroll=await longList.evaluate(el=>({
      scrollTop:el.scrollTop,
      distance:el.scrollHeight-el.scrollTop-el.clientHeight,
    }))
    assert.ok(Math.abs(afterUpScroll.scrollTop-400)<=20,`Manual scroll up must be respected at ${width}px, got ${JSON.stringify(afterUpScroll)}`)
    assert.equal(await scrollBtnWrapper.getAttribute('aria-hidden'),'false',`Scroll-to-bottom button must appear after scrolling up at ${width}px`)
    await page.screenshot({path:path.join(output,`inbox-autoscroll-scrolled-up-${width}.png`)})

    // Pagination (load older messages) must preserve scroll anchor and not jump to bottom.
    await longList.evaluate(el=>{
      el.scrollTop=0
      el.dispatchEvent(new Event('scroll'))
    })
    const loadOlderBtn=longList.getByRole('button',{name:/Muat pesan sebelumnya|Load older messages/}).first()
    await loadOlderBtn.waitFor({state:'visible',timeout:setupTimeoutMs})
    const beforeLoadMetrics=await longList.evaluate(el=>({
      scrollTop:el.scrollTop,
      scrollHeight:el.scrollHeight,
    }))
    await loadOlderBtn.click()
    await longList.getByText('Pesan arsip lama #1 yang dimuat lewat pagination.').waitFor({state:'attached',timeout:setupTimeoutMs})
    await page.waitForTimeout(200)
    const afterLoadMetrics=await longList.evaluate(el=>({
      scrollTop:el.scrollTop,
      scrollHeight:el.scrollHeight,
      distance:el.scrollHeight-el.scrollTop-el.clientHeight,
    }))
    const expectedScrollTop=beforeLoadMetrics.scrollTop+(afterLoadMetrics.scrollHeight-beforeLoadMetrics.scrollHeight)
    assert.ok(afterLoadMetrics.scrollHeight>beforeLoadMetrics.scrollHeight,`Loading older messages must increase scrollHeight at ${width}px, before=${JSON.stringify(beforeLoadMetrics)}, after=${JSON.stringify(afterLoadMetrics)}`)
    assert.ok(Math.abs(afterLoadMetrics.scrollTop-expectedScrollTop)<=20,`Scroll anchor must be preserved after loading older messages at ${width}px, expected=${expectedScrollTop}, got=${JSON.stringify(afterLoadMetrics)}`)
    assert.ok(afterLoadMetrics.distance>200,`Loading older messages must not yank viewport to bottom at ${width}px, got=${JSON.stringify(afterLoadMetrics)}`)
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

    await runInboxTerminalChecks({
      page,
      output,
      origin,
      width,
      setupTimeoutMs,
      inboxList,
      searchToggleBtn,
      baseTask,
      room,
      setActiveTerminalSessions: (next) => { activeTerminalSessionsFixture = next },
    })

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
  if (wantsArea('media')) {
    await runMediaChecks({ page, output, origin, width, setupTimeoutMs, shouldCapture })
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
  const consoleErrorStatuses=consoleErrors.map(text=>text.match(/status of (\d{3})/)?.[1]).filter(Boolean).map(Number).sort((a,b)=>a-b)
  const expectedErrorStatuses=expectedHttpErrors.map(response=>response.status).sort((a,b)=>a-b)
  assert.ok(expectedHttpErrors.every(response=>response.status===response.expected_status),'Expected negative fixture responses must return their declared HTTP status')
  assertExpectedErrorsObserved()
  assert.equal(consoleErrorStatuses.length,consoleErrors.length,'Every browser console error must identify an HTTP response status')
  assertExpectedHttpErrors()
  assert.deepEqual(consoleErrorStatuses,expectedErrorStatuses,'Browser console HTTP errors must match only explicitly expected negative fixture responses')
  checks.push({
   width,
   expected_fixture_http_errors:expectedHttpErrors,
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
 await fs.writeFile(path.join(output,'verification.json'),JSON.stringify({
  source:'Actual application React components; isolated API fixtures, not live task evidence',
  mode:{
   selected_areas:selectedAreaSet?[...selectedAreaSet]:'all',
   inbox_terminal_only:inboxTerminalOnly,
   inbox_tabs_only:inboxTabsOnly,
  },
  checks,
 },null,2))
 console.log(JSON.stringify(checks))
}finally{
 await browser?.close()
 // Vite waits for every pending request during close. A failed browser launch
 // can leave the warm-up request alive, so abort HTTP connections and bound
 // cleanup to keep the launch error visible instead of exiting with code 13.
 server.httpServer.closeAllConnections?.()
 let closeTimer
 try {
  await Promise.race([server.close(),new Promise(resolve=>{closeTimer=setTimeout(resolve,5000)})])
 } finally {
  clearTimeout(closeTimer)
 }
}
