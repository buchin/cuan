package taste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"net/http"

	"github.com/buchin/cuan/internal/db"
)

// Service owns owner-scoped Taste preferences, candidates, reflection, grounding, and HTTP handlers.
type Service struct {
	Store                   *Store
	ProjectStudioRepo       db.ProjectStudioRepository
	MessageGrounding        *sync.Map
	AccountOwner            func(http.ResponseWriter, *http.Request) string
	OperatorPreferenceText  func(string) string
	DecodeRegenerateReplyID func(string) string
	DurablePreferenceCue    func(string) bool
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// TasteCategory denotes the layer of agent taste preference.
type TasteCategory string

const (
	// TasteCategoryBrand represents Brand/Product voice, tone, style, and messaging guidelines.
	TasteCategoryBrand TasteCategory = "brand"
	// TasteCategoryTechnical represents tech stack conventions, runtime constraints, and operational safety.
	TasteCategoryTechnical TasteCategory = "technical"

	// MaxTasteItemsPerCategory limits context memory size per layer to prevent prompt bloat and token overflow.
	MaxTasteItemsPerCategory = 15

	// MaxTasteCandidates sets the safe storage quota limit for suggested/pending candidates.
	MaxTasteCandidates = 30
)

// TasteCandidateStatus represents the review lifecycle state of a suggested taste candidate.
type TasteCandidateStatus string

const (
	// TasteCandidateStatusSuggested indicates a newly extracted preference awaiting user review.
	TasteCandidateStatusSuggested TasteCandidateStatus = "suggested"
	// TasteCandidateStatusPending is an alias for suggested.
	TasteCandidateStatusPending TasteCandidateStatus = "pending"
	// TasteCandidateStatusAccepted indicates user approved candidate and promoted it to active TasteItem.
	TasteCandidateStatusAccepted TasteCandidateStatus = "accepted"
	// TasteCandidateStatusDismissed indicates user rejected/ignored candidate.
	TasteCandidateStatusDismissed TasteCandidateStatus = "dismissed"
)

// ErrTasteItemNotFound is returned when an item cannot be found in the taste store.
var ErrTasteItemNotFound = errors.New("taste item not found")

// ErrTasteCandidateNotFound is returned when a candidate cannot be found in the taste store.
var ErrTasteCandidateNotFound = errors.New("taste candidate not found")

// ErrTasteCandidateAlreadyExists is returned when an identical candidate already exists.
var ErrTasteCandidateAlreadyExists = errors.New("taste candidate already exists")

// TasteCandidate represents an unconfirmed preference candidate extracted from user interactions.
type TasteCandidate struct {
	ID            string    `json:"id"`
	Category      string    `json:"category"` // "brand" or "technical"
	Topic         string    `json:"topic,omitempty"`
	Text          string    `json:"text"`
	Content       string    `json:"content,omitempty"`
	SourceSnippet string    `json:"source_snippet,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	Rationale     string    `json:"rationale,omitempty"`
	Status        string    `json:"status"`     // "suggested", "accepted", "dismissed"
	Confidence    float64   `json:"confidence"` // 0.0 - 1.0
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CandidateTaste is an alias for TasteCandidate
type CandidateTaste = TasteCandidate

// TasteItem represents a discrete taste preference memory point.
type TasteItem struct {
	ID             string     `json:"id"`
	Category       string     `json:"category"`
	Topic          string     `json:"topic,omitempty"`
	Content        string     `json:"content"`
	AutoApproved   bool       `json:"auto_approved"`
	AutoApprovedAt *time.Time `json:"auto_approved_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// TasteProfile aggregates active taste preferences across Brand and Technical layers.
type TasteProfile struct {
	Items          []TasteItem `json:"items"`
	BrandItems     []TasteItem `json:"brand_items"`
	TechnicalItems []TasteItem `json:"technical_items"`
	Total          int         `json:"total"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

// TasteConfig stores configurable auto-approval settings per owner.
type TasteConfig struct {
	AutoApproveEnabled   bool    `json:"auto_approve_enabled"`
	AutoApproveThreshold float64 `json:"auto_approve_threshold"`
}

// defaultTasteConfig returns default auto-approval configuration.
func defaultTasteConfig() TasteConfig {
	return TasteConfig{
		AutoApproveEnabled:   true,
		AutoApproveThreshold: 0.80,
	}
}

// TasteQuotaCategory provides capacity metrics for a specific taste category.
type TasteQuotaCategory struct {
	Used           int     `json:"used"`
	Max            int     `json:"max"`
	Percentage     float64 `json:"percentage"`
	CanAutoApprove bool    `json:"can_auto_approve"`
}

// TasteQuotaResponse aggregates quota metrics and auto-approval state across all categories.
type TasteQuotaResponse struct {
	Brand                TasteQuotaCategory            `json:"brand"`
	Technical            TasteQuotaCategory            `json:"technical"`
	Categories           map[string]TasteQuotaCategory `json:"categories"`
	TotalUsed            int                           `json:"total_used"`
	TotalMax             int                           `json:"total_max"`
	AutoApproveEnabled   bool                          `json:"auto_approve_enabled"`
	AutoApproveThreshold float64                       `json:"auto_approve_threshold"`
}

type Store struct {
	sync.RWMutex
	profiles             map[string][]TasteItem
	candidates           map[string][]TasteCandidate
	configs              map[string]TasteConfig
	ownerPreferencesPath func(string) (string, error)
}

var ownerPrefsPathResolver func(string) (string, error)

func NewStore(ownerPrefsPath ...func(string) (string, error)) *Store {
	s := &Store{
		profiles:   make(map[string][]TasteItem),
		candidates: make(map[string][]TasteCandidate),
		configs:    make(map[string]TasteConfig),
	}
	if len(ownerPrefsPath) > 0 && ownerPrefsPath[0] != nil {
		ownerPrefsPathResolver = ownerPrefsPath[0]
		s.ownerPreferencesPath = ownerPrefsPath[0]
	}
	return s
}

func resolveOwnerPrefsPath(owner string) (string, error) {
	if ownerPrefsPathResolver == nil {
		return "", errors.New("owner preferences path resolver not configured")
	}
	return ownerPrefsPathResolver(owner)
}

// normalizeCategory normalizes and validates user input for taste categories.
func NormalizeCategory(cat string) (string, error) { return normalizeCategory(cat) }

func normalizeCategory(cat string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(cat))
	switch trimmed {
	case "brand", "product", "brand_product", "brand/product", "brand/product taste":
		return string(TasteCategoryBrand), nil
	case "technical", "tech", "technical taste":
		return string(TasteCategoryTechnical), nil
	default:
		return "", fmt.Errorf("Kategori tidak valid: gunakan 'brand' (Brand/Product) atau 'technical' (Technical)")
	}
}

// defaultTasteItems returns clean initial/default preference templates for new profiles or reset.
func defaultTasteItems() []TasteItem {
	now := time.Now().UTC()
	return []TasteItem{
		{
			ID:        "default-brand-tone",
			Category:  string(TasteCategoryBrand),
			Topic:     "Gaya Bahasa & Tone of Voice",
			Content:   "Gunakan bahasa Indonesia yang profesional, ramah, lugas, dan mudah dipahami oleh pengguna non-developer tanpa istilah teknis yang berbelit-belit.",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "default-brand-value",
			Category:  string(TasteCategoryBrand),
			Topic:     "Fokus Nilai Solutif",
			Content:   "Fokus pada solusi bisnis praktis, hasil yang dapat langsung dipakai, dan kejelasan alur kerja bagi kreator dan UMKM.",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "default-brand-action",
			Category:  string(TasteCategoryBrand),
			Topic:     "Komunikasi Terarah & Konkret",
			Content:   "Selalu sertakan langkah konkret atau opsi pilihan yang jelas dan terarah saat memberikan rekomendasi atau proposal.",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "default-tech-stack",
			Category:  string(TasteCategoryTechnical),
			Topic:     "Default Tech Stack",
			Content:   "Default stack: Go untuk backend, React + Vite + TypeScript + Tailwind/shadcn-ui untuk frontend web jika tidak ditentukan lain.",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "default-tech-verify",
			Category:  string(TasteCategoryTechnical),
			Topic:     "Targeted Verification",
			Content:   "Targeted verification wajib: selalu jalankan targeted unit tests dan verifikasi sintaks sebelum menyelesaikan tugas.",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "default-tech-safety",
			Category:  string(TasteCategoryTechnical),
			Topic:     "Git & Deployment Safety",
			Content:   "Commit menggunakan identitas human member, dilarang deploy langsung dari temporary branch, merge ke branch deployment resmi terlebih dahulu.",
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
}

// buildTasteProfile constructs a structured TasteProfile from a slice of items.
func buildTasteProfile(items []TasteItem) TasteProfile {
	var brandItems []TasteItem
	var techItems []TasteItem
	latestUpdate := time.Time{}

	for _, it := range items {
		if it.UpdatedAt.After(latestUpdate) {
			latestUpdate = it.UpdatedAt
		}
		if it.Category == string(TasteCategoryBrand) {
			brandItems = append(brandItems, it)
		} else if it.Category == string(TasteCategoryTechnical) {
			techItems = append(techItems, it)
		}
	}

	if brandItems == nil {
		brandItems = []TasteItem{}
	}
	if techItems == nil {
		techItems = []TasteItem{}
	}

	return TasteProfile{
		Items:          items,
		BrandItems:     brandItems,
		TechnicalItems: techItems,
		Total:          len(items),
		UpdatedAt:      latestUpdate,
	}
}

func tastePreferencesPath(owner string) (string, error) {
	p, err := resolveOwnerPrefsPath(owner)
	if err != nil {
		return filepath.Join("data", "preferences", "taste-"+owner+".json"), nil
	}
	return strings.TrimSuffix(p, ".json") + ".taste.json", nil
}

func readTastePreferences(owner string) ([]TasteItem, error) {
	p, err := tastePreferencesPath(owner)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var items []TasteItem
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func writeTastePreferences(owner string, items []TasteItem) error {
	path, err := tastePreferencesPath(owner)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".taste-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

func tasteCandidatesPath(owner string) (string, error) {
	p, err := resolveOwnerPrefsPath(owner)
	if err != nil {
		return filepath.Join("data", "preferences", "taste-candidates-"+owner+".json"), nil
	}
	return strings.TrimSuffix(p, ".json") + ".taste-candidates.json", nil
}

func readTasteCandidates(owner string) ([]TasteCandidate, error) {
	p, err := tasteCandidatesPath(owner)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var items []TasteCandidate
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func writeTasteCandidates(owner string, items []TasteCandidate) error {
	path, err := tasteCandidatesPath(owner)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".taste-candidates-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

func tasteConfigPath(owner string) (string, error) {
	p, err := resolveOwnerPrefsPath(owner)
	if err != nil {
		return filepath.Join("data", "preferences", "taste-config-"+owner+".json"), nil
	}
	return strings.TrimSuffix(p, ".json") + ".taste-config.json", nil
}

func readTasteConfig(owner string) (TasteConfig, error) {
	p, err := tasteConfigPath(owner)
	if err != nil {
		return defaultTasteConfig(), err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultTasteConfig(), nil
		}
		return defaultTasteConfig(), err
	}
	cfg := defaultTasteConfig()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return defaultTasteConfig(), err
	}
	if cfg.AutoApproveThreshold <= 0 || cfg.AutoApproveThreshold > 1.0 {
		cfg.AutoApproveThreshold = 0.80
	}
	return cfg, nil
}

func writeTasteConfig(owner string, cfg TasteConfig) error {
	path, err := tasteConfigPath(owner)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".taste-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

func normalizeForDeduplication(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0x80 {
			b.WriteRune(r)
		} else if r == ' ' || r == '\t' || r == '\n' {
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func (svc *Service) GetTasteProfile(owner string) (TasteProfile, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	svc.Store.RLock()
	cached, ok := svc.Store.profiles[ownerKey]
	svc.Store.RUnlock()

	if ok && len(cached) > 0 {
		return buildTasteProfile(cached), nil
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	if cached, ok := svc.Store.profiles[ownerKey]; ok && len(cached) > 0 {
		return buildTasteProfile(cached), nil
	}

	items, err := readTastePreferences(ownerKey)
	if err == nil && len(items) > 0 {
		svc.Store.profiles[ownerKey] = items
		return buildTasteProfile(items), nil
	}

	items = defaultTasteItems()
	svc.Store.profiles[ownerKey] = items
	_ = writeTastePreferences(ownerKey, items)

	return buildTasteProfile(items), nil
}

func (svc *Service) CreateTasteItem(owner, category, topic, content string) (TasteItem, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	// Ensure profile is loaded
	_, _ = svc.GetTasteProfile(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.profiles[ownerKey]

	// Check capacity per category
	catCount := 0
	for _, it := range current {
		if it.Category == category {
			catCount++
		}
	}
	if catCount >= MaxTasteItemsPerCategory {
		return TasteItem{}, fmt.Errorf("Kapasitas maksimum %d item untuk kategori '%s' telah tercapai", MaxTasteItemsPerCategory, category)
	}

	now := time.Now().UTC()
	item := TasteItem{
		ID:        db.GenerateUUID(),
		Category:  category,
		Topic:     topic,
		Content:   content,
		CreatedAt: now,
		UpdatedAt: now,
	}

	updated := append(current, item)
	svc.Store.profiles[ownerKey] = updated
	_ = writeTastePreferences(ownerKey, updated)

	return item, nil
}

func (svc *Service) UpdateTasteItem(owner, id string, category, topic, content *string) (TasteItem, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetTasteProfile(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.profiles[ownerKey]
	foundIdx := -1
	for i, it := range current {
		if it.ID == id {
			foundIdx = i
			break
		}
	}

	if foundIdx == -1 {
		return TasteItem{}, ErrTasteItemNotFound
	}

	item := current[foundIdx]

	if category != nil && *category != item.Category {
		// Category change: check target category capacity
		targetCount := 0
		for _, it := range current {
			if it.ID != id && it.Category == *category {
				targetCount++
			}
		}
		if targetCount >= MaxTasteItemsPerCategory {
			return TasteItem{}, fmt.Errorf("Kapasitas maksimum %d item untuk kategori '%s' telah tercapai", MaxTasteItemsPerCategory, *category)
		}
		item.Category = *category
	}

	if topic != nil {
		item.Topic = *topic
	}
	if content != nil {
		item.Content = *content
	}

	item.UpdatedAt = time.Now().UTC()
	current[foundIdx] = item
	svc.Store.profiles[ownerKey] = current
	_ = writeTastePreferences(ownerKey, current)

	return item, nil
}

func (svc *Service) DeleteTasteItem(owner, id string) error {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetTasteProfile(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.profiles[ownerKey]
	foundIdx := -1
	for i, it := range current {
		if it.ID == id {
			foundIdx = i
			break
		}
	}

	if foundIdx == -1 {
		return ErrTasteItemNotFound
	}

	updated := append(current[:foundIdx], current[foundIdx+1:]...)
	svc.Store.profiles[ownerKey] = updated
	_ = writeTastePreferences(ownerKey, updated)

	return nil
}

func (svc *Service) ResetTasteProfile(owner string) (TasteProfile, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	items := defaultTasteItems()
	svc.Store.profiles[ownerKey] = items
	_ = writeTastePreferences(ownerKey, items)

	return buildTasteProfile(items), nil
}

// formatBrandTastePrompt formats active Brand/Product Taste preferences for Chat prompt injection
// and captures active taste grounding metadata when a capture sink is present in the context.
type MemberKey = tasteMemberKey

type tasteMemberKey struct{}

// Background requests carry the persisted member identity separately from HTTP
// authentication. This selects preferences only; it grants no role or permission.
func tasteMember(ctx context.Context) string {
	if member, ok := ctx.Value(tasteMemberKey{}).(string); ok && member != "" {
		return member
	}
	if owner := auth.GetOwnerFromContext(ctx); owner != nil {
		return owner.ID
	}
	return ""
}

func (svc *Service) FormatBrandTastePrompt(ctx context.Context) string {
	ownerID := tasteMember(ctx)
	profile, err := svc.GetTasteProfile(ownerID)
	if err != nil || len(profile.BrandItems) == 0 {
		return ""
	}

	grounding := make([]GroundingTaste, 0, len(profile.BrandItems))
	for _, item := range profile.BrandItems {
		grounding = append(grounding, itemToGroundingTaste(item))
	}
	if sink, ok := ctx.Value(tasteGroundingCaptureKey{}).(*[]GroundingTaste); ok && sink != nil {
		*sink = append(*sink, grounding...)
	}

	var b strings.Builder
	b.WriteString("Brand & Product Taste (Preferences & Brand Guidelines):\n")
	b.WriteString("The following user preferences and brand voice guidelines must guide your tone, messaging, and communication:\n")
	b.WriteString("Use the requesting member's established conversational voice. Explicit personal preferences and their own explicitly attributed wording in this conversation take precedence over seeded default templates. Match voice without copying typos or inventing actions, checks or facts. Customer/visitor wording is context, not a personal preference of the operator.\n")
	for _, item := range profile.BrandItems {
		if strings.TrimSpace(item.Topic) != "" {
			b.WriteString(fmt.Sprintf("- [%s]: %s\n", strings.TrimSpace(item.Topic), strings.TrimSpace(item.Content)))
		} else {
			b.WriteString(fmt.Sprintf("- %s\n", strings.TrimSpace(item.Content)))
		}
	}
	return strings.TrimSpace(b.String())
}

// formatTechnicalTastePrompt formats active Technical Taste preferences for Dev Terminal session.md runner injection
// and captures active technical grounding metadata when a capture sink is present in the context.
func (svc *Service) FormatTechnicalTastePrompt(ctx context.Context) string {
	ownerID := tasteMember(ctx)
	profile, err := svc.GetTasteProfile(ownerID)
	if err != nil || len(profile.TechnicalItems) == 0 {
		return ""
	}

	grounding := make([]GroundingTaste, 0, len(profile.TechnicalItems))
	for _, item := range profile.TechnicalItems {
		grounding = append(grounding, itemToGroundingTaste(item))
	}
	if sink, ok := ctx.Value(tasteGroundingCaptureKey{}).(*[]GroundingTaste); ok && sink != nil {
		*sink = append(*sink, grounding...)
	}

	var b strings.Builder
	b.WriteString("## Technical Taste & Conventions\n")
	b.WriteString("Follow these technical standards, conventions, and operational rules during task execution:\n")
	for _, item := range profile.TechnicalItems {
		if strings.TrimSpace(item.Topic) != "" {
			b.WriteString(fmt.Sprintf("- [%s]: %s\n", strings.TrimSpace(item.Topic), strings.TrimSpace(item.Content)))
		} else {
			b.WriteString(fmt.Sprintf("- %s\n", strings.TrimSpace(item.Content)))
		}
	}
	return strings.TrimSpace(b.String())
}

// getTasteCandidates retrieves suggested/pending candidates for an owner.
func (svc *Service) GetTasteCandidates(owner string, filterStatus ...string) ([]TasteCandidate, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	svc.Store.RLock()
	cached, ok := svc.Store.candidates[ownerKey]
	svc.Store.RUnlock()

	var all []TasteCandidate
	if ok {
		all = cached
	} else {
		svc.Store.Lock()
		if cached, ok := svc.Store.candidates[ownerKey]; ok {
			all = cached
		} else {
			items, err := readTasteCandidates(ownerKey)
			if err == nil && len(items) > 0 {
				svc.Store.candidates[ownerKey] = items
				all = items
			} else {
				all = []TasteCandidate{}
				svc.Store.candidates[ownerKey] = all
			}
		}
		svc.Store.Unlock()
	}

	// Filter by status if requested.
	// If no filter given or empty, default to pending review (suggested or pending).
	if len(filterStatus) == 0 || filterStatus[0] == "" || filterStatus[0] == "pending" || filterStatus[0] == "suggested" {
		var filtered []TasteCandidate
		for _, c := range all {
			if c.Status == string(TasteCandidateStatusSuggested) || c.Status == string(TasteCandidateStatusPending) {
				filtered = append(filtered, c)
			}
		}
		if filtered == nil {
			filtered = []TasteCandidate{}
		}
		return filtered, nil
	}

	target := strings.ToLower(filterStatus[0])
	if target == "all" {
		return all, nil
	}

	var filtered []TasteCandidate
	for _, c := range all {
		if strings.ToLower(c.Status) == target {
			filtered = append(filtered, c)
		}
	}
	if filtered == nil {
		filtered = []TasteCandidate{}
	}
	return filtered, nil
}

// getAllTasteCandidates returns all candidates regardless of status.
func (svc *Service) GetAllTasteCandidates(owner string) ([]TasteCandidate, error) {
	return svc.GetTasteCandidates(owner, "all")
}

// getTasteCandidateByID finds a candidate by ID across all statuses.
func (svc *Service) GetTasteCandidateByID(owner, id string) (TasteCandidate, error) {
	candidates, err := svc.GetAllTasteCandidates(owner)
	if err != nil {
		return TasteCandidate{}, err
	}
	for _, c := range candidates {
		if c.ID == id {
			return c, nil
		}
	}
	return TasteCandidate{}, ErrTasteCandidateNotFound
}

// saveTasteCandidate stores a candidate with quota validation and deduplication.
func (svc *Service) SaveTasteCandidate(owner string, candidate TasteCandidate) (TasteCandidate, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	// Ensure candidates are loaded
	_, _ = svc.GetAllTasteCandidates(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.candidates[ownerKey]

	// Check safe quota limit for pending candidates
	pendingCount := 0
	for _, c := range current {
		if c.Status == string(TasteCandidateStatusSuggested) || c.Status == string(TasteCandidateStatusPending) {
			pendingCount++
		}
	}

	if pendingCount >= MaxTasteCandidates {
		return TasteCandidate{}, fmt.Errorf("Kapasitas maksimum %d kandidat saran telah tercapai", MaxTasteCandidates)
	}

	now := time.Now().UTC()
	if candidate.ID == "" {
		candidate.ID = db.GenerateUUID()
	}
	if candidate.Status == "" {
		candidate.Status = string(TasteCandidateStatusSuggested)
	}
	if candidate.Text == "" && candidate.Content != "" {
		candidate.Text = candidate.Content
	}
	if candidate.Content == "" && candidate.Text != "" {
		candidate.Content = candidate.Text
	}
	if candidate.Reason == "" && candidate.Rationale != "" {
		candidate.Reason = candidate.Rationale
	}
	if candidate.Rationale == "" && candidate.Reason != "" {
		candidate.Rationale = candidate.Reason
	}
	candidate.CreatedAt = now
	candidate.UpdatedAt = now

	// Deduplication check: check against existing candidates in store
	normNew := normalizeForDeduplication(candidate.Text)
	for _, c := range current {
		if normalizeForDeduplication(c.Text) == normNew || normalizeForDeduplication(c.Content) == normNew {
			return c, ErrTasteCandidateAlreadyExists
		}
	}

	updated := append(current, candidate)
	// If total candidates exceed MaxTasteCandidates * 2, prune oldest dismissed candidates
	if len(updated) > MaxTasteCandidates*2 {
		pruned := make([]TasteCandidate, 0, len(updated))
		for _, c := range updated {
			if c.Status != string(TasteCandidateStatusDismissed) {
				pruned = append(pruned, c)
			}
		}
		if len(pruned) < len(updated) {
			updated = pruned
		}
	}

	svc.Store.candidates[ownerKey] = updated
	_ = writeTasteCandidates(ownerKey, updated)

	return candidate, nil
}

// acceptTasteCandidate accepts a suggested candidate, promoting it to an active TasteItem in profile.
func (svc *Service) AcceptTasteCandidate(owner, id string, overrideText, overrideTopic, overrideCategory *string) (TasteCandidate, TasteItem, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetTasteProfile(ownerKey)
	_, _ = svc.GetAllTasteCandidates(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.candidates[ownerKey]
	foundIdx := -1
	for i, c := range current {
		if c.ID == id {
			foundIdx = i
			break
		}
	}
	if foundIdx == -1 {
		return TasteCandidate{}, TasteItem{}, ErrTasteCandidateNotFound
	}

	candidate := current[foundIdx]

	cat := candidate.Category
	if overrideCategory != nil && strings.TrimSpace(*overrideCategory) != "" {
		normCat, err := normalizeCategory(*overrideCategory)
		if err != nil {
			return TasteCandidate{}, TasteItem{}, err
		}
		cat = normCat
	}
	topic := candidate.Topic
	if overrideTopic != nil {
		topic = strings.TrimSpace(*overrideTopic)
	}
	content := candidate.Text
	if overrideText != nil && strings.TrimSpace(*overrideText) != "" {
		content = strings.TrimSpace(*overrideText)
	}

	// Validate capacity in active taste profile
	profileCurrent := svc.Store.profiles[ownerKey]
	catCount := 0
	for _, it := range profileCurrent {
		if it.Category == cat {
			catCount++
		}
	}
	if catCount >= MaxTasteItemsPerCategory {
		return TasteCandidate{}, TasteItem{}, fmt.Errorf("Kapasitas maksimum %d butir untuk kategori '%s' telah tercapai", MaxTasteItemsPerCategory, cat)
	}

	now := time.Now().UTC()
	item := TasteItem{
		ID:        db.GenerateUUID(),
		Category:  cat,
		Topic:     topic,
		Content:   content,
		CreatedAt: now,
		UpdatedAt: now,
	}

	// Add item to active profile
	updatedProfile := append(profileCurrent, item)
	svc.Store.profiles[ownerKey] = updatedProfile
	_ = writeTastePreferences(ownerKey, updatedProfile)

	// Mark candidate as accepted
	candidate.Category = cat
	candidate.Topic = topic
	candidate.Text = content
	candidate.Content = content
	candidate.Status = string(TasteCandidateStatusAccepted)
	candidate.UpdatedAt = now
	current[foundIdx] = candidate
	svc.Store.candidates[ownerKey] = current
	_ = writeTasteCandidates(ownerKey, current)

	return candidate, item, nil
}

// dismissTasteCandidate ignores/dismisses a suggested preference candidate.
func (svc *Service) DismissTasteCandidate(owner, id string) (TasteCandidate, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetAllTasteCandidates(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.candidates[ownerKey]
	foundIdx := -1
	for i, c := range current {
		if c.ID == id {
			foundIdx = i
			break
		}
	}
	if foundIdx == -1 {
		return TasteCandidate{}, ErrTasteCandidateNotFound
	}

	candidate := current[foundIdx]
	candidate.Status = string(TasteCandidateStatusDismissed)
	candidate.UpdatedAt = time.Now().UTC()
	current[foundIdx] = candidate
	svc.Store.candidates[ownerKey] = current
	_ = writeTasteCandidates(ownerKey, current)

	return candidate, nil
}

// deleteTasteCandidate permanently removes a candidate.
func (svc *Service) DeleteTasteCandidate(owner, id string) error {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetAllTasteCandidates(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.candidates[ownerKey]
	foundIdx := -1
	for i, c := range current {
		if c.ID == id {
			foundIdx = i
			break
		}
	}
	if foundIdx == -1 {
		return ErrTasteCandidateNotFound
	}

	updated := append(current[:foundIdx], current[foundIdx+1:]...)
	svc.Store.candidates[ownerKey] = updated
	_ = writeTasteCandidates(ownerKey, updated)

	return nil
}

// getTasteConfig retrieves auto-approval configuration for an owner.
func (svc *Service) GetTasteConfig(owner string) TasteConfig {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	svc.Store.RLock()
	cached, ok := svc.Store.configs[ownerKey]
	svc.Store.RUnlock()
	if ok {
		return cached
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	if cached, ok := svc.Store.configs[ownerKey]; ok {
		return cached
	}

	cfg, err := readTasteConfig(ownerKey)
	if err != nil {
		cfg = defaultTasteConfig()
	}
	svc.Store.configs[ownerKey] = cfg
	return cfg
}

// updateTasteConfig updates auto-approval settings for an owner.
func (svc *Service) UpdateTasteConfig(owner string, enabled *bool, threshold *float64) (TasteConfig, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	if threshold != nil {
		if *threshold < 0.0 || *threshold > 1.0 {
			return TasteConfig{}, fmt.Errorf("Threshold harus berada dalam rentang 0.0 hingga 1.0")
		}
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	cfg, ok := svc.Store.configs[ownerKey]
	if !ok {
		var err error
		cfg, err = readTasteConfig(ownerKey)
		if err != nil {
			cfg = defaultTasteConfig()
		}
	}

	if enabled != nil {
		cfg.AutoApproveEnabled = *enabled
	}
	if threshold != nil {
		cfg.AutoApproveThreshold = math.Round(*threshold*100) / 100
	}

	svc.Store.configs[ownerKey] = cfg
	_ = writeTasteConfig(ownerKey, cfg)

	return cfg, nil
}

// getTasteQuota computes real-time quota usage and auto-approval eligibility per category.
func (svc *Service) GetTasteQuota(owner string) (TasteQuotaResponse, error) {
	profile, err := svc.GetTasteProfile(owner)
	if err != nil {
		return TasteQuotaResponse{}, err
	}
	cfg := svc.GetTasteConfig(owner)

	brandUsed := len(profile.BrandItems)
	techUsed := len(profile.TechnicalItems)
	maxPerCat := MaxTasteItemsPerCategory // 15

	brandPct := math.Round((float64(brandUsed)/float64(maxPerCat)*100.0)*10) / 10
	techPct := math.Round((float64(techUsed)/float64(maxPerCat)*100.0)*10) / 10

	brandCanAuto := cfg.AutoApproveEnabled && brandUsed < maxPerCat
	techCanAuto := cfg.AutoApproveEnabled && techUsed < maxPerCat

	brandQuota := TasteQuotaCategory{
		Used:           brandUsed,
		Max:            maxPerCat,
		Percentage:     brandPct,
		CanAutoApprove: brandCanAuto,
	}
	techQuota := TasteQuotaCategory{
		Used:           techUsed,
		Max:            maxPerCat,
		Percentage:     techPct,
		CanAutoApprove: techCanAuto,
	}

	return TasteQuotaResponse{
		Brand:     brandQuota,
		Technical: techQuota,
		Categories: map[string]TasteQuotaCategory{
			string(TasteCategoryBrand):     brandQuota,
			string(TasteCategoryTechnical): techQuota,
		},
		TotalUsed:            brandUsed + techUsed,
		TotalMax:             maxPerCat * 2,
		AutoApproveEnabled:   cfg.AutoApproveEnabled,
		AutoApproveThreshold: cfg.AutoApproveThreshold,
	}, nil
}

// undoTasteCandidate reverts an auto-approved candidate back to pending review and removes the active TasteItem.
func (svc *Service) UndoTasteCandidate(owner, id string) (TasteCandidate, error) {
	if svc.Store == nil {
		svc.Store = NewStore()
	}
	ownerKey := strings.TrimSpace(owner)
	if ownerKey == "" {
		ownerKey = "default"
	}

	_, _ = svc.GetTasteProfile(ownerKey)
	_, _ = svc.GetAllTasteCandidates(ownerKey)

	svc.Store.Lock()
	defer svc.Store.Unlock()

	currentCandidates := svc.Store.candidates[ownerKey]
	foundIdx := -1
	for i, c := range currentCandidates {
		if c.ID == id {
			foundIdx = i
			break
		}
	}
	if foundIdx == -1 {
		return TasteCandidate{}, ErrTasteCandidateNotFound
	}

	cand := currentCandidates[foundIdx]
	normText := normalizeForDeduplication(cand.Text)
	if normText == "" {
		normText = normalizeForDeduplication(cand.Content)
	}

	// Remove matching active TasteItem if auto-approved
	currentProfile := svc.Store.profiles[ownerKey]
	itemIdx := -1
	for i, it := range currentProfile {
		if it.AutoApproved && normalizeForDeduplication(it.Content) == normText {
			itemIdx = i
			break
		}
	}
	if itemIdx != -1 {
		currentProfile = append(currentProfile[:itemIdx], currentProfile[itemIdx+1:]...)
		svc.Store.profiles[ownerKey] = currentProfile
		_ = writeTastePreferences(ownerKey, currentProfile)
	}

	// Revert candidate status back to suggested
	now := time.Now().UTC()
	cand.Status = string(TasteCandidateStatusSuggested)
	cand.UpdatedAt = now
	currentCandidates[foundIdx] = cand
	svc.Store.candidates[ownerKey] = currentCandidates
	_ = writeTasteCandidates(ownerKey, currentCandidates)

	return cand, nil
}
