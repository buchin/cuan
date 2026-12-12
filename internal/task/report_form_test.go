package task

import "testing"

// sharedReportCorpus is the exact corpus the web parser tests must mirror
// (web/src/components/ui/StatusReportCard.test.cjs and
// web/tests/inbox-dod-status-report.test.mjs). The positive "segar" forms
// (fresh Rekap/Daftar/Ringkasan/Ikhtisar/Summary headings) must classify as
// reports on both sides; mid-sentence keywords, a page named "report", a bare
// list, and ordinary chat must stay none.
var sharedReportCorpus = []struct {
	name string
	text string
	want ReportForm
}{
	// Positive: canonical fresh-producer headings.
	{"canonical Status Report heading", "### Status Report\nPekerjaan selesai dan diverifikasi.", ReportFormTaskReport},
	{"canonical Task Report heading with status", "### Task Report: Success\nSemua kriteria terpenuhi.", ReportFormTaskReport},
	{"canonical Laporan Tugas heading", "## Laporan Tugas\nHasil pekerjaan berikut telah selesai.", ReportFormTaskReport},
	{"canonical Laporan Status heading", "## Laporan Status\nPekerjaan sedang berjalan.", ReportFormTaskReport},
	// Positive: historical archive headings (bounded fallback).
	{"historical Rekap heading", "### Rekap\nPenjualan minggu ini naik 12%.", ReportFormTaskReport},
	{"historical Daftar heading", "## Daftar\nRingkasan tugas yang selesai minggu ini.", ReportFormTaskReport},
	{"historical Ringkasan heading", "### Ringkasan\nPekerjaan telah selesai tanpa error.", ReportFormTaskReport},
	{"historical Ikhtisar heading", "## Ikhtisar\nHasil audit menunjukkan tiga temuan utama.", ReportFormTaskReport},
	{"historical Summary heading", "### Summary\nAll checks passed without errors.", ReportFormTaskReport},
	{"historical Summary of work heading", "## Summary of work\nThe migration completed cleanly.", ReportFormTaskReport},
	// Positive: live producer envelope (agent_report.go) — the one opening
	// line both parsers skip before the recognised heading; including the
	// progress-prefixed form reportAgent emits for checkpoint results.
	{"agent envelope + canonical heading", "Agent report: review\n\n### Status Report\nPekerjaan selesai dan diverifikasi.", ReportFormTaskReport},
	{"agent envelope progress + canonical heading", "Agent report: progress\n\n### Status Report\nPekerjaan selesai dan diverifikasi.", ReportFormTaskReport},
	{"agent envelope + progress text + canonical heading", "Agent report: review\n\nBelum selesai, masih menunggu pemeriksaan.\n\n### Status Report\nPekerjaan selesai dan diverifikasi.", ReportFormTaskReport},
	{"agent envelope + long progress text + canonical heading", "Agent report: review\n\nBaris progres 1: memeriksa modul laporan.\nBaris progres 2: menyusun bukti verifikasi.\nBaris progres 3: menjalankan pengujian terarah.\nBaris progres 4: memeriksa fixture Inbox.\nBaris progres 5: meninjau screenshot 390px.\nBaris progres 6: meninjau screenshot 1440px.\nBaris progres 7: membandingkan grup server.\nBaris progres 8: memeriksa baseline bersih.\nBaris progres 9: menyelaraskan batas progres.\nBaris progres 10: menyiapkan checkpoint lokal.\n\n### Status Report\nPekerjaan selesai dan diverifikasi.", ReportFormTaskReport},
	{"agent envelope + historical Rekap heading", "Agent report: review\n\n### Rekap: Success\nPenjualan naik dan stok aman.", ReportFormTaskReport},
	{"agent envelope + progress text + canonical heading (final report)", "Agent report: review\n\nProgress: memeriksa hasil build.\n\n### Status Report\n\n## Work summary\nPekerjaan selesai.\n\n## Verification\n./scripts/test.sh --fast passed.", ReportFormTaskReport},
	{"heading Status Report: Done", "### Status Report: Done\nSelesai.", ReportFormTaskReport},
	{"heading Status Report - Done", "### Status Report - Done\nSelesai.", ReportFormTaskReport},
	{"heading Task Report Done bare suffix", "### Task Report Done\nSelesai.", ReportFormTaskReport},
	{"heading Rekap: Berhasil", "### Rekap: Berhasil\nSelesai.", ReportFormTaskReport},
	{"heading Summary of work: Success", "### Summary of work: Success\nDone.", ReportFormTaskReport},
	{"heading Laporan Tugas: Selesai", "## Laporan Tugas: Selesai\nSelesai.", ReportFormTaskReport},
	{"heading Status Report: Perlu Tinjauan Lanjut", "### Status Report: Perlu Tinjauan Lanjut\nIsi.", ReportFormTaskReport},
	{"heading Status Report: Review Diperlukan Segera", "### Status Report: Review Diperlukan Segera\nIsi.", ReportFormTaskReport},
	{"heading Status Report em dash Done", "### Status Report \u2014 Done\nSelesai.", ReportFormTaskReport},
	// Positive: producer envelope already recognised by the web parser.
	{"verification prefix", "Berdasarkan laporan verifikasi sesi kerja:\nSemua kriteria penerimaan telah terpenuhi.", ReportFormVerification},
	{"DoD evaluation heading", "### Evaluasi Kriteria Selesai (Definition of Done)\n**Status:** LULUS", ReportFormTaskReport},
	{"work update prefix", "Memeriksa pembaruan pekerjaan terbaru: Badge Working ditambahkan.", ReportFormWorkUpdate},
	// Negative: keywords without structural form must stay none.
	{"report page mention", "Halo tim, bisakah menambahkan tombol export ke CSV pada halaman report?", ReportFormNone},
	{"daftar tim bare list", "daftar tim:\n- Ana\n- Budi", ReportFormNone},
	{"ordinary chat", "Good morning! How is the sprint going?", ReportFormNone},
	{"request mentioning laporan", "Bisakah buatkan laporan penjualan bulan ini?", ReportFormNone},
	{"rekap mid-sentence", "Setelah rapat tadi kami membahas rekap anggaran kemarin.", ReportFormNone},
	{"analisis heading alone is not a report", "## Analisis pasar\nTren naik.", ReportFormNone},
	{"non-report heading before canonical heading", "## Analisis pasar\nTren naik.\n\n### Status Report\nPekerjaan selesai.", ReportFormNone},
	{"greeting before canonical heading", "Halo tim\n\n### Status Report\nPekerjaan selesai.", ReportFormNone},
	{"agent envelope without heading", "Agent report: review\n\nPekerjaan sedang berjalan tanpa heading laporan.", ReportFormNone},
	{"heading Laporan Penjualan is not a report", "### Laporan Penjualan\nAngka naik.", ReportFormNone},
	{"heading Rekap Anggaran - Final is not a report", "### Rekap Anggaran - Final\nIsi.", ReportFormNone},
	{"final report starting with Progress without envelope stays none", "Progress: memeriksa hasil build.\n\n### Status Report\nPekerjaan selesai.", ReportFormNone},
	{"progress lines before heading without envelope stay none", "Belum selesai, masih menunggu.\nBaris kedua progres.\n\n### Status Report\nSelesai.", ReportFormNone},
	{"empty text", "", ReportFormNone},
}

func TestReportFormOf_SharedCorpus(t *testing.T) {
	for _, tc := range sharedReportCorpus {
		if got := ReportFormOf(tc.text); got != tc.want {
			t.Errorf("%s: ReportFormOf(%q) = %q, want %q", tc.name, tc.text, got, tc.want)
		}
	}
}

// TestCanonicalHeading_ProducerParserRoundTrip proves a fresh producer body
// (the canonical heading plus summary/verification sections) is recognised
// without any fallback envelope or keyword matching.
func TestCanonicalHeading_ProducerParserRoundTrip(t *testing.T) {
	body := CanonicalReportHeading + "\n\n## Work summary\nPekerjaan selesai.\n\n## Verification\n./scripts/test.sh --fast passed."
	if got := ReportFormOf(body); got != ReportFormTaskReport {
		t.Fatalf("canonical producer body classified as %q, want %q", got, ReportFormTaskReport)
	}
	// The agent_report envelope ("Agent report: review" opening line) keeps
	// its historical Work summary sections visible to the task pages, while
	// the canonical heading inside the body still classifies it.
	envelope := "Agent report: review\n\n" + body
	if got := ReportFormOf(envelope); got != ReportFormTaskReport {
		t.Fatalf("enveloped producer body classified as %q, want %q", got, ReportFormTaskReport)
	}
}
