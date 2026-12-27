package inboxreview

import (
	"strings"
	"testing"
)

func TestContinuationPresentation(t *testing.T) {
	cases := []struct {
		remaining string
		wantTitle string
	}{
		{"verification", "Lanjutkan pemeriksaan"},
		{"implementation", "Lanjutkan perbaikan"},
		{"publication", "Lanjutkan publikasi"},
		{"other", "Lanjutkan pekerjaan"},
		{"", "Lanjutkan pekerjaan"},
	}
	for _, tc := range cases {
		title, desc := ContinuationPresentation(tc.remaining)
		if title != tc.wantTitle || desc == "" {
			t.Fatalf("ContinuationPresentation(%q) = (%q, %q), want title %q and non-empty desc", tc.remaining, title, desc, tc.wantTitle)
		}
	}
}

func TestPresentContinuationText(t *testing.T) {
	body := "Hasil kerja belum terverifikasi, termasuk status rilisnya.\n\nBatas perbaikan otomatis sudah tercapai; hasil sementara dan bukti tetap tersimpan.\n\n[View work](/tasks/task)"
	visible := PresentContinuationText(body)
	if strings.Contains(visible, "status rilis") || strings.Contains(visible, "Batas perbaikan otomatis") || !strings.Contains(visible, "Bukti pemeriksaan hasil dan rilisnya belum lengkap") || !strings.Contains(visible, "/tasks/task") {
		t.Fatal("legacy technical footer leaked or result lost", visible)
	}
}

func TestCleanStaleContinuationText(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "removes untuk melanjutkan intro with tombol di bawah",
			input: "Ringkasan hasil pekerjaan.\n\nUntuk melanjutkan perbaikan, silakan klik tombol di bawah.\nDetail tetap ada.",
			want:  "Ringkasan hasil pekerjaan.\n\nDetail tetap ada.",
		},
		{
			name:  "removes silakan konfirmasi intro with tombol di bawah",
			input: "Hasil pemeriksaan awal.\n\n  Silakan konfirmasi rencana melalui tombol di bawah ini.  \nCatatan akhir.",
			want:  "Hasil pemeriksaan awal.\n\nCatatan akhir.",
		},
		{
			name:  "removes default finding gap lead-in sentence",
			input: "Temuan utama sudah dirangkum.\n\nBerdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:\nLangkah 1: Periksa konfigurasi.",
			want:  "Temuan utama sudah dirangkum.\n\nLangkah 1: Periksa konfigurasi.",
		},
		{
			name:  "keeps ordinary text intact",
			input: "Untuk melanjutkan diskusi besok, kita bahas prioritas kuartal ini.\nSilakan konfirmasi jadwal rapat via email.\nSemua tes berjalan lancar.",
			want:  "Untuk melanjutkan diskusi besok, kita bahas prioritas kuartal ini.\nSilakan konfirmasi jadwal rapat via email.\nSemua tes berjalan lancar.",
		},
		{
			name:  "collapses excess blank lines",
			input: "\n\nParagraf pertama.\n\n\n\nUntuk melanjutkan, tekan tombol di bawah.\n\n\n\nParagraf kedua.\n\n",
			want:  "Paragraf pertama.\n\nParagraf kedua.",
		},
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
		{
			name:  "whitespace only",
			input: "   \n\t\n  ",
			want:  "",
		},
		{
			name:  "valid line surrounded by stale lines at start and end",
			input: "Untuk melanjutkan, silakan tekan tombol di bawah.\nBerdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:\nBaris valid yang harus dipertahankan.\nSilakan konfirmasi melalui tombol di bawah.\nUntuk melanjutkan perbaikan, klik tombol di bawah ini.",
			want:  "Baris valid yang harus dipertahankan.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CleanStaleContinuationText(tc.input)
			if got != tc.want {
				t.Fatalf("CleanStaleContinuationText() = %q, want %q", got, tc.want)
			}
		})
	}
}
