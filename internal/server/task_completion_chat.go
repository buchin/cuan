package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

type taskReviewCompletionKey struct{}
type taskReviewRoomIDKey struct{}

func matchesTaskSourceMessage(replyTo *string, sourceMessageID string) bool {
	if sourceMessageID == "" {
		return replyTo == nil || *replyTo == ""
	}
	return replyTo != nil && *replyTo == sourceMessageID
}

// taskDeliveredImageAttachmentIDs collects unique image attachment IDs from
// this task's genuine file deliveries (newest first, up to 5) so Inbox
// completion messages render inline image previews directly in the chat
// bubble. Native visual-verification captures ("task-visual-delivery:") are
// deliberately excluded: they are verification evidence that belongs in the
// task details/artifacts view, and inlining up to five of them into the
// completion bubble produced a repeated screenshot mosaic in chat. The
// underlying delivery messages stay available to the task-detail projection.
func (s *Server) taskDeliveredImageAttachmentIDs(ctx context.Context, t *task.Task, detail *task.TaskDetailResponse) []string {
	if s.projectStudioRepo == nil {
		return nil
	}
	if detail == nil && t != nil && s.taskSvc != nil {
		detail, _ = s.taskSvc.GetTaskDetail(ctx, t.ID)
	}
	if detail == nil || detail.SourceRoomID == "" {
		return nil
	}
	owner, _ := s.taskArtifactOwner(ctx, detail)

	attempts := make([]*task.TaskAttempt, 0, len(detail.Attempts)+1)
	if detail.LatestAttempt != nil {
		attempts = append(attempts, detail.LatestAttempt)
	}
	sortedAttempts := append([]*task.TaskAttempt(nil), detail.Attempts...)
	sort.SliceStable(sortedAttempts, func(i, j int) bool {
		if sortedAttempts[i] == nil {
			return false
		}
		if sortedAttempts[j] == nil {
			return true
		}
		return sortedAttempts[i].CreatedAt.After(sortedAttempts[j].CreatedAt)
	})
	for _, a := range sortedAttempts {
		if a == nil {
			continue
		}
		if detail.LatestAttempt != nil && a.ID == detail.LatestAttempt.ID {
			continue
		}
		attempts = append(attempts, a)
	}

	var imageIDs []string
	seen := map[string]bool{}
	for _, attempt := range attempts {
		if attempt == nil {
			continue
		}
		var deliveredIDs []string
		for _, prefix := range []string{"task-delivery:"} {
			m, err := s.projectStudioRepo.GetMessageByID(ctx, delegationMessageID(prefix+attempt.ID))
			if err != nil || m == nil || m.RoomID != detail.SourceRoomID || m.AuthorType != "agent" || !matchesTaskSourceMessage(m.ReplyToID, detail.SourceMessageID) {
				continue
			}
			_, ids := decodeAttachmentMessage(m.Content)
			deliveredIDs = append(deliveredIDs, ids...)
		}
		// Standalone tasks record files on their task timeline. If one is later
		// linked to this room, the exact attempt output remains eligible for the
		// completion bubble even though no Inbox delivery message existed yet.
		deliveredIDs = append(deliveredIDs, taskActivityDeliveryAttachmentIDs(detail, attempt.ID, "task-delivery:")...)
		for _, id := range deliveredIDs {
			if seen[id] {
				continue
			}
			var att conversationAttachment
			var loadErr error
			if owner != "" {
				att, _, loadErr = loadAttachment(owner, id)
			} else {
				loadErr = errors.New("no owner")
			}
			if loadErr != nil {
				att, _, loadErr = findAttachmentAcrossOwners(id)
			}
			if loadErr != nil || !isImageAttachmentNameOrType(att.Name, att.Type) {
				continue
			}
			seen[id] = true
			imageIDs = append(imageIDs, id)
			if len(imageIDs) >= 5 {
				return imageIDs
			}
		}
	}
	return imageIDs
}

func isDevNullShipLogTask(title, summary string) bool {
	combined := strings.ToLower(title + "\n" + summary)
	return strings.Contains(combined, "devnull daily ship log") ||
		strings.Contains(combined, "dev-null.sh") ||
		strings.Contains(combined, "--- draft narasi siap posting ---")
}

func sanitizeDevNullDraftText(raw string) string {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	text = strings.ReplaceAll(text, "`scripts/post-to-devnull.sh`", "dev-null.sh")
	text = strings.ReplaceAll(text, "scripts/post-to-devnull.sh", "dev-null.sh")
	text = strings.ReplaceAll(text, "`short_sha`", "ringkasan commit")
	text = strings.ReplaceAll(text, "short_sha", "ringkasan commit")
	text = strings.ReplaceAll(text, "chained auto-recovery", "pemulihan otomatis berantai")
	return strings.TrimSpace(text)
}

func extractDevNullPostDraft(summary string) string {
	normalized := strings.ReplaceAll(summary, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	startIdx := -1
	endIdx := len(lines)

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if startIdx < 0 && (strings.Contains(lower, "draft narasi siap posting") || strings.Contains(lower, "--- draft")) {
			startIdx = i + 1
			continue
		}
		if strings.Contains(lower, "--- rekomendasi gambar") ||
			strings.HasPrefix(lower, "balas \"setuju") ||
			strings.HasPrefix(lower, "balas 'setuju") ||
			strings.HasPrefix(lower, "pilih \"setuju") {
			if startIdx >= 0 || i > 0 {
				endIdx = i
				break
			}
		}
	}
	if startIdx < 0 {
		startIdx = 0
		for i, line := range lines {
			lower := strings.ToLower(strings.TrimSpace(line))
			if strings.HasPrefix(lower, "draft daily ship log") ||
				strings.Contains(lower, "siap ditinjau sebagai approval proposal") ||
				strings.Contains(lower, "belum diposting ke dev-null.sh") ||
				lower == "" {
				startIdx = i + 1
				continue
			}
			break
		}
	}
	if startIdx >= endIdx {
		return sanitizeDevNullDraftText(summary)
	}
	extracted := strings.TrimSpace(strings.Join(lines[startIdx:endIdx], "\n"))
	if extracted == "" {
		return sanitizeDevNullDraftText(summary)
	}
	return sanitizeDevNullDraftText(extracted)
}

const (
	devNullApproveLabel = "Setuju & Posting"
	devNullActionNote   = "Menyetujui akan langsung memposting draft di atas ke dev-null.sh."
	devNullCTAID        = "Ikuti progres build-nya atau dukung Cuan menuju open-source v1.0: https://cuan.work | https://github.com/buchin/cuan"
	devNullCTAEN        = "Follow the build or back Cuan toward open-source v1.0: https://cuan.work | https://github.com/buchin/cuan"
)

func ensureDevNullSponsorwareCTA(draft string) string {
	text := strings.TrimSpace(strings.ReplaceAll(draft, "\r\n", "\n"))
	if text == "" {
		return text
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "v1.0") ||
		strings.Contains(lower, "sponsorware") ||
		strings.Contains(lower, "back cuan") ||
		strings.Contains(lower, "dukung cuan") {
		return text
	}

	cta := devNullCTAEN
	if strings.Contains(lower, " dan ") || strings.Contains(lower, " yang ") || strings.Contains(lower, " untuk ") || strings.Contains(lower, "perkembangannya") {
		cta = devNullCTAID
	}

	lines := strings.Split(text, "\n")
	cut := len(lines)
	for cut > 0 {
		trimmed := strings.TrimSpace(lines[cut-1])
		l := strings.ToLower(trimmed)
		if trimmed == "" ||
			trimmed == "https://cuan.work" ||
			trimmed == "https://github.com/buchin/cuan" ||
			trimmed == "https://cuan.work | https://github.com/buchin/cuan" ||
			strings.HasPrefix(l, "coba & ikuti perkembangannya") {
			cut--
			continue
		}
		break
	}
	body := strings.TrimSpace(strings.Join(lines[:cut], "\n"))
	if body == "" {
		return cta
	}
	return body + "\n\n" + cta
}

func formatDevNullProposalForInbox(d *task.TaskDetailResponse, hasImages bool) string {
	if d == nil {
		return ""
	}
	summary := strings.TrimSpace(d.Summary)
	if plan := parseInboxApprovalPlan(summary); plan != nil {
		prose, _ := splitInboxApproval("agent", summary)
		prose = sanitizeDevNullDraftText(prose)
		if plan.ExecutionCategory == "" {
			plan.ExecutionCategory = task.ExecutionCategoryOps
		}
		if strings.TrimSpace(plan.ApproveLabel) == "" {
			plan.ApproveLabel = devNullApproveLabel
		}
		if strings.TrimSpace(plan.ActionNote) == "" {
			plan.ActionNote = devNullActionNote
		}
		plan.Description = ensureDevNullSponsorwareCTA(sanitizeDevNullDraftText(plan.Description))
		rawPlan, _ := json.Marshal(plan)
		out := strings.TrimSpace(prose) + "\n\n```cuan-approval\n" + string(rawPlan) + "\n```"
		if d.ID != "" && !strings.Contains(out, "/tasks/"+d.ID) {
			out += fmt.Sprintf("\n\n[Lihat rincian](%s)", taskWebPath(d.ProjectID, d.ID))
		}
		return strings.TrimSpace(out)
	}

	// A report may include partial approval metadata alongside its prose.
	// Build a single valid proposal from the prose instead of pasting raw
	// action fences into the description of the new approval.
	draft := ensureDevNullSponsorwareCTA(extractDevNullPostDraft(stripInboxActionFences(summary)))
	if len([]rune(draft)) > 5800 {
		runes := []rune(draft)
		draft = string(runes[:5800]) + "..."
	}

	intro := "Berikut preview postingan **Daily Ship Log** untuk **dev-null.sh** yang siap ditinjau:"
	if hasImages {
		intro = "Berikut preview postingan **Daily Ship Log** untuk **dev-null.sh** beserta gambar lampirannya:"
	}

	plan := inboxApprovalPlan{
		Title:             "Posting Daily Ship Log ke dev-null.sh",
		Description:       draft,
		ExecutionCategory: task.ExecutionCategoryOps,
		ApproveLabel:      devNullApproveLabel,
		ActionNote:        devNullActionNote,
		RequiredStages:    []string{},
	}
	if strings.TrimSpace(d.ProjectID) != "" {
		plan.ProjectID = strings.TrimSpace(d.ProjectID)
	} else if strings.TrimSpace(d.ProjectName) != "" {
		plan.ProjectName = strings.TrimSpace(d.ProjectName)
	} else {
		plan.ProjectID = "default"
	}
	rawPlan, _ := json.Marshal(plan)

	var sb strings.Builder
	sb.WriteString(intro)
	sb.WriteString("\n\n```cuan-approval\n")
	sb.Write(rawPlan)
	sb.WriteString("\n```")
	if d.ID != "" {
		sb.WriteString(fmt.Sprintf("\n\n[Lihat rincian](%s)", taskWebPath(d.ProjectID, d.ID)))
	}
	return strings.TrimSpace(sb.String())
}

func (s *Server) attachReviewedTaskImages(ctx context.Context, q db.InboxRequest, output string) string {
	if strings.HasPrefix(output, attachmentEnvelope) {
		return output
	}
	if reviewed := s.inboxReviewedTask(ctx, q); reviewed != nil && reviewed.Status == task.TaskStatusDone {
		if imageIDs := s.taskDeliveredImageAttachmentIDs(ctx, &reviewed.Task, reviewed); len(imageIDs) > 0 {
			return encodeAttachmentMessage(output, imageIDs)
		}
	}
	return output
}

func isInvestigationTask(d *task.TaskDetailResponse) bool {
	if d == nil {
		return false
	}
	if d.ExecutionCategory == task.ExecutionCategoryReadOnly || task.ScopePublicationPolicy(&d.Task).ReadOnlyRepository {
		return true
	}
	// Trust explicit AI Coordinator classification instead of guessing from
	// language-specific title keywords.
	if d.ExecutionCategory == task.ExecutionCategoryCode || d.ExecutionCategory == task.ExecutionCategoryOps {
		return false
	}
	lowerTitle := strings.ToLower(strings.TrimSpace(d.Title))
	return strings.Contains(lowerTitle, "analisis mandiri") ||
		strings.Contains(lowerTitle, "sesi analisis") ||
		strings.Contains(lowerTitle, "investigasi") ||
		strings.Contains(lowerTitle, "audit") ||
		strings.Contains(lowerTitle, "pemeriksaan") ||
		strings.Contains(lowerTitle, "diagnostic") ||
		strings.Contains(lowerTitle, "evaluasi") ||
		strings.Contains(lowerTitle, "penelusuran") ||
		strings.Contains(lowerTitle, "code review") ||
		strings.Contains(lowerTitle, "ui review") ||
		strings.HasPrefix(lowerTitle, "review:") ||
		strings.HasPrefix(lowerTitle, "review ") ||
		strings.HasPrefix(lowerTitle, "cek:") ||
		strings.HasPrefix(lowerTitle, "cek ")
}

func hasActionableFindingsOrGaps(d *task.TaskDetailResponse) bool {
	if d == nil {
		return false
	}
	combined := strings.ToLower(strings.TrimSpace(d.Summary + "\n" + d.CompleteNote))
	if combined == "" {
		return false
	}
	// Strip explicit negative-only clauses before scanning positive indicators so a
	// partial negative ("Di modul A tidak ada celah, namun di modul B ditemukan celah")
	// does not suppress real findings, while a purely clean report ("tidak ada celah")
	// does not trigger a false positive on the substring "celah".
	negativeIndicators := []string{
		"tidak ditemukan celah", "tidak ada celah",
		"tidak ditemukan temuan", "tidak ada temuan",
		"tidak ditemukan kendala", "tidak ada kendala", "tanpa kendala",
		"tidak ditemukan masalah", "tidak ada masalah", "tanpa masalah",
		"tidak ada perbaikan yang diperlukan", "tidak perlu perbaikan",
		"semua berfungsi normal", "seluruh fungsi normal",
		"berjalan dengan baik tanpa kendala", "berjalan normal tanpa kendala",
		"no issues found", "no gaps found", "no defects found",
	}
	cleaned := combined
	for _, neg := range negativeIndicators {
		cleaned = strings.ReplaceAll(cleaned, neg, " ")
	}

	positiveIndicators := []string{
		"celah", "temuan", "rekomendasi perbaikan", "daftar perbaikan",
		"perbaikan konkret", "langkah perbaikan", "langkah lanjutan",
		"tindak lanjut", "belum terpasang", "belum memiliki", "kendala",
		"masalah", "gap", "gaps", "issues found", "defects found",
		"recommended fix", "action item", "next step", "rencana perbaikan",
		"usulan perbaikan", "perlu diperbaiki", "harus diperbaiki",
	}
	for _, pos := range positiveIndicators {
		if strings.Contains(cleaned, pos) {
			return true
		}
	}
	return false
}

func isPostInvestigationTaskWithGaps(d *task.TaskDetailResponse) bool {
	if d == nil || !isInvestigationTask(d) || parseInboxApprovalPlan(d.Summary) != nil {
		return false
	}
	if assessment, found := reviewAssessment(d, ""); found && assessment.HasActionableGaps != nil {
		return *assessment.HasActionableGaps
	}
	return hasActionableFindingsOrGaps(d)
}

func hasExistingFollowupProposalInMessages(msgs []db.ProjectMessage, d *task.TaskDetailResponse) bool {
	if d == nil || len(msgs) == 0 {
		return false
	}
	closingID := delegationMessageID("task-completed-closing:" + d.ID)
	derivedTitle := derivePostInvestigationPlanTitle(d.Title)
	for _, m := range msgs {
		if m.AuthorType != "agent" || m.ID == closingID {
			continue
		}
		if !d.CreatedAt.IsZero() && !m.CreatedAt.IsZero() && m.CreatedAt.Before(d.CreatedAt) {
			continue
		}
		plan := parseInboxApprovalPlan(m.Content)
		if plan == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(plan.Title), derivedTitle) || (d.ID != "" && strings.Contains(m.Content, "/tasks/"+d.ID)) {
			return true
		}
	}
	return false
}

func (s *Server) hasExistingFollowupProposal(ctx context.Context, roomID string, d *task.TaskDetailResponse) bool {
	if s == nil || s.projectStudioRepo == nil || roomID == "" || d == nil {
		return false
	}
	msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil {
		return false
	}
	return hasExistingFollowupProposalInMessages(msgs, d)
}

func derivePostInvestigationPlanTitle(rawTitle string) string {
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		return "Eksekusi Perbaikan Pasca Analisis Mandiri"
	}
	lower := strings.ToLower(title)
	prefixes := []string{
		"sesi analisis mandiri:",
		"sesi analisis mandiri -",
		"sesi analisis mandiri",
		"investigasi:",
		"investigasi -",
		"audit:",
		"audit -",
		"pemeriksaan:",
		"pemeriksaan -",
		"evaluasi:",
		"evaluasi -",
		"penelusuran:",
		"penelusuran -",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			remaining := strings.TrimSpace(title[len(p):])
			if remaining != "" {
				return "Eksekusi Perbaikan: " + remaining
			}
			return "Eksekusi Perbaikan Pasca Analisis Mandiri"
		}
	}
	return "Eksekusi Perbaikan: " + title
}

func generatePostInvestigationApprovalPlan(d *task.TaskDetailResponse) inboxApprovalPlan {
	planTitle := derivePostInvestigationPlanTitle(d.Title)
	if len([]rune(planTitle)) > 200 {
		planTitle = string([]rune(planTitle)[:197]) + "..."
	}

	summary := strings.TrimSpace(d.Summary)
	desc := fmt.Sprintf("Implementasi langkah perbaikan konkret berdasarkan temuan hasil analisis (%s):\n\n%s\n\nDefinition of Done:\n- Mengatasi seluruh celah dan kendala yang teridentifikasi pada hasil audit/analisis.\n- Menjalankan targeted test dan verifikasi fungsional hingga lulus.\n- Memastikan hasil terverifikasi dan siap digunakan.", d.Title, summary)
	if len([]rune(desc)) > 6000 {
		desc = string([]rune(desc)[:5997]) + "..."
	}

	projectID := strings.TrimSpace(d.ProjectID)
	projectName := ""
	if projectID == "" {
		projectName = strings.TrimSpace(d.ProjectName)
		if projectName == "" {
			projectID = "default"
		}
	}

	execCat := task.ExecutionCategoryCode
	if d.ExecutionCategory == task.ExecutionCategoryOps {
		execCat = task.ExecutionCategoryOps
	}

	return inboxApprovalPlan{
		Title:             planTitle,
		Description:       desc,
		ProjectID:         projectID,
		ProjectName:       projectName,
		ExecutionCategory: execCat,
		RequiredStages:    []string{"implement", "verify"},
	}
}

type completionCopyStrings struct {
	doneWithTitle string
	doneNoTitle   string
	liveWithTitle string
	liveNoTitle   string
	viewDetails   string
}

func completionLocaleCopy(lang string) completionCopyStrings {
	code := strings.ToLower(strings.TrimSpace(lang))
	if idx := strings.IndexAny(code, "-_"); idx > 0 {
		code = code[:idx]
	}
	switch code {
	case "en":
		return completionCopyStrings{
			doneWithTitle: "**%s** is complete and verified.\n\n",
			doneNoTitle:   "Work is complete and all results are verified.\n\n",
			liveWithTitle: "**%s** is complete, verified, and live in production.\n\n",
			liveNoTitle:   "Work is complete, verified, and live in production.\n\n",
			viewDetails:   "View work details",
		}
	case "es":
		return completionCopyStrings{
			doneWithTitle: "**%s** se ha completado y verificado.\n\n",
			doneNoTitle:   "El trabajo se ha completado y verificado.\n\n",
			liveWithTitle: "**%s** se ha completado, verificado y ya está activo en producción.\n\n",
			liveNoTitle:   "El trabajo se ha completado, verificado y ya está activo en producción.\n\n",
			viewDetails:   "Ver detalles del trabajo",
		}
	default:
		return completionCopyStrings{
			doneWithTitle: "Pekerjaan **%s** telah selesai dan diverifikasi.\n\n",
			doneNoTitle:   "Pekerjaan telah selesai dan seluruh hasil telah diverifikasi.\n\n",
			liveWithTitle: "Pekerjaan **%s** telah selesai, diverifikasi, dan kini sudah aktif berjalan di produksi.\n\n",
			liveNoTitle:   "Pekerjaan telah selesai, diverifikasi, dan kini sudah aktif berjalan di produksi.\n\n",
			viewDetails:   "Lihat rincian pekerjaan",
		}
	}
}

func formatPostInvestigationProposalForInbox(d *task.TaskDetailResponse) string {
	if d == nil {
		return ""
	}
	summary := strings.TrimSpace(d.Summary)
	title := strings.TrimSpace(d.Title)

	var sb strings.Builder
	if title != "" {
		sb.WriteString(fmt.Sprintf("Pekerjaan **%s** telah selesai dan diverifikasi.\n\n", title))
	} else {
		sb.WriteString("Pekerjaan analisis/investigasi telah selesai dan seluruh hasil telah diverifikasi.\n\n")
	}

	if summary != "" {
		sb.WriteString("### Ringkasan Hasil\n")
		sb.WriteString(summary)
		sb.WriteString("\n\n")
	}

	if deliverablesBlock := formatTaskCompletionDeliverables(task.TaskDeliverables(d), sb.String()); deliverablesBlock != "" {
		if summary == "" && !strings.Contains(sb.String(), "### Ringkasan Hasil") {
			sb.WriteString("### Ringkasan Hasil\n")
		}
		sb.WriteString(deliverablesBlock)
		sb.WriteString("\n\n")
	}

	if details := formatChatTechnicalDetails(d, true); details != "" {
		sb.WriteString(details)
		sb.WriteString("\n\n")
	}

	plan := generatePostInvestigationApprovalPlan(d)
	rawPlan, err := json.Marshal(plan)
	if err == nil {
		fenced := "```cuan-approval\n" + string(rawPlan) + "\n```"
		if parseInboxApprovalPlan(fenced) != nil {
			sb.WriteString("Berdasarkan temuan di atas, terdapat celah/langkah perbaikan yang perlu ditindaklanjuti untuk mencapai gol yang diharapkan. Berikut usulan rencana eksekusi perbaikannya:\n\n")
			sb.WriteString(fenced)
		}
	}

	if d.ID != "" {
		sb.WriteString(fmt.Sprintf("\n\n[Lihat rincian pekerjaan](%s)", taskWebPath(d.ProjectID, d.ID)))
	}
	return strings.TrimSpace(sb.String())
}

// chatTechnicalDetailsPayload is the structured contract for the collapsible
// technical details block in a task completion chat bubble. The web renderer
// formats every field, so commit ids, checks and file lists never have to be
// re-parsed from prose inside the bubble.
type chatTechnicalDetailsPayload struct {
	Commit string   `json:"commit,omitempty"`
	Checks []string `json:"checks,omitempty"`
	Files  []string `json:"files,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// Bounds for the chat-bubble technical details: the completion message
// shows a concise verdict (commit, a few checks/files, short note). Raw
// test logs and large diffstats stay in the task details view instead of
// being dumped into chat. The web parser applies matching caps so legacy
// oversized payloads already stored in chat cannot re-expand either.
const (
	maxChatDetailChecks = 5
	maxChatDetailFiles  = 8
	maxChatDetailLine   = 200 // runes per check/file line
	maxChatDetailNote   = 600 // runes for the verification note
)

func truncateChatDetailRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max-1]) + "…"
}

func chatDetailLines(raw string, limit int) []string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if raw == "" {
		return nil
	}
	lines := make([]string, 0, limit+1)
	omitted := 0
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if len(lines) >= limit {
			omitted++
			continue
		}
		lines = append(lines, truncateChatDetailRunes(line, maxChatDetailLine))
	}
	if omitted > 0 {
		lines = append(lines, fmt.Sprintf("… (+%d more in task details)", omitted))
	}
	return lines
}

// formatChatTechnicalDetails builds the collapsed technical details fence for
// completion messages from the task's structured evidence fields.
func formatChatTechnicalDetails(d *task.TaskDetailResponse, includeNote bool) string {
	if d == nil {
		return ""
	}
	checks := chatDetailLines(d.TestSummary, maxChatDetailChecks)
	for i, line := range checks {
		checks[i] = normalizeChatDetailCheckLine(line)
	}
	payload := chatTechnicalDetailsPayload{
		Commit: strings.TrimSpace(d.CommitSHA),
		Checks: checks,
		Files:  chatDetailLines(d.DiffSummary, maxChatDetailFiles),
	}
	if note := strings.TrimSpace(d.CompleteNote); includeNote && note != "" && note != strings.TrimSpace(d.Summary) {
		payload.Note = truncateChatDetailRunes(note, maxChatDetailNote)
	}
	if payload.Commit == "" && len(payload.Checks) == 0 && len(payload.Files) == 0 && payload.Note == "" {
		return ""
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return "```cuan-details\n" + string(raw) + "\n```"
}

// formatTaskCompletionDeliverables formats user-requested concrete outputs
// (e.g. published URLs, created links/IDs, key answers) into a clean bulleted
// list for the closing chat bubble, omitting items already present in visible text.
func formatTaskCompletionDeliverables(deliverables []string, existingVisibleText string) string {
	if len(deliverables) == 0 {
		return ""
	}
	lines := make([]string, 0, len(deliverables))
	seen := make(map[string]bool, len(deliverables))
	for _, raw := range deliverables {
		item := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
		if item == "" {
			continue
		}
		core := trimDeliverableBulletPrefix(item)
		if core == "" || seen[core] {
			continue
		}
		seen[core] = true
		if deliverableAlreadyVisible(core, existingVisibleText) {
			continue
		}
		if hasExplicitListPrefix(item) {
			lines = append(lines, item)
		} else {
			lines = append(lines, "- "+core)
		}
	}
	return strings.Join(lines, "\n")
}

func trimDeliverableBulletPrefix(item string) string {
	trimmed := strings.TrimSpace(item)
	for _, prefix := range []string{"- ", "* ", "• "} {
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		}
	}
	return trimmed
}

func hasExplicitListPrefix(item string) bool {
	trimmed := strings.TrimSpace(item)
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
		return true
	}
	i := 0
	for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && trimmed[i+1] == ' '
}

func normalizeChatDetailCheckLine(line string) string {
	switch strings.TrimSpace(line) {
	case "No supported project verifier was available; agent report evidence retained.":
		return "Tidak ada suite test otomatis pada proyek ini; hasil diverifikasi melalui pemeriksaan langsung."
	case "Lane 'ops' executed operational/read-only task without modifying git deployment branch.":
		return "Tugas operasional dijalankan tanpa mengubah branch deploy."
	default:
		return line
	}
}

func deliverableAlreadyVisible(core, existingVisibleText string) bool {
	if strings.TrimSpace(existingVisibleText) == "" {
		return false
	}
	if strings.Contains(existingVisibleText, core) {
		return true
	}
	urls := extractDeliverableURLs(core)
	shas := extractDeliverableCommitSHAs(core)
	if len(urls) == 0 && len(shas) == 0 {
		return false
	}
	for _, u := range urls {
		if !strings.Contains(existingVisibleText, u) {
			return false
		}
	}
	lowerExisting := strings.ToLower(existingVisibleText)
	for _, sha := range shas {
		if !strings.Contains(lowerExisting, sha) {
			return false
		}
	}
	if len(shas) > 0 {
		for _, label := range extractDeliverableNonSHALabels(core) {
			if !strings.Contains(lowerExisting, strings.ToLower(label)) {
				return false
			}
		}
	}
	return true
}

func extractDeliverableNonSHALabels(text string) []string {
	var labels []string
	for _, field := range strings.Fields(text) {
		cleaned := strings.Trim(field, `"'()[]<>.,;:`)
		if cleaned == "" || strings.HasPrefix(cleaned, "https://") || strings.HasPrefix(cleaned, "http://") {
			continue
		}
		if len(extractDeliverableCommitSHAs(cleaned)) > 0 {
			continue
		}
		labels = append(labels, cleaned)
	}
	return labels
}

func extractDeliverableCommitSHAs(text string) []string {
	var shas []string
	for _, field := range strings.Fields(text) {
		cleaned := strings.ToLower(strings.Trim(field, `"'()[]<>.,;:`))
		if len(cleaned) != 40 {
			continue
		}
		isHex := true
		for i := 0; i < len(cleaned); i++ {
			c := cleaned[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				isHex = false
				break
			}
		}
		if isHex {
			shas = append(shas, cleaned)
		}
	}
	return shas
}

func extractDeliverableURLs(text string) []string {
	fields := strings.Fields(text)
	var urls []string
	for _, field := range fields {
		cleaned := strings.Trim(field, `"'()[]<>.,;:`)
		if strings.HasPrefix(cleaned, "https://") || strings.HasPrefix(cleaned, "http://") {
			urls = append(urls, cleaned)
		}
	}
	return urls
}

func formatTaskCompletionForInbox(d *task.TaskDetailResponse, hasImages bool) string {
	return formatTaskCompletionForInboxWithOptions(d, hasImages, true)
}

func formatTaskCompletionForInboxWithOptions(d *task.TaskDetailResponse, hasImages bool, allowPostInvestigationProposal bool) string {
	if d == nil {
		return ""
	}
	summary := strings.TrimSpace(d.Summary)
	if isDevNullShipLogTask(d.Title, summary) {
		return formatDevNullProposalForInbox(d, hasImages)
	}
	if parseInboxApprovalPlan(summary) != nil {
		out := summary
		if d.ID != "" && !strings.Contains(out, "/tasks/"+d.ID) {
			out += fmt.Sprintf("\n\n[Lihat rincian](%s)", taskWebPath(d.ProjectID, d.ID))
		}
		return strings.TrimSpace(out)
	}
	if allowPostInvestigationProposal && isPostInvestigationTaskWithGaps(d) {
		return formatPostInvestigationProposalForInbox(d)
	}

	var sb strings.Builder
	title := strings.TrimSpace(d.Title)
	liveInProd := (d.ExecutionCategory == "" || d.ExecutionCategory == task.ExecutionCategoryCode) &&
		(strings.Contains(d.CompleteNote, "telah diverifikasi aktif pada rilis live") || strings.Contains(d.CompleteNote, "Perubahan telah berhasil diterapkan"))
	if title != "" {
		if liveInProd {
			sb.WriteString(fmt.Sprintf("Pekerjaan **%s** telah selesai, diverifikasi, dan kini sudah aktif berjalan di produksi.\n\n", title))
		} else {
			sb.WriteString(fmt.Sprintf("Pekerjaan **%s** telah selesai dan diverifikasi.\n\n", title))
		}
	} else {
		if liveInProd {
			sb.WriteString("Pekerjaan telah selesai, diverifikasi, dan kini sudah aktif berjalan di produksi.\n\n")
		} else {
			sb.WriteString("Pekerjaan telah selesai dan seluruh hasil telah diverifikasi.\n\n")
		}
	}
	if summary != "" {
		sb.WriteString("### Ringkasan Hasil\n")
		sb.WriteString(summary)
		sb.WriteString("\n\n")
	}
	if deliverablesBlock := formatTaskCompletionDeliverables(task.TaskDeliverables(d), sb.String()); deliverablesBlock != "" {
		if summary == "" {
			sb.WriteString("### Ringkasan Hasil\n")
		}
		sb.WriteString(deliverablesBlock)
		sb.WriteString("\n\n")
	}
	if details := formatChatTechnicalDetails(d, true); details != "" {
		sb.WriteString(details)
		sb.WriteString("\n\n")
	}
	sb.WriteString(fmt.Sprintf("[Lihat rincian pekerjaan](%s)", taskWebPath(d.ProjectID, d.ID)))
	return strings.TrimSpace(sb.String())
}

// PostTaskCompletionMessage delivers a closing delivery summary and verification note
// to the associated chat room when a task transitions to 'done' (closing the communication loop).
func (s *Server) PostTaskCompletionMessage(ctx context.Context, t *task.Task) error {
	if ctx != nil && ctx.Value(taskReviewCompletionKey{}) != nil {
		reviewRoom, _ := ctx.Value(taskReviewRoomIDKey{}).(string)
		if reviewRoom == "" || t == nil || t.SourceRoomID == reviewRoom {
			// Post-verify review in inbox is actively handling this task completion
			// and will emit the unified confirmation message. Avoid duplicate emitter.
			return nil
		}
	}
	if s.projectStudioRepo == nil || t == nil || t.SourceRoomID == "" || t.Status != task.TaskStatusDone {
		return nil
	}
	if ctx == nil || ctx.Value(postDoneFallbackKey{}) == nil {
		if active, completed := s.postDoneRequestStatus(ctx, t.SourceRoomID, t.ID); active || completed {
			return nil
		}
	}

	msgID := delegationMessageID("task-completed-closing:" + t.ID)

	// Idempotency: avoid creating duplicate message if this task's closing note already exists
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, msgID); err == nil && existing != nil {
		return nil
	}

	// Single-bubble idempotency: avoid inserting duplicate message if already present in room
	var roomMsgs []db.ProjectMessage
	if msgs, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, t.SourceRoomID); err == nil && len(msgs) > 0 {
		roomMsgs = msgs
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].ID == msgID || isTaskCompletionChatMessage(msgs[i].Content, t.ID) {
				return nil
			}
		}
	}

	var detail *task.TaskDetailResponse
	if s.taskSvc != nil {
		detail, _ = s.taskSvc.GetTaskDetail(ctx, t.ID)
	}
	if detail == nil {
		detail = &task.TaskDetailResponse{Task: *t}
	}
	imageIDs := s.taskDeliveredImageAttachmentIDs(ctx, t, detail)
	var content string
	savedDraft := s.customerTaskSavedDraft(detail)
	if s.isCustomerRoom(ctx, t.SourceRoomID) && (savedDraft != "" || s.isConfirmedCustomerRoom(ctx, t.SourceRoomID)) {
		content = encodeAttachmentMessage(acceptedCustomerTaskResult(detail, detail.Summary, savedDraft), imageIDs)
	} else {
		allowProposal := !hasExistingFollowupProposalInMessages(roomMsgs, detail)
		content = encodeAttachmentMessage(formatTaskCompletionForInboxWithOptions(detail, len(imageIDs) > 0, allowProposal), imageIDs)
	}

	authorID := "agent_cuan"
	authorName := "@cuan"
	if t.AssignedAgent != "" {
		authorID = t.AssignedAgent
		if s.agentRepo != nil {
			if ag, err := s.runtimeAgent(ctx, t.AssignedAgent); err == nil && ag != nil && ag.Name != "" {
				authorName = ag.Name
			}
		}
	}

	now := time.Now().UTC()
	var replyTo *string
	if t.SourceMessageID != "" {
		replyTo = &t.SourceMessageID
	}

	msg := &db.ProjectMessage{
		ID:         msgID,
		RoomID:     t.SourceRoomID,
		AuthorType: "agent",
		AuthorID:   authorID,
		AuthorName: authorName,
		Content:    content,
		ReplyToID:  replyTo,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	err := s.projectStudioRepo.CreateMessage(ctx, msg)
	if err == nil || errors.Is(err, db.ErrDuplicateMessage) {
		s.publishInbox(t.SourceRoomID)
		if s.roomEventBroker != nil {
			s.roomEventBroker.Broadcast(t.SourceRoomID, "message.created", msg.ToDTO())
		}
		return nil
	}
	return err
}

func isHeldPublicationChatMessage(content string) bool {
	return isPublicationGapFinding(strings.ToLower(content))
}

func isTaskCompletionChatMessage(content, taskID string) bool {
	if taskID == "" || !strings.Contains(content, "/tasks/"+taskID) {
		return false
	}
	if isHeldPublicationChatMessage(content) {
		return false
	}
	// A marker has to be completion language. An approval card or reply draft
	// that merely references the task (previously matched via "cuan-approval")
	// is still actionable work in progress, not evidence that a completion
	// bubble already exists: treating it as one suppressed the real completion
	// message for the rest of the room history window (production msg_36036dc9
	// finished with no completion bubble because a stale card from an earlier
	// revise cycle sat in the last ten messages).
	for _, marker := range []string{
		"Hasil pekerjaan memenuhi kriteria",
		"Pekerjaan ditandai selesai",
		"Pekerjaan telah diselesaikan",
		"Pekerjaan telah selesai",
		"sudah selesai dan diverifikasi",
		"telah selesai dan diverifikasi",
		"telah selesai, diverifikasi",
		"sudah aktif berjalan di produksi",
		"sudah diterima",
		"Draf balasan untuk pengunjung",
		"Customer reply draft",
		"```cuan-customer-reply",
		"```cuan-details",
	} {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}
