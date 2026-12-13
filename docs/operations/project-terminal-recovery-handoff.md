# Handoff pemulihan Project Terminal Codex

**13 Desember 2026** · Proyek Cuan `proj_4978b0b914eaaf0d588df037977fb652` · Branch tujuan `dev`

Tujuannya supaya Owner bisa lanjut dari Project Terminal kalau pekerjaan di Inbox macet. Satu sesi Codex harus bisa mengedit proyek, menjalankan tes dan Chromium, commit dan push ke `dev` lewat MCP Cuan, lalu menunjukkan SHA yang live dari deployment otomatis. Setelah alur itu terbukti, lanjutkan pekerjaan AI Brain yang tersimpan di terminal lama.

## Status 14 Desember 2026 — sesi Codex basi tanpa Git approval sudah sembuh sendiri

Commit `9bc8e93a` ("Replace stale Codex project terminals that lack Git approvals") sudah terdeploy; prod terverifikasi live di `38489c92` dengan `healthz` healthy. Ini menutup gejala screenshot 13 Desember ("akses Git lewat Cuan diblokir oleh kebijakan persetujuan sesi" saat push ke `feature/s73-sm-reliability`).

Akar masalahnya: kapabilitas launch sesi persisten dibekukan ke dalam proses agent dan survive deploy, sehingga sesi Codex yang lahir sebelum Git MCP tools di-approve — atau yang diam-diam diturunkan karena pemeriksaan identitas commit saat launch gagal — tidak akan pernah bisa publish. Shell Git terblokir sandbox dan MCP tools tidak ter-approve, tanpa jalan pulih selain idle timeout sampai 12 jam.

Perbaikannya mencatat dari argv launch yang sebenarnya apakah Git tools ter-approve (flag di [`session.go`](../../internal/terminal/session.go) dan field `git_enabled` di meta worker [`project_worker.go`](../../internal/terminal/project_worker.go), termasuk file meta per session-key yang sebelumnya tidak pernah ditulis worker scoped). Saat attach, sesi Codex live yang launch-nya tertinggal — dan identitas owner-nya terbukti bisa diresolusi lagi — diganti lewat jalur replace yang sudah ada, sehingga relaunch membawa approval hari ini. Sesi yang sehat, non-Codex, atau tidak terbukti identitasnya tetap di-attach seperti biasa. Kegagalan identitas saat launch sekarang juga dicatat ke log, bukan lagi downgrade diam-diam.

Efek praktisnya: membuka ulang Project Terminal yang terkena akan mengganti proses agent-nya saja. File dan commit di worktree tidak disentuh, termasuk pekerjaan di `feature/s73-sm-reliability`.

Verifikasi lokal: test baru `TestProjectTerminalGitLaunchStale`/`TestProjectTerminalWantsGitLaunch` (server) dan `TestProjectTerminalGitLaunchApproved`/`TestBuildProjectWorkerMetaRecordsGitCapability`/`TestProjectSessionRecordsGitLaunchCapability` (terminal) lulus; subset `TestProjectTerminal|TestNativeCodexProjectTerminal` di server dan paket terminal lulus. Kegagalan suite penuh di mesin lokal (start-time proses di darwin, beberapa test inbox/BYOK) identik pada tree bersih sebelum commit ini dan tidak terkait perubahan ini.

Lanjutan di hari yang sama: sesi Codex yang sama terasa "loyo" untuk hal lain — MCP non-Git meminta approval yang tidak tersedia, CLI Cuan terblokir sandbox, dan fixture tes yang bind port lokal ditolak (`PermissionError` juga tereproduksi di luar prod). Penyebabnya satu kelas: approval_policy `never` mengubah default prompt Codex menjadi penolakan keras untuk semua MCP tool di luar daftar Git, dan sandbox `workspace-write` default mematikan network. Untuk sesi Owner yang terotentikasi, launch sekarang memasang `default_tools_approval_mode="approve"` untuk `cuan-inspect` dan `sandbox_workspace_write.network_access=true` (keduanya divalidasi di Codex pinned `0.177.3`; filesystem tetap `workspace-write`). Enforcement tetap di server MCP lewat token sesi dan scope proyek. Marker kedua kapabilitas itu masuk syarat `projectTerminalGitLaunchApproved`, jadi sesi yang lahir sebelum perubahan ini terdeteksi basi dan diganti saat attach berikutnya. Klaim agent bahwa repo `fural` tidak ditemukan bukan bug: `get_project("fural")` di prod memang `project_not_found` karena tidak ada project Cuan bernama itu, dan `fural-agent` hanya ada di mesin lokal Owner.

Yang tetap terbuka dari dokumen di bawah: push perubahan UI Schedules dari sesi recovery (`"Next run:"` di `web/src/locales/id.json` masih `"Jalan berikutnya:"` di HEAD) dan rekonsiliasi pekerjaan AI Brain di worktree lama.

Lanjutan 14 Desember 2026 (dini hari WIB): membuka ulang terminal dedicated "Terminal · cuan" macet di "Preparing terminal…". Attempt 50 (`att_e59045ba…`) `running` sejak 02:16 WIB tanpa output, healthz dan jalur project-wide sehat (dibuktikan `project terminal-check` resmi dari CLI build source: spawn + handshake < 1 detik). Akar masalahnya identitas sesi yang asimetris: explicit launch lewat `RunTaskAgent` menyimpan PTY di bawah task ID, sedangkan attach/status project-terminal mencari berdasarkan session key kanonik `project-term-<proj>--<taskID>`; `GetSession` hanya menyelesaikan alias satu arah (task → key), sehingga sesi yang hidup tidak terlihat oleh attach. Attach lalu men-spawn Codex kedua yang bersaing untuk task yang sama di profile/worktree yang sama, sementara PTY milik attempt tidak pernah terjangkau browser. Perbaikan `c65b1e3d`: resolusi sesi simetris lewat `resolveSessionLocked` (langsung, alias maju, alias balik, fallback project-wide) yang dipakai `GetSession`, `GetOrCreateSession`, dan `GetOrCreateProjectSession`; `RunTaskAgent` mencatat alias task → session key saat launch untuk terminal dedicated dan mencatat `LaunchGitEnabled` jujur dari argv; stale-check memakai harness sesi itu sendiri (command di run history atau provider di meta worker) sebagai ground truth, bukan hanya brain yang tercatat di routing key; cancel terminal dedicated juga menutup sesi in-process di bawah task ID. Tes baru: `TestManager_GetSessionResolvesAliasInReverse`, `TestRunTaskAgentDedicatedTerminalRegistersSessionKeyAlias`, kasus harness-ground-truth di `TestProjectTerminalGitLaunchStale`. Paket `internal/terminal` penuh lulus (skip satu tes darwin pre-existing); subset server terkait lulus selain `TestTerminalVerificationRecoversStagedFilesWithoutInventingCompletion` yang gagal identik di tree bersih.

## Yang sudah terbukti

| Pemeriksaan | Bukti |
| --- | --- |
| Sesi tetap hidup tanpa klien | Uji sebelumnya menutup koneksi selama 2 menit 32 detik dan berhasil masuk kembali ke sesi yang sama. `outer-proof-3e696c0` juga berhasil disambung ulang. |
| Git dari Codex | Sesi terisolasi sebelumnya melakukan commit dokumentasi lewat MCP dan push ke `dev`. `0b32f49455eb106cc6db7adfbe69995fd70be75f` tercatat sukses di deployment. |
| Screenshot Schedules lewat MCP | `verify_project_ui` di produksi menjalankan fixture komponen asli pada `aff7e498`. Codex membuka hasil 390 × 844 dan 1440 × 1000. |
| Sandbox recovery baru | Runtime `3e696c0cd111cfe34cbfc18efc694b3de31ec3f4` sukses di deployment. Dalam sesi `outer-proof-3e696c0`, Codex memanggil `fetch_project_branch` lewat MCP dan mendapat SHA yang sama. Shell menjalankan `node --version` dan mengembalikan `v22.23.5`. Receipt lokal `/tmp/cuan-recovery-outer-3e696c0-tools.json`. |
| Chromium langsung dari sandbox | Setelah sambung ulang ke `outer-proof-3e696c0`, riwayat `BROWSER_7213` mengonfirmasi headless Chromium membuka server Node di `127.0.0.1`, menerima HTTP 200 dan membaca isi halaman. `CUAN_AUTH_TOKEN` absen dari lingkungan proses Node. |

Implementasinya di [`recovery_sandbox.go`](../../internal/terminal/recovery_sandbox.go) dan [`recovery_network.go`](../../internal/terminal/recovery_network.go). Bubblewrap membatasi filesystem dan jaringan, sedangkan MCP memakai otorisasi untuk proyek dan worktree tersebut. Percobaan pertama `32889aea` bisa membuka Codex, tetapi tool gagal karena `codex-code-mode-host` tidak ikut di-mount. `3e696c0c` membawa helper tersebut. Pola pembanding dari Fural ada di `backend/internal/agentsession/manager.go`, `manager_admin.go`, dan `hold.go` dalam checkout Fural lokal.

## Lanjutkan uji produksi

1. Cek SHA live dengan CLI resmi. CLI di PATH mungkin lebih lama dari fitur `terminal-check`. Build binary dari `dev` jika perlu.

   ```sh
   go build -o /tmp/cuan-terminal-handoff ./cmd/server
   project_id=proj_4978b0b914eaaf0d588df037977fb652
   terminal_name=outer-proof-3e696c0
   cuan project deployments "$project_id" --limit 4 | jq '{live_sha,deployments:[.deployments[]|{short_sha,status}]}'
   /tmp/cuan-terminal-handoff project terminal-check "$project_id" --recovery "$terminal_name" --expect-output 'Ask Codex'
   ```

2. Ambil `dev` terbaru lewat MCP. Buat branch kerja dari SHA hasil fetch dengan `create_project_branch`. Uji perubahan UI kecil yang sudah disiapkan di worktree lokal `/tmp/cuan-schedule-copy-proof-32889aea`. Ubah terjemahan `Next run:` menjadi `Jadwal berikutnya:` di `web/src/locales/id.json` dan sesuaikan assertion di `web/scripts/verify-inbox-work-panel.mjs`. Lakukan edit, tes, dan pemeriksaan screenshot 390 px serta desktop dari sesi Codex recovery. Checkout lokal sudah lulus `./scripts/test.sh --fast --frontend-only` dengan 812 tes, dan fixture Schedules menghasilkan dua screenshot yang diperiksa. Screenshot lokal ada di `/tmp/cuan-schedule-copy-proof-fixtures-32889aea`. Jalankan `scripts/verify-ui.sh "${CUAN_TASK_ARTIFACTS_DIR:?}/ui"` sesuai pedoman repo. `CUAN_SCHEDULES_ONLY=1` bekerja saat menjalankan fixture langsung. Jangan gabungkan pengaturan itu dengan wrapper yang meminta screenshot Settings lain.
3. Commit hanya kedua file yang diverifikasi lewat `commit_project_files`, lalu push ke `dev` lewat `push_project_branch` dengan persetujuan Owner yang sudah diberikan. Cocokkan SHA commit dengan GitHub dan `live_sha` dari Cuan. Deploy berjalan otomatis setelah push.
4. Uji dari tombol Project Terminal di aplikasi sebelum menyatakan perbaikan tersedia bagi Owner. Mode recovery yang sudah diuji sejauh ini dibuka lewat CLI, dan tombol Project Terminal biasa belum otomatis membuka mode tersebut. Pertahankan akses ke sesi lama saat menambahkan jalur recovery di UI. Uji aksi buka, kembali, sambung ulang dan hentikan sesi melalui fixture nyata pada 390 px dan desktop.

Untuk `--prompt-stdin`, kirim prompt singkat dan sebut marker sebagai dua bagian, misalnya `BROWSER` dan `7213` digabung dengan garis bawah. Bila koneksi observasi putus, cari marker dengan `--expect-output` sebelum mengulang prompt. Langkah itu mencegah eksekusi ganda ketika Codex masih bekerja.

## Pulihkan pekerjaan AI Brain yang tersimpan

- Worktree lama masih di `feature/s73-sm-reliability` dengan HEAD `31948e02c9564d185e7e791f0ea29c72c9492a79`. Ekspor read-only terbaru menunjukkan 19 file termodifikasi dan dua file untracked, `docs/sprints/S73.md` serta `web/scripts/verify-ai-brain-settings.mjs`. Ekspor menyimpan patch tracked dan nama file untracked. Isi dua file untracked masih perlu disalin dari worktree asal tanpa mengubahnya. Artefak lokal `/tmp/cuan-s73-current-export-3e696c0.json`. Buat ulang ekspor melalui `project worktree-patch PROJECT_ID --terminal --recover` di CLI versi repo.
- Percobaan `git apply --3way` di `/tmp/cuan-s73-reconcile-32889aea` menemukan tujuh konflik di profil akun, tes penyimpanan provider, routing pool beserta tes, failover Inbox, API akun frontend, dan Agent Settings. Rekonsiliasi pada `dev` terbaru sambil menjaga routing model, multi-account, reasoning effort, dan tampilan kuota Codex yang sudah ada. Periksa fitur jeda dan lanjutkan AI Brain secara per akun. Pertahankan dokumen `docs/sprints/S73.md` yang sudah ada di `dev` sampai isi versi lama bisa dibandingkan.
- Perubahan Schedules tentang status rutin dan waktu berikutnya sudah live sejak `30756c15`. Hindari mengulang patch Schedules lama. Gunakan fixture komponen asli dan verifikasi AI Brain di kedua ukuran layar sebelum commit.

## Catatan verifikasi

- `go test ./internal/terminal ./internal/diagnostics -run 'TestRecovery|TestProjectTerminal' -count=1` lulus untuk perbaikan helper. Pengujian terarah pada `./internal/server`, `./cmd/runner`, dan `./cmd/server` juga lulus untuk jalur Project Terminal.
- `./scripts/test.sh --fast --backend-only` menemui `TestGetProcessStartTimeStableAndRejectsMissing` di macOS karena pembacaan waktu proses tersedia di Linux. Suite paket terminal, diagnostics, dan webfetch lulus saat tes khusus itu dilewati. Run server dengan filter `TestRecovery` yang lebih luas juga menemukan `TestRecoveryAgentIdentityUsesRegisteredCanonicalAlias` gagal. Hasil itu masih perlu dicatat terpisah dari verifikasi terminal.
- Belum ada push perubahan UI dari sesi sandbox baru, bukti deploy perubahan tersebut, atau hasil rekonsiliasi AI Brain di `dev` pada saat handoff ini ditulis.
