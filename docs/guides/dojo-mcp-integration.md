# Menghubungkan Dojo MCP ke Cuan

Panduan ini adalah resep opsional untuk instalasi Dojo yang menyediakan MCP.
Cuan tetap memakai konektor MCP generik: setiap operator mengisi host Dojo dan
token milik instalasinya sendiri. Tidak ada endpoint atau token Dojo bawaan di
Cuan.

## Prasyarat

- Dojo berjalan pada host yang dapat dijangkau dari server Cuan.
- Server Dojo telah mengaktifkan endpoint HTTP MCP `/mcp/dojo` dan
  `DOJO_MCP_TOKEN` (atau `MCP_INTERNAL_TOKEN`) pada konfigurasi server.
- Operator memiliki token untuk endpoint tersebut. Jangan menaruh token di URL,
  percakapan, atau instruksi agent.

Endpoint memakai autentikasi `Authorization: Bearer`. Permintaan tanpa token
yang cocok ditolak. Untuk instalasi self-hosted, gunakan hostname Dojo milik
operator, misalnya `https://dojo.example.com/mcp/dojo`.

Endpoint ini menerima permintaan MCP JSON-RPC melalui POST. Membuka URL di
browser atau memeriksanya dengan GET/HEAD tanpa autentikasi bukan uji koneksi
yang valid. Setelah kredensial disimpan, verifikasi koneksi dengan discovery
tool di Apps & Skills; pastikan hasilnya memuat daftar tool yang diharapkan.

## Sambungkan

1. Di Cuan, buka **Settings → Apps & Skills → Tambah server MCP**.
2. Beri nama konektor, misalnya **Dojo**.
3. Isi Base URL dengan `https://<host-dojo-anda>/mcp/dojo`.
4. Pilih **Available in → dojo** agar tool hanya tersedia untuk pekerjaan
   project Dojo.
5. Pilih **Token or custom headers**, lalu masukkan token Dojo sebagai bearer
   token. Cuan menyimpan kredensial secara terenkripsi.
6. Sambungkan dan periksa daftar tool hasil discovery sebelum memberi akses ke
   agent.

Jika koneksi ditolak, periksa hostname yang dapat dijangkau dari host Cuan,
endpoint `/mcp/dojo`, dan kecocokan token di server Dojo. Jangan mengaktifkan
akses ke jaringan privat Cuan secara global hanya untuk melewati kegagalan
koneksi; atur jaringan agar host Dojo dapat dijangkau secara aman.

## Alternatif proses lokal

Gunakan opsi ini hanya jika proses Cuan dapat membaca checkout Dojo yang
terpasang, dependensinya, dan konfigurasi runtime untuk lingkungan yang memang
dituju. Server Cuan menjalankan proses stdio sebagai user servicenya; periksa
akses file dan database yang dimiliki user itu sebelum menghubungkannya.

Di **Settings → Apps & Skills → Tambah server MCP**, pilih **Local process
(stdio)**. Isi:

- **Command:** `php`
- **Arguments**, satu per baris: path absolut ke `artisan` pada checkout Dojo,
  `mcp:start`, lalu `dojo`
- **Project:** `dojo`

Server Dojo mendaftarkan transport lokal melalui `Mcp::local('dojo', ...)`.
Laravel memuat konfigurasi dari instalasi Dojo yang dijalankan, jadi tidak perlu
menyalin bearer token ke Cuan. Jangan gunakan jalur ini jika checkout atau
konfigurasi yang bisa dibaca proses Cuan bukan milik lingkungan target; gunakan
koneksi HTTP di atas sebagai gantinya. Jangan menaruh rahasia di argumen.

## Mulai dengan akses baca

Kode MCP Dojo saat ini mendaftarkan tool berikut. Tool yang benar-benar tersedia
di server tujuan tetap ditentukan oleh versi Dojo yang terpasang dan harus
diverifikasi melalui discovery konektor di Cuan:

| Tool | Dampak |
| --- | --- |
| `check_stripe_status` | Baca status langganan, invoice, dan log pembayaran Stripe. |
| `check_user_access` | Baca keanggotaan, produk aktif, kedaluwarsa, dan riwayat order. |
| `find_pending_orders` | Cari order yang menunggu verifikasi pembayaran. |
| `grant_user_access` | Membuat atau memperbarui akses anggota. |
| `mark_order_paid` | Menandai order sebagai lunas dan memicu aktivasi produk. |
| `sync_user_subscriptions` | Menulis ulang cache langganan dan akses produk anggota. |

Di **Settings → Apps & Skills**, buka izin agent untuk konektor Dojo dan
izinkan tiga tool baca saja terlebih dahulu. Biarkan tiga tool yang mengubah
data tetap diblokir sampai agent memang perlu menjalankannya dan operator telah
meninjau tugasnya. Anotasi MCP `readOnly` membantu menjelaskan tool, tetapi
Cuan tetap mengandalkan allowlist eksplisit untuk memberi izin.

Project scope membatasi lokasi kerja yang dapat menemukan konektor; allowlist
per-agent membatasi tool yang dapat dipanggil. Keduanya tetap perlu diatur.
Sesudah perubahan izin, uji satu operasi baca pada project Dojo dan pastikan
konektor tidak muncul pada project lain.

## Menangani permintaan akses

Mulai dari project Dojo dan gunakan email serta produk yang disetujui operator.
Periksa keduanya dengan `check_user_access`. Kalau akses sudah aktif, catat
statusnya dan siapkan balasan. Kalau belum aktif dan operator sudah menyetujui
pemberian akses, jalankan `grant_user_access` lalu baca ulang statusnya. Jika
hasil pemberian akses tidak diketahui, periksa status serta riwayat yang
tersedia sebelum mencoba lagi. Siapkan balasan berdasarkan hasil yang
terverifikasi. Status akses dan status pembayaran adalah dua hal terpisah.

Simpan hasil pemeriksaan yang relevan sebagai lampiran task, termasuk waktu
cek, produk, status dan ID rekaman yang tersedia. Jika tool tidak muncul dalam
sesi Dojo, periksa status konektor, project yang dipilih, dan izin tool untuk
agent sebelum menjalankan ulang task yang sama.

## Batas kepercayaan

Bearer token ini memberi akses ke MCP Dojo sebagai satu identitas server; ia
bukan token terpisah per agent atau per project. Hanya operator Cuan yang
dipercaya boleh mengatur konektor tersebut. Agent yang diberi akses dapat
menggunakan tool sesuai allowlist, dan akses tulis dapat mengubah data anggota
atau pembayaran. Gunakan akun/server terpisah yang lebih sempit bila Dojo
menyediakannya.

Untuk penggunaan MCP secara umum, lihat [Connecting a remote MCP
server](remote-mcp-integration.md). Untuk batas izin dan kepemilikan konektor,
lihat [MCP servers and skills](../product/mcp-and-skills-integration.md).
