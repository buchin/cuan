# Isolasi Worker Agent & Build (cuan-agents.slice)

Dokumen ini menjelaskan mengapa worker agent dipisahkan dari proses API dan
bagaimana cara memverifikasi atau menghentikannya di host produksi.

## Masalah yang diselesaikan

Worker agent menjalankan proses berat: CLI agent (`agy`, `opencode`,
`command-code`), `go test`/`go build`, `npm`, dan PHP dev server. Sebelum
isolasi, semua proses itu adalah anak dari `cuan-server`, sehingga berada di
cgroup `cuan.service` yang sama dengan API.

Akibatnya, saat `MemoryHigh` cgroup tercapai, kernel menahan **semua** proses di
cgroup tersebut pada setiap page fault (`mem_cgroup_handle_over_high`). API
tetap mencatat handler `/healthz` selesai dalam puluhan mikrodetik, tetapi
goroutine-nya baru dijadwalkan beberapa detik kemudian. `/readyz` lalu
kehabisan budget 3 detik dan mengembalikan 503, walau query database hanya
1 ms.

Isolasi memindahkan seluruh pohon proses worker ke cgroup sendiri
(`cuan-agents.slice`). API tetap responsif walaupun build sedang berat, dan
seluruh pohon worker bisa dimatikan sebagai satu unit — termasuk anak yang
memanggil `setsid()`.

## Cara kerja

1. `activate-release.py` menulis/menyegarkan `/etc/systemd/system/cuan-agents.slice`
   pada setiap aktivasi rilis, jadi host lama ikut mendapatkannya. `migrate-host.py`
   memakai rumus yang sama saat migrasi host.
2. `cuan-server`/`cuan-runner` mendeteksi dukungan scope saat start:
   - Linux, `systemd-run` tersedia, dan
   - berjalan sebagai root, atau `sudo -n true` berhasil.
3. Worker (`worker-project`, `worker-task`) dijalankan melalui:

   ```text
   sudo -n systemd-run --scope --quiet --collect \
     --unit=cuan-<kind>-<id>.scope \
     --slice=cuan-agents.slice \
     --uid=<service-uid> --gid=<service-gid> \
     --setenv=HOME=... --setenv=PATH=... \
     -- <cuan-runner> <worker args...>
   ```

   `--uid`/`--gid` penting: `sudo` menaikkan privilege ke root, jadi scope harus
   menurunkan kembali ke user service. Agent tidak boleh berjalan sebagai root.
   `--setenv` meneruskan environment service (terutama `HOME` dan `PATH`) karena
   `sudo` membersihkan environment; tanpa itu CLI agent tidak menemukan akun
   yang sudah login maupun binary-nya. Yang diteruskan hanya allowlist aman
   (lihat `workerScopeForwardedEnv`), supaya rahasia seperti `DATABASE_URL` dan
   `CUAN_AUTH_SECRET` tidak bocor ke argv proses yang bisa dibaca user lain.
4. Penghentian memakai `systemctl kill --signal=SIGKILL <unit>` sehingga seluruh
   cgroup mati, lalu fallback ke signal process group.
5. Watchdog `internal/runner` menghentikan worker yang melewati
   `CUAN_WORKER_MAX_RUNTIME` (default `90m`), termasuk worker yang hidup lebih
   lama dari attempt-nya. Jika proses launcher sudah mati tetapi scope masih
   berisi proses, watchdog langsung mematikan pohon yatim itu.
6. Saat supervisor start, `ReconcileStartup` membunuh scope `cuan-task-*` yang
   tidak punya record worker hidup. Scope berumur < 2 menit dibiarkan agar tidak
   membunuh worker yang baru saja diluncurkan proses lain.
7. Watchdog server memantau PSI memori host, `memory.events high` cgroup
   layanan, dan latensi database. Jika terdeteksi tekanan, Cuan memposting
   peringatan ke room Inbox "Kesehatan Server" (dengan pesan pemulihan setelah
   kondisi tenang).

Jika scope tidak tersedia, sistem otomatis kembali ke perilaku lama (`setsid`)
dan hanya mencatat log. Tidak ada kegagalan keras.

## Konfigurasi

| Variabel | Default | Keterangan |
| --- | --- | --- |
| `CUAN_WORKER_SCOPE` | `auto` | `off` mematikan scope dan kembali ke setsid. |
| `CUAN_AGENTS_SLICE` | `cuan-agents.slice` | Slice induk untuk semua scope worker. |
| `CUAN_WORKER_MEMORY_HIGH` | kosong | Batas `MemoryHigh` per scope (contoh `2500M`). |
| `CUAN_WORKER_MEMORY_MAX` | kosong | Batas `MemoryMax` per scope. |
| `CUAN_WORKER_MAX_RUNTIME` | `90m` | Watchdog umur maksimum satu worker. Minimum 5 menit. |
| `CUAN_AGENT_MAX_RSS_MB` | `4096` | Guardrail RSS per pohon agent (sudah ada sebelumnya). |

Seluruh anggaran memori dihitung di satu tempat (`host_memory_budget()` di
`scripts/activate-release.py`) agar jumlah semua plafon selalu muat di RAM host.
Sebelum ini API memakai drop-in tulis-tangan 4.5 GiB tanpa `MemoryLow`, slice
agent 40%, dan slice chat worker **tanpa batas**: plafon API + agent saja sudah
100% RAM, sehingga saat build dan Inbox sibuk host terus-menerus reclaim (PSI
`full` 38–68%), build melambat sampai watchdog verifier mematikannya.

| Cgroup | `MemoryHigh` | `MemoryMax` | `MemorySwapMax` |
| --- | --- | --- | --- |
| `cuan-agents.slice` (≥ 1.8 GB RAM) | 40% RAM | 45% RAM | 256 MB |
| `cuan-chat@*.service` (≥ 1.8 GB RAM) | 12.75% RAM | 15% RAM | 256 MB |
| `cuan.service` (≥ 1.8 GB RAM) | 85% dari sisanya | sisa setelah reserve | 256 MB |
| Host < 1.8 GB RAM | 400 / 320 / 512 MB | 450 / 320 / 512 MB | 256 MB |

`reserve` disisihkan untuk proses di luar cgroup Cuan (PostgreSQL, systemd,
kernel) sebesar 10% RAM, minimum 256 MB. Pada host 8 GB hasilnya: agent
3049/3430 MB, chat worker 971/1143 MB, API 1945/2288 MB, reserve 762 MB — total
plafon 6861 MB + 762 MB = 7623 MB, tepat di bawah RAM.

`MemoryHigh` menahan (throttle) lebih dulu; `MemoryMax` menghentikan build yang
melewati anggaran. `MemorySwapMax` kecil supaya build yang kelebihan memori gagal
cepat, bukan menyeret seluruh host ke swap. `cuan.service` mendapat
`MemoryLow=512M` (ditulis ke `cuan.service.d/zz-memory-budget.conf` pada setiap
aktivasi) agar working set API tidak direbut saat host tertekan. Drop-in `zz-`
itu sengaja menyusul drop-in `limits.conf` lama supaya anggaran yang basi
tidak menang, tanpa menimpa file milik siapa pun.

## Operasional

Lihat scope yang aktif:

```bash
systemctl list-units --all 'cuan-*-*.scope'
systemd-cgls /sys/fs/cgroup/cuan.slice/cuan-agents.slice
cat /sys/fs/cgroup/cuan.slice/cuan-agents.slice/memory.current
cat /sys/fs/cgroup/cuan.slice/cuan-agents.slice/memory.high
cat /sys/fs/cgroup/cuan.slice/cuan-agents.slice/memory.max
cat /sys/fs/cgroup/cuan.slice/cuan-agents.slice/memory.events   # hitung throttle 'high'
cat /proc/pressure/memory                            # 'full avg10' > 5% berarti host tertekan
```

Hentikan satu worker beserta seluruh anaknya:

```bash
sudo systemctl kill --signal=SIGKILL cuan-task-att_xxxx.scope
```

Cek apakah API terisolasi dengan benar:

```bash
cat /sys/fs/cgroup/system.slice/cuan.service/memory.current   # kecil (~200 MB)
cat /sys/fs/cgroup/cuan.slice/cuan-agents.slice/memory.current           # beban agent
curl -s -o /dev/null -w '%{http_code} %{time_total}s\n' http://127.0.0.1:8080/readyz
```

Jika `cuan.service` masih besar dan agent muncul di dalamnya, berarti scope
tidak aktif. Periksa `journalctl -u cuan | grep -i scope` dan pastikan
`sudo -n systemd-run --scope --quiet true` berhasil untuk user service.

## Satu slot build Go per host native

Instalasi systemd mengarahkan perintah `go build`, `go test`, `go run`, `go vet`,
dan `go install` dari agent dan terminal proyek ke satu lock per host. Perintah
yang antre menampilkan status tunggu di terminal. Perintah yang hanya membaca
konfigurasi, seperti `go version`, tetap bisa berjalan saat slot dipakai.
Gabungkan pengujian paket yang sama dalam satu pemanggilan dan pakai
`-count=1` hanya bila pengulangan tes memang diperlukan.

Maintenance reguler dimiliki scheduler Cuan dan berjalan setiap 30 menit.
Permintaan otomatis berbagi interval itu. Pemindaian ditunda saat build aktif
atau tekanan memori atau I/O tinggi. Saat ruang tersedia turun di bawah batas
admission 2 GiB, watchdog dapat meminta cleanup segera. Pruner tetap melindungi
cache aktif, pekerjaan tersimpan, release aktif dan rollback, serta backup
sesuai retensi. `cuan maintenance status` menampilkan hasil eksekusi terakhir.

## Runner eksternal opsional

Instalasi OSS dapat memakai runner lokal. Untuk menambah kapasitas, sambungkan
`cuan-runner` dari host Linux yang sudah disiapkan, termasuk InstaBox bila
tersedia. Pakai ID unik dan konfigurasi token runner di host itu. Siapkan CLI
agent dan akses repository yang diperlukan oleh project sebelum memberi runner
pekerjaan produksi.

Di konfigurasi server, isi `CUAN_PREFERRED_CODE_RUNNER_ID` dan
`CUAN_PREFERRED_CODE_PROJECT_ID` untuk memberi runner eksternal yang idle dengan
heartbeat segar waktu hingga 15 detik untuk mengambil percobaan implementasi
baru dari proyek tersebut. Runner lokal tetap hidup dan dapat mengambil
percobaan setelah tenggang lewat, atau langsung ketika runner pilihan sibuk
atau heartbeat kedaluwarsa. Dengan kedua nilai kosong, antrean memakai aturan
klaim biasa. Sesi terminal interaktif tetap dijalankan pada host tempat sesi
dibuka.

Verifikasi heartbeat dan satu task riil sebelum mengandalkan kapasitas
tambahan. Layanan browser remote di Settings memiliki konfigurasi sendiri dan
tidak diperlukan untuk pendaftaran runner.

Runner eksternal yang mendukung transfer sumber dapat mengerjakan verifikasi
snapshot terisolasi untuk proyek yang dikonfigurasi. Saat commit belum ada
di sandbox, Cuan mengirim Git bundle berisi commit yang terikat ke percobaan
verifikasi aktif. Runner memeriksa SHA dan memakai kembali snapshot lokal
saat tersedia. Runner eksternal versi lama, inspeksi yang membutuhkan path
server, dan pemulihan transfer yang gagal tetap memakai runner lokal.

Untuk task PTY di runner pilihan, **Terminal Langsung** menampilkan sesi
baca-saja saat server dan runner sama-sama mendukung relay. Runner membuka
WebSocket keluar ke Cuan memakai token runner yang sudah dikonfigurasi.
Cuan mencocokkan proyek dan lease percobaan aktif sebelum menerima koneksi.
Output PTY hanya mengalir saat pemilik membuka terminal, dengan riwayat
pendek di memori. Menutup tampilan tidak menghentikan pekerjaan. Jika relay
belum tersambung atau runner masih memakai versi lama, log task tetap tersedia.

### Kontrol sandbox InstaBox dari Settings

Untuk satu runner InstaBox yang sudah disambungkan, isi
`CUAN_INSTABOX_MACHINE_ID` dengan ID sandbox yang menjalankan
`CUAN_PREFERRED_CODE_RUNNER_ID`. Pemilik dapat memakai **Cek status**, **Jeda**,
dan **Bangunkan** di **Settings → Integrations → Instabox**. Gunakan kunci API
InstaBox yang telah disimpan di halaman itu, dengan izin `machines:read` dan
`machines:write`. Cuan memakai API resmi InstaBox, karena kontrol ini perlu
memulai operasi dan membaca status langsung dari antarmuka tanpa memasang CLI
di host aplikasi.

Status sandbox dan kesiapan runner diperiksa terpisah. Jeda hanya diterima
jika runner tidak sedang mengerjakan task. Cuan menahan klaim baru sebelum
meminta sandbox dijeda, dan heartbeat biasa tidak dapat membatalkan tahanan
itu. Bangunkan melanjutkan penerimaan task. Bila provider menolak wake karena
cooldown, cek status dan coba lagi setelah masa tunggu. Bila sandbox berjalan
tetapi permintaan sebelumnya belum bisa dikonfirmasi, **Lanjutkan runner**
melepas tahanan secara eksplisit. Runner lokal tetap tersedia. Status koneksi runner juga dapat dibaca dengan
`cuan integration instabox runner`.
