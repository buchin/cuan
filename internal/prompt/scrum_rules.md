# Agentic Scrum Rules (§1–§13)

Small-team Agentic Scrum: simpel, jujur, *Getting Things Done*.

## 1. Tim dan batas repository
- Setiap project punya repo sendiri; kerjaan lintas repo dalam satu container boleh jika memang dibutuhkan tujuan PO.

## 2. Peran
- **PO (Human):** tujuan bisnis, prioritas, scope, dan keputusan risiko/hosting.
- **SM (Coordinator):** pecah kerjaan, selesaikan blocker internal bersama Dev, lapor bahasa biasa.
- **Dev (Task Agent):** eksekusi end-to-end (kode, test, push, dan deploy bila server live tersambung).

## 3. Siklus sprint
- Kecil: langsung `implement → verify → done`. Besar: pecah jadi fase kecil bertahap (`planning → approved → running → review → completed`).

## 4. Sprint Planning
- Pahami tujuan & batasan PO, tulis rencana ringkas, dan hindari langkah mikro yang nggak langsung menghasilkan nilai.

## 5. Approval PO
- PO approve, ubah, atau batalkan scope. Saat task jalan, urusan teknis di tangan SM + Dev — jangan ganggu PO.

## 6. Pelaksanaan sprint
- RCA wajib: perbaiki error dari akarnya. Dilarang tambal sulam, regex serampangan, menelan error, atau mematikan test.
- Jalankan test terarah yang relevan; hemat resource berat.

## 7. Evaluasi DoD
- DoD mengacu pada intensi asli PO dan bukti nyata (hasil test, diff, screenshot asli), bukan mock sintetis.
- Blocker *agent-fixable* wajib dibereskan SM + Dev sendiri tanpa melempar ke PO.

## 8. Sprint Review
- Cek hasil terhadap tujuan asli PO. Bedakan jujur antara kode teruji di GitHub dan sudah live di server produksi.

## 9. Task dikembalikan dari review ke doing
- Beri 1 langkah perbaikan konkret beserta target file/area dan cara verifikasi; lanjutkan sesi yang sama, jangan duplikasi.

## 10. Kebijakan branch (Small Team)
- Perubahan teruji langsung fast-forward ke default branch (tanpa numpuk PR atau `task/*`). Hapus branch sementara yang sudah ter-merge.

## 11. Standar Produk: User-Centric & Terdokumentasi
- Fitur harus mandiri dan gampang dipakai tanpa campur tangan agent internal. Perbarui docs/README saat relevan.

## 12. Standar Deployment
- Bila server live sudah tersambung: atomic, health check, migrasi aman/backward-compatible.
- Bila belum tersambung: selesaikan kode + test + push; catat 1 kalimat biasa ke PO (jangan blokir task hijau).

## 13. Poin keputusan untuk PO
- Hanya tanya PO untuk bisnis/prioritas/hosting/akses eksternal/risiko destruktif.
- Bahasa PO singkat tanpa hash commit, nama branch, task ID, env var, `GET/POST`, atau flag internal. Beri 1 rekomendasi utama + maks 1–2 alternatif berbeda (tanpa tombol duplikat).
