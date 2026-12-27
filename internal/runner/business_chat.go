package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/buchin/cuan/internal/task"
)

// BusinessChatNotifier defines the contract for sending proactive zero-jargon business messages.
type BusinessChatNotifier interface {
	SendTaskCompletedBusinessMessage(ctx context.Context, roomID, taskID, title, summary string) error
	SendTaskReviewBusinessMessage(ctx context.Context, roomID, taskID, title, summary string, gaps []string, attemptNumber int) error
}

// ProjectAwareNotifier extends BusinessChatNotifier with dynamic project domain awareness.
type ProjectAwareNotifier interface {
	BusinessChatNotifier
	SendTaskCompletedBusinessMessageWithContext(ctx context.Context, roomID, taskID, projectID, title, summary, projectName string) error
	SendTaskReviewBusinessMessageWithContext(ctx context.Context, roomID, taskID, projectID, title, summary, projectName string, gaps []string, attemptNumber int) error
}

// TaskReviewEnvelope represents a structured dual-channel output envelope for task reviews.
type TaskReviewEnvelope struct {
	Summary        string `json:"summary"`
	Draft          string `json:"draft"`
	Evidence       string `json:"evidence"`
	RequiresDeploy bool   `json:"requires_deploy"`
}

// ToJSON serializes the TaskReviewEnvelope to JSON format.
func (e TaskReviewEnvelope) ToJSON() (string, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Technical and Scrum jargon terms that must be purged from user-facing shop messages.
var scrumJargonBlacklist = []string{
	"definition of done", "definition-of-done", "dod", "sprint review", "sprint planning",
	"scrum master", "scrum", "git commit", "pull request", "reconciler",
	"fast-forward", "worker daemon", "pty terminal", "bwrap", "cgroup",
	"attempt #", "attempt", "backlog", "in-flight", "sigterm", "sigkill",
	"heartbeat lost", "lease expired", "lease expiration",
}

var (
	attemptRegex   = regexp.MustCompile(`(?i)\battempt\s*(?:#?\s*\d+)?\b`)
	heartbeatRegex = regexp.MustCompile(`(?i)\b(?:runner\s+)?heartbeat\s+lost\b`)
	leaseRegex     = regexp.MustCompile(`(?i)\b(?:and\s+)?lease\s+expired\b`)
)

func firstProjectName(projectName ...string) string {
	if len(projectName) == 0 {
		return ""
	}
	return projectName[0]
}

func resolveContextName(projectName string) (string, bool) {
	name := strings.TrimSpace(projectName)
	if name != "" && !strings.EqualFold(name, "default") {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "toko") || strings.Contains(lower, "shop") || strings.Contains(lower, "store") {
			return "toko Anda", true
		}
		return name, false
	}
	return "toko Anda", true
}

// FormatBusinessFriendlyMessage transforms technical task completion into warm, zero-jargon business communication.
func FormatBusinessFriendlyMessage(title, summary string, projectName ...string) (string, []string) {
	cleanTitle := sanitizeJargon(title)
	cleanSummary := sanitizeJargon(summary)
	contextName, isShop := resolveContextName(firstProjectName(projectName...))

	if cleanTitle == "" {
		if isShop {
			cleanTitle = "Pembaruan Toko Online"
		} else {
			cleanTitle = fmt.Sprintf("Pembaruan %s", contextName)
		}
	}
	if cleanSummary == "" {
		if isShop {
			cleanSummary = "Pekerjaan telah selesai. Ringkasan hasil belum tersedia."
		} else {
			cleanSummary = "Pekerjaan telah selesai. Ringkasan hasil belum tersedia."
		}
	}

	// Completion reports stay within the agreed work; no generated marketing advice.
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Halo! Kabar baik untuk %s, pekerjaan berikut telah selesai:\n\n", contextName))
	sb.WriteString(fmt.Sprintf("**%s**\n%s\n\n", cleanTitle, cleanSummary))
	sb.WriteString("Jika hasilnya perlu disesuaikan, sampaikan revisinya di percakapan ini.")
	return sb.String(), nil
}

// FormatBusinessFriendlyReviewMessage formats a warm, transparent, zero-jargon business message
// when a task reaches the retry limit or needs human review/direction.
func FormatBusinessFriendlyReviewMessage(title, summary string, gaps []string, attemptNumber int, projectName ...string) (string, []string) {
	cleanTitle := sanitizeJargon(title)
	cleanSummary := sanitizeJargon(summary)
	contextName, isShop := resolveContextName(firstProjectName(projectName...))

	if cleanTitle == "" {
		if isShop {
			cleanTitle = "Pekerjaan Toko Online"
		} else {
			cleanTitle = fmt.Sprintf("Pekerjaan %s", contextName)
		}
	}
	if cleanSummary == "" {
		if isShop {
			cleanSummary = "Pekerjaan sistem telah kami proses dan memerlukan peninjauan lebih lanjut agar hasil akhirnya optimal untuk toko Anda."
		} else {
			cleanSummary = fmt.Sprintf("Pekerjaan sistem telah kami proses dan memerlukan peninjauan lebih lanjut agar hasil akhirnya optimal untuk %s.", contextName)
		}
	}

	followUpOptions := []string{
		"Beri arahan tambahan atau sesuaikan instruksi pekerjaan di obrolan ini agar kami dapat melanjutkannya.",
		"Tinjau perkembangan yang tersimpan di menu Tugas aplikasi Cuan dan putuskan langkah prioritas berikutnya.",
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Halo! Pembaruan penting untuk %s terkait pekerjaan:\n\n", contextName))
	sb.WriteString(fmt.Sprintf("**%s**\n", cleanTitle))
	sb.WriteString(fmt.Sprintf("%s\n\n", cleanSummary))

	if len(gaps) > 0 {
		sb.WriteString("**Catatan yang Memerlukan Perhatian:**\n")
		for i, gap := range gaps {
			cleanGap := sanitizeJargon(gap)
			if cleanGap != "" {
				sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, cleanGap))
			}
		}
		sb.WriteString("\n")
	}

	sb.WriteString("**Opsi Tindak Lanjut yang Dapat Anda Pilih:**\n")
	for i, opt := range followUpOptions {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, opt))
	}
	sb.WriteString("\nKami siap membantu melanjutkan kapan saja sesuai keputusan Anda!")

	return sb.String(), followUpOptions
}

// TaskReviewEnvelopeInput captures the inputs for BuildTaskReviewEnvelopeWithInput
// without positional variadic plumbing.
type TaskReviewEnvelopeInput struct {
	Title          string
	Summary        string
	Gaps           []string
	AttemptNumber  int
	RequiresDeploy bool
	Evidence       string
	ProjectName    string
}

// BuildTaskReviewEnvelopeWithInput creates a structured dual-channel output envelope for task review.
func BuildTaskReviewEnvelopeWithInput(in TaskReviewEnvelopeInput) TaskReviewEnvelope {
	cleanTitle := sanitizeJargon(in.Title)
	cleanSummary := sanitizeJargon(in.Summary)
	contextName, isShop := resolveContextName(in.ProjectName)

	operatorSummary := cleanSummary
	if operatorSummary == "" {
		if cleanTitle != "" {
			operatorSummary = fmt.Sprintf("Pekerjaan '%s' telah diproses dan memerlukan peninjauan operator.", cleanTitle)
		} else if isShop {
			operatorSummary = "Pekerjaan sistem telah diproses dan memerlukan peninjauan operator."
		} else {
			operatorSummary = fmt.Sprintf("Pekerjaan %s telah diproses dan memerlukan peninjauan operator.", contextName)
		}
	}

	var draftVisitorReply string
	if isShop {
		draftVisitorReply = "Halo! Terkait kebutuhan toko Anda, kami telah memeriksa perkembangannya dan menyiapkan langkah terbaik untuk Anda. Silakan beri tahu kami jika ada detail yang ingin disesuaikan."
	} else {
		draftVisitorReply = fmt.Sprintf("Halo! Terkait kebutuhan %s, kami telah memeriksa perkembangannya dan menyiapkan langkah terbaik untuk Anda. Silakan beri tahu kami jika ada detail yang ingin disesuaikan.", contextName)
	}

	if len(in.Gaps) > 0 {
		cleanGap := sanitizeJargon(in.Gaps[0])
		if cleanGap != "" {
			if isShop {
				draftVisitorReply = fmt.Sprintf("Halo! Terkait layanan toko Anda, kami sedang memvalidasi bagian: %s. Tim kami siap membantu memastikan semuanya berjalan optimal.", cleanGap)
			} else {
				draftVisitorReply = fmt.Sprintf("Halo! Terkait layanan %s, kami sedang memvalidasi bagian: %s. Tim kami siap membantu memastikan semuanya berjalan optimal.", contextName, cleanGap)
			}
		}
	}

	cleanEvidence := sanitizeJargon(in.Evidence)
	if cleanEvidence == "" {
		if len(in.Gaps) > 0 {
			var cleanedGaps []string
			for _, g := range in.Gaps {
				if cg := sanitizeJargon(g); cg != "" {
					cleanedGaps = append(cleanedGaps, cg)
				}
			}
			cleanEvidence = strings.Join(cleanedGaps, "; ")
		} else {
			cleanEvidence = "Bukti verifikasi belum disertakan."
		}
	}

	return TaskReviewEnvelope{
		Summary:        operatorSummary,
		Draft:          draftVisitorReply,
		Evidence:       cleanEvidence,
		RequiresDeploy: in.RequiresDeploy,
	}
}

// BuildTaskReviewEnvelope creates a structured dual-channel output envelope for task review.
func BuildTaskReviewEnvelope(title, summary string, gaps []string, attemptNumber int, requiresDeploy bool, evidence string, projectName ...string) TaskReviewEnvelope {
	return BuildTaskReviewEnvelopeWithInput(TaskReviewEnvelopeInput{
		Title:          title,
		Summary:        summary,
		Gaps:           gaps,
		AttemptNumber:  attemptNumber,
		RequiresDeploy: requiresDeploy,
		Evidence:       evidence,
		ProjectName:    firstProjectName(projectName...),
	})
}

// FormatTaskReviewEnvelopeJSON produces a formatted JSON string for the dual-channel envelope.
func FormatTaskReviewEnvelopeJSON(title, summary string, gaps []string, attemptNumber int, requiresDeploy bool, evidence string, projectName ...string) (string, error) {
	env := BuildTaskReviewEnvelope(title, summary, gaps, attemptNumber, requiresDeploy, evidence, projectName...)
	return env.ToJSON()
}

func sanitizeJargon(text string) string {
	cleaned := text
	cleaned = heartbeatRegex.ReplaceAllString(cleaned, "koneksi terputus")
	cleaned = leaseRegex.ReplaceAllString(cleaned, "waktu sesi habis")
	cleaned = attemptRegex.ReplaceAllString(cleaned, "")

	for _, jargon := range scrumJargonBlacklist {
		lower := strings.ToLower(cleaned)
		for {
			idx := strings.Index(lower, jargon)
			if idx == -1 {
				break
			}
			cleaned = cleaned[:idx] + cleaned[idx+len(jargon):]
			lower = strings.ToLower(cleaned)
		}
	}
	// Clean up double spaces or residual symbols
	cleaned = strings.ReplaceAll(cleaned, "  ", " ")
	cleaned = strings.TrimSpace(cleaned)
	return cleaned
}

func determineStrategicNextSteps(title, summary, projectName string) []string {
	combined := strings.ToLower(title + " " + summary)
	contextName, isShop := resolveContextName(projectName)

	switch {
	case strings.Contains(combined, "katalog") || strings.Contains(combined, "produk") || strings.Contains(combined, "catalog"):
		if isShop {
			return []string{
				"Periksa tampilan foto dan rincian harga produk di etalase toko Anda agar siap dipromosikan.",
				"Siapkan pesan siaran promosi singkat untuk menyapa pelanggan setia Anda melalui WhatsApp.",
			}
		}
		return []string{
			fmt.Sprintf("Periksa rincian katalog pada %s agar siap dipublikasikan.", contextName),
			fmt.Sprintf("Siapkan pesan pemberitahuan singkat untuk menyapa pengguna setia %s.", contextName),
		}
	case strings.Contains(combined, "promo") || strings.Contains(combined, "diskon") || strings.Contains(combined, "voucher"):
		if isShop {
			return []string{
				"Aktifkan kupon atau banner diskon di halaman depan toko agar langsung terlihat pengunjung.",
				"Buat postingan pengumuman promo di media sosial (Instagram/TikTok/Facebook) untuk mengundang pembeli baru.",
			}
		}
		return []string{
			fmt.Sprintf("Aktifkan fitur diskon atau banner promo di halaman depan %s.", contextName),
			fmt.Sprintf("Buat postingan pengumuman di media sosial untuk mengundang pengguna baru %s.", contextName),
		}
	case strings.Contains(combined, "pembayaran") || strings.Contains(combined, "payment") || strings.Contains(combined, "checkout"):
		if isShop {
			return []string{
				"Lakukan uji coba transaksi pembelian kecil untuk memastikan alur checkout pelanggan berjalan mulus.",
				"Pastikan nomor rekening atau instruksi QRIS toko sudah tertera dengan jelas di faktur pesanan.",
			}
		}
		return []string{
			fmt.Sprintf("Lakukan uji coba alur pembayaran pada %s untuk memastikan transaksi berjalan mulus.", contextName),
			fmt.Sprintf("Pastikan instruksi pembayaran %s sudah tertera dengan jelas.", contextName),
		}
	case task.ReportFormOf(title) == task.ReportFormTaskReport || task.ReportFormOf(summary) == task.ReportFormTaskReport:
		if isShop {
			return []string{
				"Tinjau tren produk paling diminati minggu ini untuk mempersiapkan stok barang lebih awal.",
				"Catat pelanggan paling loyal untuk diberikan apresiasi atau penawaran khusus.",
			}
		}
		return []string{
			fmt.Sprintf("Tinjau tren penggunaan dan performa paling aktif minggu ini pada %s.", contextName),
			fmt.Sprintf("Catat pengguna paling aktif pada %s untuk diberikan apresiasi atau peningkatan layanan.", contextName),
		}
	default:
		if isShop {
			return []string{
				"Tinjau tampilan dan fungsionalitas terbaru toko Anda secara langsung melalui browser atau smartphone.",
				"Bagikan kabar pembaruan layanan ini kepada pelanggan setia toko Anda untuk meningkatkan kepuasan belanja.",
			}
		}
		return []string{
			fmt.Sprintf("Tinjau tampilan dan fungsionalitas terbaru %s secara langsung melalui browser atau smartphone.", contextName),
			fmt.Sprintf("Bagikan kabar pembaruan layanan ini kepada pengguna setia %s untuk meningkatkan kepuasan layanan.", contextName),
		}
	}
}

// businessTaskLink is the runner-local equivalent of the server task web
// path: project tasks use /projects/:pid/tasks/:tid, room-only tasks open
// the Inbox work panel, and unknown scopes fall back to /projects. It never
// mints a new /tasks URL.
func businessTaskLink(roomID, projectID, taskID string) string {
	pid := strings.TrimSpace(projectID)
	if pid != "" {
		return "/projects/" + url.PathEscape(pid) + "/tasks/" + url.PathEscape(taskID)
	}
	room := strings.TrimSpace(roomID)
	if room != "" {
		return "/inbox/" + url.PathEscape(room) + "?work=" + url.QueryEscape(taskID)
	}
	return "/projects"
}

// DefaultBusinessChatNotifier sends business-friendly messages via a supplied sender callback.
type DefaultBusinessChatNotifier struct {
	Sender func(ctx context.Context, roomID, messageContent string) error
}

func NewDefaultBusinessChatNotifier(sender func(ctx context.Context, roomID, messageContent string) error) *DefaultBusinessChatNotifier {
	return &DefaultBusinessChatNotifier{
		Sender: sender,
	}
}

func (n *DefaultBusinessChatNotifier) SendTaskCompletedBusinessMessage(ctx context.Context, roomID, taskID, title, summary string) error {
	if n.Sender == nil || roomID == "" {
		return nil
	}
	content, _ := FormatBusinessFriendlyMessage(title, summary)
	taskLink := fmt.Sprintf("\n\n[Lihat rincian pekerjaan](%s)", businessTaskLink(roomID, "", taskID))
	return n.Sender(ctx, roomID, content+taskLink)
}

func (n *DefaultBusinessChatNotifier) SendTaskCompletedBusinessMessageWithContext(ctx context.Context, roomID, taskID, projectID, title, summary, projectName string) error {
	if n.Sender == nil || roomID == "" {
		return nil
	}
	content, _ := FormatBusinessFriendlyMessage(title, summary, projectName)
	taskLink := fmt.Sprintf("\n\n[Lihat rincian pekerjaan](%s)", businessTaskLink(roomID, projectID, taskID))
	return n.Sender(ctx, roomID, content+taskLink)
}

func (n *DefaultBusinessChatNotifier) SendTaskReviewBusinessMessage(ctx context.Context, roomID, taskID, title, summary string, gaps []string, attemptNumber int) error {
	if n.Sender == nil || roomID == "" {
		return nil
	}
	content, _ := FormatBusinessFriendlyReviewMessage(title, summary, gaps, attemptNumber)
	taskLink := fmt.Sprintf("\n\n[Tinjau rincian pekerjaan](%s)", businessTaskLink(roomID, "", taskID))
	return n.Sender(ctx, roomID, content+taskLink)
}

func (n *DefaultBusinessChatNotifier) SendTaskReviewBusinessMessageWithContext(ctx context.Context, roomID, taskID, projectID, title, summary, projectName string, gaps []string, attemptNumber int) error {
	if n.Sender == nil || roomID == "" {
		return nil
	}
	content, _ := FormatBusinessFriendlyReviewMessage(title, summary, gaps, attemptNumber, projectName)
	taskLink := fmt.Sprintf("\n\n[Tinjau rincian pekerjaan](%s)", businessTaskLink(roomID, projectID, taskID))
	return n.Sender(ctx, roomID, content+taskLink)
}
