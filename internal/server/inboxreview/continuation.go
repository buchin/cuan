package inboxreview

import "strings"

// ContinuationPresentation maps a structured remaining_work stage into calm,
// user-facing Indonesian title and description copy.
func ContinuationPresentation(remaining string) (title, description string) {
	switch remaining {
	case "verification":
		return "Lanjutkan pemeriksaan", "Lengkapi pemeriksaan agar hasil pekerjaan bisa dipastikan."
	case "implementation":
		return "Lanjutkan perbaikan", "Perbaiki bagian yang masih bermasalah, lalu periksa hasilnya."
	case "publication":
		return "Lanjutkan publikasi", "Terapkan dan publikasikan hasil pekerjaan ke sistem live."
	default:
		return "Lanjutkan pekerjaan", "Lanjutkan pekerjaan ini dari hasil terakhir."
	}
}

// PresentContinuationText rewrites legacy technical continuation footers for
// display only; persisted chat history and approval scopes are untouched.
func PresentContinuationText(content string) string {
	content = strings.ReplaceAll(content, "Hasil kerja belum terverifikasi, termasuk status rilisnya.", "Bukti pemeriksaan hasil dan rilisnya belum lengkap.")
	lines := strings.Split(content, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) == "Batas perbaikan otomatis sudah tercapai; hasil sementara dan bukti tetap tersimpan." {
			continue
		}
		kept = append(kept, line)
	}
	return collapseBlankLines(strings.Join(kept, "\n"))
}

// CleanStaleContinuationText strips obsolete continuation prompt lead-ins when
// displaying historical messages.
func CleanStaleContinuationText(content string) string {
	lines := strings.Split(content, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Untuk melanjutkan") && strings.Contains(trimmed, "tombol di bawah") {
			continue
		}
		if strings.HasPrefix(trimmed, "Silakan konfirmasi") && strings.Contains(trimmed, "tombol di bawah") {
			continue
		}
		if trimmed == "Berdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:" {
			continue
		}
		kept = append(kept, line)
	}
	return collapseBlankLines(strings.Join(kept, "\n"))
}

func collapseBlankLines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}
