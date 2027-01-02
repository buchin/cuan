# Cuan

> **AI untuk Kelola Aset Digital dari Ide sampai Cuan.**  
> The self-hosted agentic workspace to run digital projects on your own server with zero token markup.

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Latest Release](https://img.shields.io/github/v/release/buchin/cuan?include_prereleases&color=green)](https://github.com/buchin/cuan/releases)
[![Status: Public Alpha](https://img.shields.io/badge/status-public%20alpha%20%2F%20developer%20preview-orange.svg)](https://github.com/buchin/cuan)
[![Docs](https://img.shields.io/badge/docs-cuan.work-blue)](https://cuan.work/docs)

> [!IMPORTANT]
> ### 🚀 Komitmen Sponsorware Terpenuhi: Rilis Public Alpha (Developer Preview)
> Berkat dukungan luar biasa dari **100 Founding Backers**, repositori Cuan resmi dibuka untuk publik!
>
> ⚠️ **Status Kestabilan: Masih Belum Stabil (Fase Alpha / Early Preview v0.1.0)**  
> Cuan saat ini masih dalam tahap pengembangan aktif dan **belum stabil untuk operasional bisnis utama (*production*)**. Fitur, alur kerja, dan skema database masih dapat mengalami perubahan (*breaking changes*).
>
> 💡 **Tujuan Rilis Ini & Ajakan Kolaborasi Komunitas**:  
> Kode ini dibuka agar Anda dan komunitas perintis dapat ikut mencoba, mengeksplorasi, melaporkan kendala/bug di berbagai setup VPS, dan mematangkan Cuan bersama-sama.  
> - **Gunakan untuk**: Uji coba, eksplorasi fitur, riset otomasi, dan kontribusi komunitas.
> - **Jangan gunakan untuk**: Sistem bisnis kritis yang menuntut kestabilan 100% tanpa backup berkala (`./scripts/backup.sh`).
> - **Menemukan bug atau error?** Bantu laporkan langsung melalui [GitHub Issues](https://github.com/buchin/cuan/issues) agar tim bisa segera mematangkannya.

---

## 🎯 Bukan Sekadar Chatbot. Bukan Tool Rumit Programmer.

Punya segudang ide proyek digital — dari website, toko online, script otomatis, sampai landing page — tapi sering mentok di urusan teknis?

| Yang Biasa Anda Temui | Masalahnya | Solusi Cuan |
| :--- | :--- | :--- |
| **Chatbot Biasa**<br>*(ChatGPT / Claude Web)* | Cuma bisa kasih teks obrolan & saran; tidak bisa login ke server, tidak bisa mengeksekusi file langsung sampai selesai. | **Eksekusi Nyata:** Asisten AI bekerja mandiri di server Anda, menyelesaikan kode, menguji, dan membuktikan hasilnya secara nyata. |
| **Tool Koding Programmer**<br>*(Cursor / Copilot / CLI)* | Sangat rumit, wajib paham terminal, git, dan konfigurasi environment yang bikin pusing non-developer. | **Zero Cognitive Fatigue:** Antarmuka tenang ala Things 3 & Bear Notes. Kelola pekerjaan semudah berkirim pesan, bisa dari laptop maupun HP. |
| **Platform SaaS AI Pihak Ketiga** | Biaya token dimarkup 2x–5x lipat, data tersimpan di server orang lain, dan fitur dibatasi kuota bulanan. | **100% Milik Anda:** Self-hosted di server sendiri. Pakai langganan resmi Anda (Claude Pro, ChatGPT Plus, Antigravity) tanpa markup sepeser pun. |

---

## ⚡ Instal Cuan

Installer satu perintah menyiapkan aplikasi Cuan. Untuk menjalankan AI dan tugas,
ikuti [panduan setup AI pertama](docs/guides/onboarding.md): jalur AI AGY yang
terverifikasi memerlukan runtime native Linux, sandbox, dan sign-in provider.
Docker Compose menyediakan aplikasi dan PostgreSQL; image bawaan belum menyertakan
runtime AGY yang terautentikasi. Status aplikasi sehat tidak berarti AI siap.

### Opsi 1: 1 Baris Perintah Universal (Komputer Lokal)

**macOS & Linux:**
```bash
curl -fsSL https://cuan.work/install.sh | bash
```

**Windows (PowerShell):**
```powershell
irm https://cuan.work/install.ps1 | iex
```
*(Installer otomatis mendeteksi OS, menyiapkan folder data `~/.cuan` atau `%USERPROFILE%\.cuan`, memverifikasi Docker Desktop, dan membuka browser ke `http://localhost:8080`).*

### Opsi 2: Linux (VPS + Domain Pribadi)

Arahkan DNS A-Record (misal `cuan.bisnisanda.com`) ke IP VPS Anda, lalu jalankan:

```bash
curl -fsSL https://cuan.work/install.sh | bash -s -- --domain cuan.bisnisanda.com --email anda@bisnisanda.com
```
*(Cuan otomatis mengonfigurasi Caddy reverse proxy & sertifikat HTTPS gratis Let's Encrypt).*

### Opsi 3: Docker Compose Manual

```bash
curl -fsSL https://cuan.work/docker-compose.yml -o docker-compose.yml
docker compose up -d
```
Buka browser ke `http://localhost:8080` untuk masuk ke wizard aktivasi akun Owner pertama.

### Opsi 4: Build dari Source (Developer)

```bash
git clone https://github.com/buchin/cuan.git
cd cuan
go run ./cmd/server
```

---

## 📖 Panduan & Dokumentasi Resmi

Panduan lengkap, konfigurasi AI, dan operasional server dipusatkan di **[cuan.work/docs](https://cuan.work/docs)**:

- 🚀 [Panduan Memulai & Setup AI](https://cuan.work/docs/getting-started)
- 🌐 [Menghubungkan Domain Pribadi (cuan.bisnisanda.com) & HTTPS](https://cuan.work/docs/getting-started#domain-setup)
- 🤖 [Menghubungkan AI (Claude Pro, ChatGPT Plus, DeepSeek, OpenAI)](https://cuan.work/docs/ai-providers)
- 📁 [Proyek & Task Otonom (Pendelegasian & Human Approval)](https://cuan.work/docs/projects-tasks)
- 💬 [Customer Inbox & Live Chat Widget Website](https://cuan.work/docs/inbox)
- 👥 [Kolaborasi Tim & Undangan WhatsApp 1-Klik (RBAC)](https://cuan.work/docs/team)
- 🛠️ [Spesifikasi Server VPS, Backup, Restore & Update Versi](https://cuan.work/docs/self-hosting)

---

## 🤝 Founding Backers & Sponsors

<!-- SPONSORS:START -->

Pengembangan awal Cuan terwujud berkat komitmen **100 Founding Backers** yang mendanai rilis open-source melalui model *Sponsorware*. Apresiasi khusus kepada mitra perintis:

| Mitra / Brand | Fokus & Layanan |
| :--- | :--- |
| **[Jeon.Id](https://jeon.id)** | Platform Identitas Digital & Konten AI |
| **[Tentaklik](https://tentaklik.com/)** | Whitelist Ads Account Solutions (Meta, Google, TikTok) |
| **[Masterily](https://masterily.com)** | Online Learning & Business Skill Growth |
| **[Matematika.id](https://www.matematika.id/)** | Kursus & Edukasi Matematika Online |
| **[Printjavasport](https://printjavasport.net/)** | Custom Sportswear Apparel |
| **[KedaiMu](https://kedaimu.com)** | Local Commerce Platform |
| **[Devid Ekha Hidayat](https://masdev.id/)** | Software Engineering & Tech Solutions |
| **[DigitalMarket.id](https://digitalmarket.id)** | Marketplace Produk Digital & Tools Bisnis Online |
| **[Fasitel](https://fasitel.co.id)** | SaaS & Solusi Teknologi Digital |
| **[Pasti Hebat Teknologi](https://pastihebat.com/)** | Layanan Edukasi & Platform Digital |
| **[Websites.id](https://www.websites.id)** | Jasa Pembuatan Website Profesional |
| **[TataKarya](https://tatakarya.id)** | Workspace & Productivity Management |
| **[APK Extractor](https://extractor.termoradev.com)** | Android Utility & Application Tools |
| **[Penerbit Uwais](https://penerbituwais.id/)** | Jasa Penerbitan & Percetakan Buku |

> 📜 Seluruh 100 Founding Backers dan kontributor komunitas tercatat abadi di **[SPONSORS.md](SPONSORS.md)** dan direktori resmi **[cuan.work/sponsor](https://cuan.work/sponsor)**.

<!-- SPONSORS:END -->

Ingin brand atau nama Anda tercantum permanen di README resmi GitHub dan website cuan.work?  
Dukung pengembangan Cuan di **[cuan.work/sponsor](https://cuan.work/sponsor)**.

---

## 📄 Lisensi

Cuan adalah perangkat lunak open-source berlisensi [Apache License 2.0](LICENSE).  
Hak Cipta © 2026 Buchin dan kontributor Cuan.
