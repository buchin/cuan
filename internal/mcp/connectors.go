package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Built-in Connector: Google Sheets
// ============================================================================

const (
	AppGoogleSheetsID         = "google_sheets"
	SkillGoogleSheetsSyncID   = "google_sheets_sync"
	AppGoogleDriveID          = "google_drive"
	SkillGoogleDriveSyncID    = "google_drive_sync"
	AppGoogleTasksID          = "google_tasks"
	SkillGoogleTasksSyncID    = "google_tasks_sync"
	AppGoogleGmailID          = "google_gmail"
	SkillGoogleGmailSyncID    = "google_gmail_sync"
	AppGoogleCalendarID       = "google_calendar"
	SkillGoogleCalendarSyncID = "google_calendar_sync"
	AppGoogleDocsID           = "google_docs"
	SkillGoogleDocsSyncID     = "google_docs_sync"
	AppGoogleChatID           = "google_chat"
	SkillGoogleChatSyncID     = "google_chat_sync"
	AppGoogleSlidesID         = "google_slides"
	SkillGoogleSlidesSyncID   = "google_slides_sync"
	AppGooglePeopleID         = "google_people"
	SkillGooglePeopleSyncID   = "google_people_sync"
)

func IsGoogleWorkspaceAppID(id string) bool {
	switch id {
	case AppGoogleSheetsID, AppGoogleDriveID, AppGoogleTasksID, AppGoogleGmailID, AppGoogleCalendarID, AppGoogleDocsID, AppGoogleChatID, AppGoogleSlidesID, AppGooglePeopleID:
		return true
	default:
		return false
	}
}

func GoogleWorkspaceSkillID(id string) string {
	switch id {
	case AppGoogleSheetsID:
		return SkillGoogleSheetsSyncID
	case AppGoogleDriveID:
		return SkillGoogleDriveSyncID
	case AppGoogleTasksID:
		return SkillGoogleTasksSyncID
	case AppGoogleGmailID:
		return SkillGoogleGmailSyncID
	case AppGoogleCalendarID:
		return SkillGoogleCalendarSyncID
	case AppGoogleDocsID:
		return SkillGoogleDocsSyncID
	case AppGoogleChatID:
		return SkillGoogleChatSyncID
	case AppGoogleSlidesID:
		return SkillGoogleSlidesSyncID
	case AppGooglePeopleID:
		return SkillGooglePeopleSyncID
	default:
		return "skill_" + id
	}
}

// NewGoogleSheetsApp creates the default App representation for Google Sheets.
func NewGoogleSheetsApp() *App {
	return &App{
		ID:                  AppGoogleSheetsID,
		Name:                "Google Sheets",
		Description:         "Hubungkan akun Google untuk memberi Cuan akses ke tool Google Sheets yang tersedia.",
		Icon:                "sheet",
		Category:            "productivity",
		Status:              "disconnected",
		Capabilities:        []string{},
		ConnectionSupported: true,
	}
}

// NewGoogleDriveApp creates the default App representation for Google Drive.
func NewGoogleDriveApp() *App {
	return &App{
		ID:                  AppGoogleDriveID,
		Name:                "Google Drive",
		Description:         "Hubungkan akun Google untuk memberi Cuan akses ke file Google Drive yang tersedia.",
		Icon:                "drive",
		Category:            "productivity",
		Status:              "disconnected",
		Capabilities:        []string{},
		ConnectionSupported: true,
	}
}

// NewGoogleTasksApp creates the default App representation for Google Tasks.
func NewGoogleTasksApp() *App {
	return &App{
		ID:                  AppGoogleTasksID,
		Name:                "Google Tasks",
		Description:         "Hubungkan akun Google untuk membantu mengelola daftar tugas dan tindak lanjut.",
		Icon:                "tasks",
		Category:            "productivity",
		Status:              "disconnected",
		Capabilities:        []string{},
		ConnectionSupported: true,
	}
}

// NewGoogleGmailApp creates the default App representation for Gmail.
func NewGoogleGmailApp() *App {
	return &App{
		ID:                  AppGoogleGmailID,
		Name:                "Gmail",
		Description:         "Hubungkan Gmail untuk mencari email dan menyiapkan draft balasan untuk ditinjau.",
		Icon:                "mail",
		Category:            "productivity",
		Status:              "disconnected",
		Capabilities:        []string{},
		ConnectionSupported: true,
	}
}

// NewGoogleCalendarApp creates the default App representation for Google Calendar.
func NewGoogleCalendarApp() *App {
	return &App{
		ID:                  AppGoogleCalendarID,
		Name:                "Google Calendar",
		Description:         "Hubungkan Google Calendar untuk melihat jadwal dan mengelola acara.",
		Icon:                "calendar",
		Category:            "productivity",
		Status:              "disconnected",
		Capabilities:        []string{},
		ConnectionSupported: true,
	}
}

// NewGoogleDocsApp creates the default App representation for Google Docs.
func NewGoogleDocsApp() *App {
	return &App{
		ID: AppGoogleDocsID, Name: "Google Docs",
		Description: "Hubungkan akun Google untuk membaca dan memperbarui dokumen yang Anda pilih.",
		Icon:        "file-text", Category: "productivity", Status: "disconnected",
		Capabilities: []string{}, ConnectionSupported: true,
	}
}

// NewGoogleChatApp creates the default App representation for Google Chat.
func NewGoogleChatApp() *App {
	return &App{
		ID: AppGoogleChatID, Name: "Google Chat",
		Description: "Hubungkan Google Chat untuk mencari percakapan dan membaca pesan.",
		Icon:        "message-square", Category: "productivity", Status: "disconnected",
		Capabilities: []string{}, ConnectionSupported: true,
	}
}

// NewGoogleSlidesApp creates the default App representation for Google Slides.
func NewGoogleSlidesApp() *App {
	return &App{
		ID: AppGoogleSlidesID, Name: "Google Slides",
		Description: "Hubungkan Google Slides untuk membaca dan memperbarui presentasi.",
		Icon:        "presentation", Category: "productivity", Status: "disconnected",
		Capabilities: []string{}, ConnectionSupported: true,
	}
}

// NewGooglePeopleApp creates the default App representation for Google Contacts.
func NewGooglePeopleApp() *App {
	return &App{
		ID: AppGooglePeopleID, Name: "Google Contacts",
		Description: "Hubungkan Google Contacts untuk mencari kontak dan direktori organisasi.",
		Icon:        "users", Category: "productivity", Status: "disconnected",
		Capabilities: []string{}, ConnectionSupported: true,
	}
}

// ============================================================================
// Built-in Skill: Vision Receipt Extractor
// ============================================================================

const (
	SkillVisionReceiptExtractorID = "vision_receipt_extractor"
)

// NewVisionReceiptExtractorSkill creates the Skill representation for Receipt Extraction.
func NewVisionReceiptExtractorSkill() *Skill {
	now := time.Now()
	return &Skill{
		ID:          SkillVisionReceiptExtractorID,
		Name:        "Vision Receipt Extractor",
		Description: "Ekstraksi data terstruktur dari teks struk atau hasil OCR. Pemrosesan gambar langsung belum tersedia.",
		Icon:        "receipt",
		Category:    "vision",
		Enabled:     true,
		Tools: []string{
			"vision_extract_receipt",
		},
		BoundAgents: []string{"agent_cuan"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// VisionExtractReceiptHandler parses receipt or OCR text into structured JSON.
func VisionExtractReceiptHandler() ToolHandler {
	return func(ctx context.Context, args map[string]any) (*ToolCallResponse, error) {
		if img, ok := args["image_url"].(string); ok && img != "" {
			return receiptExtractionUnavailable("Image OCR is not implemented; provide receipt_text or OCR text instead.")
		}
		if img, ok := args["image_base64"].(string); ok && img != "" {
			return receiptExtractionUnavailable("Image OCR is not implemented; provide receipt_text or OCR text instead.")
		}
		rawInput := ""
		if txt, ok := args["receipt_text"].(string); ok && txt != "" {
			rawInput = txt
		} else if content, ok := args["content"].(string); ok && content != "" {
			rawInput = content
		}
		if strings.TrimSpace(rawInput) == "" {
			return receiptExtractionUnavailable("No receipt or OCR text was provided.")
		}

		extraction := ParseReceiptData(rawInput)

		outputBytes, err := json.MarshalIndent(extraction, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("failed to encode receipt extraction: %w", err)
		}

		return &ToolCallResponse{
			IsError: false,
			Content: []ToolContent{
				{
					Type: "text",
					Text: string(outputBytes),
				},
			},
		}, nil
	}
}

func receiptExtractionUnavailable(message string) (*ToolCallResponse, error) {
	err := errors.New(message)
	return &ToolCallResponse{
		IsError: true,
		Content: []ToolContent{{Type: "text", Text: message}},
	}, err
}

var knownMerchants = []string{
	"Indomaret", "Alfamart", "Superindo", "Hypermart", "Transmart",
	"Starbucks", "Kopi Kenangan", "Janji Jiwa", "Fore Coffee",
	"Pertamina", "SPBU", "Shell", "BP-AKR",
	"Toko Sumber Rejeki", "RM Padang Sederhana", "Restoran Sederhana",
	"Apotek Kimia Farma", "Apotek K-24", "Gramedia", "Ace Hardware",
	"Warung Bu Kris", "Bakso Solo", "Soto Betawi H. Mamat",
}

var dateRegex = regexp.MustCompile(`(?i)\b(\d{4}[-/.]\d{1,2}[-/.]\d{1,2}|\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4})\b`)
var totalRegex = regexp.MustCompile(`(?i)(?:total|grand\s*total|jumlah|tagihan|bayar|subtotal)[^\d\n]*[rp\s$]*([0-9.,]+)`)
var itemLineRegex = regexp.MustCompile(`(?i)(?:^|\n)\s*(\d+x|\d+\s+)?([a-zA-Z0-9\s\.\-]{3,30}?)\s+[@\s]*([0-9.,]{3,12})`)

// ParseReceiptData inspects the input text and extracts structured receipt data.
func ParseReceiptData(input string) *ReceiptExtraction {
	extraction := &ReceiptExtraction{
		Merchant:    "Toko / Merchant Umum",
		Date:        "",
		TotalAmount: 0,
		Currency:    "IDR",
		Items:       make([]ReceiptItem, 0),
		Category:    "Belanja Operasional",
		Confidence:  0.75,
		RawText:     input,
	}

	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return extraction
	}

	lines := strings.Split(trimmed, "\n")

	// 1. Merchant Detection
	foundMerchant := false
	lowerInput := strings.ToLower(trimmed)
	for _, m := range knownMerchants {
		if strings.Contains(lowerInput, strings.ToLower(m)) {
			extraction.Merchant = m
			foundMerchant = true
			break
		}
	}
	if !foundMerchant && len(lines) > 0 {
		for _, l := range lines {
			cl := strings.TrimSpace(l)
			if cl != "" && !strings.Contains(strings.ToLower(cl), "struk") &&
				!strings.Contains(strings.ToLower(cl), "receipt") &&
				!strings.Contains(strings.ToLower(cl), "nota") {
				extraction.Merchant = cl
				foundMerchant = true
				break
			}
		}
	}

	// 2. Date Detection
	if match := dateRegex.FindStringSubmatch(trimmed); len(match) > 1 {
		rawDate := match[1]
		extraction.Date = normalizeDateString(rawDate)
	}

	// 3. Total Amount Detection
	if match := totalRegex.FindStringSubmatch(trimmed); len(match) > 1 {
		amtStr := cleanAmountString(match[1])
		if val, err := strconv.ParseFloat(amtStr, 64); err == nil && val > 0 {
			extraction.TotalAmount = val
		}
	}

	// 4. Currency Detection
	if strings.Contains(trimmed, "$") || strings.Contains(lowerInput, "usd") {
		extraction.Currency = "USD"
	} else {
		extraction.Currency = "IDR"
	}

	// 5. Items Extraction
	matches := itemLineRegex.FindAllStringSubmatch(trimmed, -1)
	for _, m := range matches {
		if len(m) >= 4 {
			qty := 1.0
			qtyStr := strings.TrimSuffix(strings.TrimSpace(m[1]), "x")
			if q, err := strconv.ParseFloat(qtyStr, 64); err == nil && q > 0 {
				qty = q
			}

			itemName := strings.TrimSpace(m[2])
			if strings.EqualFold(itemName, "total") || strings.EqualFold(itemName, "subtotal") || strings.EqualFold(itemName, "tunai") {
				continue
			}

			priceStr := cleanAmountString(m[3])
			if p, err := strconv.ParseFloat(priceStr, 64); err == nil && p > 0 {
				extraction.Items = append(extraction.Items, ReceiptItem{
					Name:     itemName,
					Quantity: qty,
					Price:    p,
					Total:    qty * p,
				})
			}
		}
	}

	if extraction.TotalAmount == 0 && len(extraction.Items) > 0 {
		var sum float64
		for _, item := range extraction.Items {
			sum += item.Total
		}
		extraction.TotalAmount = sum
	}

	// 6. Category Classification
	extraction.Category = classifyReceiptCategory(extraction.Merchant, lowerInput)

	// 7. Confidence Score
	score := 0.60
	if foundMerchant {
		score += 0.15
	}
	if extraction.TotalAmount > 0 {
		score += 0.15
	}
	if len(extraction.Items) > 0 {
		score += 0.08
	}
	if score > 0.98 {
		score = 0.98
	}
	extraction.Confidence = score

	return extraction
}

func normalizeDateString(raw string) string {
	raw = strings.ReplaceAll(raw, "/", "-")
	raw = strings.ReplaceAll(raw, ".", "-")
	parts := strings.Split(raw, "-")
	if len(parts) == 3 {
		// If format is DD-MM-YYYY
		if len(parts[0]) <= 2 && len(parts[2]) == 4 {
			return fmt.Sprintf("%s-%02s-%02s", parts[2], parts[1], parts[0])
		}
		// If format is YYYY-MM-DD
		if len(parts[0]) == 4 {
			return fmt.Sprintf("%s-%02s-%02s", parts[0], parts[1], parts[2])
		}
	}
	return raw
}

func cleanAmountString(raw string) string {
	// Strip spaces, Rp, IDR
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "Rp")
	cleaned = strings.TrimPrefix(cleaned, "rp")
	cleaned = strings.TrimPrefix(cleaned, "IDR")
	cleaned = strings.TrimPrefix(cleaned, "$")
	cleaned = strings.TrimSpace(cleaned)

	// In Indonesian formatting, '.' is a thousand separator, e.g. 173.000 or 173.000,00
	if strings.Contains(cleaned, ",") && strings.Contains(cleaned, ".") {
		cleaned = strings.ReplaceAll(cleaned, ".", "")
		cleaned = strings.ReplaceAll(cleaned, ",", ".")
	} else if strings.Contains(cleaned, ".") {
		parts := strings.Split(cleaned, ".")
		if len(parts) > 1 && len(parts[len(parts)-1]) == 3 {
			// Thousand separator
			cleaned = strings.ReplaceAll(cleaned, ".", "")
		}
	} else if strings.Contains(cleaned, ",") {
		parts := strings.Split(cleaned, ",")
		if len(parts) > 1 && len(parts[len(parts)-1]) == 3 {
			// Thousand separator written with comma
			cleaned = strings.ReplaceAll(cleaned, ",", "")
		} else {
			cleaned = strings.ReplaceAll(cleaned, ",", ".")
		}
	}

	return cleaned
}

func classifyReceiptCategory(merchant, fullText string) string {
	combined := strings.ToLower(merchant + " " + fullText)

	if strings.Contains(combined, "spbu") || strings.Contains(combined, "pertamina") ||
		strings.Contains(combined, "shell") || strings.Contains(combined, "bensin") ||
		strings.Contains(combined, "solar") || strings.Contains(combined, "parkir") ||
		strings.Contains(combined, "tol") {
		return "Transportasi"
	}

	if strings.Contains(combined, "kopi") || strings.Contains(combined, "cafe") ||
		strings.Contains(combined, "resto") || strings.Contains(combined, "warung") ||
		strings.Contains(combined, "makan") || strings.Contains(combined, "bakso") ||
		strings.Contains(combined, "soto") || strings.Contains(combined, "padang") {
		return "Konsumsi"
	}

	if strings.Contains(combined, "pln") || strings.Contains(combined, "listrik") ||
		strings.Contains(combined, "pdam") || strings.Contains(combined, "air") ||
		strings.Contains(combined, "telkom") || strings.Contains(combined, "indihome") ||
		strings.Contains(combined, "pulsa") || strings.Contains(combined, "paket data") {
		return "Utilitas"
	}

	if strings.Contains(combined, "bahan") || strings.Contains(combined, "tepung") ||
		strings.Contains(combined, "kain") || strings.Contains(combined, "plastik") ||
		strings.Contains(combined, "kardus") || strings.Contains(combined, "packaging") {
		return "Bahan Baku"
	}

	if strings.Contains(combined, "printer") || strings.Contains(combined, "laptop") ||
		strings.Contains(combined, "hardware") || strings.Contains(combined, "meja") ||
		strings.Contains(combined, "kursi") || strings.Contains(combined, "alat") {
		return "Peralatan"
	}

	if strings.Contains(combined, "indomaret") || strings.Contains(combined, "alfamart") ||
		strings.Contains(combined, "superindo") || strings.Contains(combined, "hypermart") {
		return "Belanja Operasional"
	}

	return "Belanja Operasional"
}
