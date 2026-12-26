package server

import "strings"

func continuationPresentation(remaining string) (title, description string) {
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

func continuationDescriptionMatches(plan *inboxApprovalPlan, assessment inboxReviewEvaluation) bool {
	c := plan.Continuation
	if c == nil {
		return false
	}
	// Exact old proposals stay approvable. Rendering them never changes the
	// persisted scope selected by the approval endpoint.
	if c.RemainingWork == "" && plan.Description == c.Revision {
		return true
	}
	title, description := continuationPresentation(assessment.RemainingWork)
	titleMatches := plan.Title == title || strings.HasPrefix(strings.TrimSpace(plan.Title), "Lanjutkan")
	remainingMatches := c.RemainingWork == assessment.RemainingWork || c.RemainingWork == "" || assessment.RemainingWork == ""
	descMatches := plan.Description == description ||
		plan.Description == assessment.Explanation ||
		plan.Description == assessment.Finding ||
		plan.Description == c.Revision ||
		plan.Description == assessment.Revision ||
		strings.TrimSpace(plan.Description) == ""
	return remainingMatches && titleMatches && descMatches
}

func presentContinuationPlan(plan *inboxApprovalPlan) *inboxApprovalPlan {
	if plan == nil {
		return nil
	}
	if plan.Continuation == nil {
		return plan
	}
	visible := *plan
	visible.Title, visible.Description = continuationPresentation(plan.Continuation.RemainingWork)
	return &visible
}

func presentContinuationText(content string, plan *inboxApprovalPlan) string {
	if plan == nil || plan.Continuation == nil {
		return content
	}
	// Presentation-only compatibility for the old system-generated review footer.
	// Stored chat history and its immutable approval scope are never rewritten.
	content = strings.ReplaceAll(content, "Hasil kerja belum terverifikasi, termasuk status rilisnya.", "Bukti pemeriksaan hasil dan rilisnya belum lengkap.")
	lines := strings.Split(content, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) == "Batas perbaikan otomatis sudah tercapai; hasil sementara dan bukti tetap tersimpan." {
			continue
		}
		kept = append(kept, line)
	}
	result := strings.Join(kept, "\n")
	for strings.Contains(result, "\n\n\n") {
		result = strings.ReplaceAll(result, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(result)
}

func cleanStaleContinuationText(content string) string {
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
	result := strings.Join(kept, "\n")
	for strings.Contains(result, "\n\n\n") {
		result = strings.ReplaceAll(result, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(result)
}
