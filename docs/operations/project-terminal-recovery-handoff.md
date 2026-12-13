# Handoff pemulihan Project Terminal Codex

**13 Desember 2026** · Proyek Cuan `proj_4978b0b914eaaf0d588df037977fb652` · Branch tujuan `dev`

Tujuannya supaya Owner bisa lanjut dari Project Terminal kalau pekerjaan di Inbox macet. Satu sesi Codex harus bisa mengedit proyek, menjalankan tes dan Chromium, commit dan push ke `dev` lewat MCP Cuan, lalu menunjukkan SHA yang live dari deployment otomatis. Setelah alur itu terbukti, lanjutkan pekerjaan AI Brain yang tersimpan di terminal lama.

## Yang sudah terbukti

| Pemeriksaan | Bukti |
| --- | --- |
| Sesi tetap hidup tanpa klien | Uji sebelumnya menutup koneksi selama 2 menit 32 detik dan berhasil masuk kembali ke sesi yang sama. `outer-proof-3e696c0` juga berhasil disambung ulang. |
| Git dari Codex | Sesi terisolasi sebelumnya melakukan commit dokumentasi lewat MCP dan push ke `dev`. `0b32f49455eb106cc6db7adfbe69995fd70be75f` tercatat sukses di deployment. |
| Screenshot Schedules lewat MCP | `verify_project_ui` di produksi menjalankan fixture komponen asli pada `aff7e498`. Codex membuka hasil 390 × 844 dan 1440 × 1000. |
| Sandbox recovery baru | Runtime `3e696c0cd111cfe34cbfc18efc694b3de31ec3f4` sukses di deployment. Dalam sesi `outer-proof-3e696c0`, Codex memanggil `fetch_project_branch` lewat MCP dan mendapat SHA yang sama. Shell menjalankan `node --version` dan mengembalikan `v22.23.5`. Receipt lokal `/tmp/cuan-recovery-outer-3e696c0-tools.json`. |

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

2. Konfirmasi hasil Chromium dari sesi yang sama. Periksa receipt lokal `/tmp/cuan-recovery-outer-3e696c0-browser.json` bila tersedia. Bila belum ada hasil, periksa dulu marker `BROWSER_7213` lewat `--expect-output` sebelum mengirim ulang. Uji harus menunjukkan Chromium berhasil membuka halaman dari server Node di `127.0.0.1` dan memastikan variabel `CUAN_AUTH_TOKEN` absen dari shell tanpa mencetak nilai apa pun. `--codex-mcp` menguji probe server. Bukti MCP dari dalam sesi harus datang dari pemanggilan tool oleh Codex sendiri.
3. Ambil `dev` terbaru lewat MCP. Buat branch kerja dari SHA hasil fetch dengan `create_project_branch`. Uji perubahan UI kecil yang sudah disiapkan di worktree lokal `/tmp/cuan-schedule-copy-proof-32889aea`. Ubah terjemahan `Next run:` menjadi `Jadwal berikutnya:` di `web/src/locales/id.json` dan sesuaikan assertion di `web/scripts/verify-inbox-work-panel.mjs`. Lakukan edit, tes, dan pemeriksaan screenshot 390 px serta desktop dari sesi Codex recovery. Checkout lokal sudah lulus `./scripts/test.sh --fast --frontend-only` dengan 812 tes, dan fixture Schedules menghasilkan dua screenshot yang diperiksa. Screenshot lokal ada di `/tmp/cuan-schedule-copy-proof-fixtures-32889aea`. Jalankan `scripts/verify-ui.sh "${CUAN_TASK_ARTIFACTS_DIR:?}/ui"` sesuai pedoman repo. `CUAN_SCHEDULES_ONLY=1` bekerja saat menjalankan fixture langsung. Jangan gabungkan pengaturan itu dengan wrapper yang meminta screenshot Settings lain.
4. Commit hanya kedua file yang diverifikasi lewat `commit_project_files`, lalu push ke `dev` lewat `push_project_branch` dengan persetujuan Owner yang sudah diberikan. Cocokkan SHA commit dengan GitHub dan `live_sha` dari Cuan. Deploy berjalan otomatis setelah push.
5. Uji dari tombol Project Terminal di aplikasi sebelum menyatakan perbaikan tersedia bagi Owner. Mode recovery yang sudah diuji sejauh ini dibuka lewat CLI, dan tombol Project Terminal biasa belum otomatis membuka mode tersebut. Pertahankan akses ke sesi lama saat menambahkan jalur recovery di UI. Uji aksi buka, kembali, sambung ulang dan hentikan sesi melalui fixture nyata pada 390 px dan desktop.

Untuk `--prompt-stdin`, kirim prompt singkat dan sebut marker sebagai dua bagian, misalnya `BROWSER` dan `7213` digabung dengan garis bawah. Bila koneksi observasi putus, cari marker dengan `--expect-output` sebelum mengulang prompt. Langkah itu mencegah eksekusi ganda ketika Codex masih bekerja.

## Pulihkan pekerjaan AI Brain yang tersimpan

- Worktree lama masih di `feature/s73-sm-reliability` dengan HEAD `31948e02c9564d185e7e791f0ea29c72c9492a79`. Ekspor read-only terbaru menunjukkan 19 file termodifikasi dan dua file untracked, `docs/sprints/S73.md` serta `web/scripts/verify-ai-brain-settings.mjs`. Ekspor menyimpan patch tracked dan nama file untracked. Isi dua file untracked masih perlu disalin dari worktree asal tanpa mengubahnya. Artefak lokal `/tmp/cuan-s73-current-export-3e696c0.json`. Buat ulang ekspor melalui `project worktree-patch PROJECT_ID --terminal --recover` di CLI versi repo.
- Percobaan `git apply --3way` di `/tmp/cuan-s73-reconcile-32889aea` menemukan tujuh konflik di profil akun, tes penyimpanan provider, routing pool beserta tes, failover Inbox, API akun frontend, dan Agent Settings. Rekonsiliasi pada `dev` terbaru sambil menjaga routing model, multi-account, reasoning effort, dan tampilan kuota Codex yang sudah ada. Periksa fitur jeda dan lanjutkan AI Brain secara per akun. Pertahankan dokumen `docs/sprints/S73.md` yang sudah ada di `dev` sampai isi versi lama bisa dibandingkan.
- Perubahan Schedules tentang status rutin dan waktu berikutnya sudah live sejak `30756c15`. Hindari mengulang patch Schedules lama. Gunakan fixture komponen asli dan verifikasi AI Brain di kedua ukuran layar sebelum commit.

## Catatan verifikasi

- `go test ./internal/terminal ./internal/diagnostics -run 'TestRecovery|TestProjectTerminal' -count=1` lulus untuk perbaikan helper. Pengujian terarah pada `./internal/server`, `./cmd/runner`, dan `./cmd/server` juga lulus untuk jalur Project Terminal.
- `./scripts/test.sh --fast --backend-only` menemui `TestGetProcessStartTimeStableAndRejectsMissing` di macOS karena pembacaan waktu proses tersedia di Linux. Suite paket terminal, diagnostics, dan webfetch lulus saat tes khusus itu dilewati. Run server dengan filter `TestRecovery` yang lebih luas juga menemukan `TestRecoveryAgentIdentityUsesRegisteredCanonicalAlias` gagal. Hasil itu masih perlu dicatat terpisah dari verifikasi terminal.
- Belum ada push perubahan UI dari sesi sandbox baru, bukti deploy perubahan tersebut, atau hasil rekonsiliasi AI Brain di `dev` pada saat handoff ini ditulis.
