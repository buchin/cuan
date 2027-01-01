package taste

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/server/httpresp"
)

// Service owns owner-scoped explicit Agent Memory preferences, grounding, and HTTP handlers.
type Service struct {
	Store             *Store
	DB                *sql.DB
	ProjectStudioRepo db.ProjectStudioRepository
	MessageGrounding  *sync.Map
	AccountOwner      func(http.ResponseWriter, *http.Request) string
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	httpresp.JSON(w, status, payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	httpresp.Error(w, status, message)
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
)

// ErrTasteItemNotFound is returned when an item cannot be found in the taste store.
var ErrTasteItemNotFound = errors.New("taste item not found")

// TasteItem represents a discrete explicit preference memory point.
type TasteItem struct {
	ID        string    `json:"id"`
	Category  string    `json:"category"`
	Topic     string    `json:"topic,omitempty"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TasteProfile aggregates active taste preferences across Brand and Technical layers.
type TasteProfile struct {
	Items          []TasteItem `json:"items"`
	BrandItems     []TasteItem `json:"brand_items"`
	TechnicalItems []TasteItem `json:"technical_items"`
	Total          int         `json:"total"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

type Store struct {
	sync.RWMutex
	profiles             map[string][]TasteItem
	ownerPreferencesPath func(string) (string, error)
}

var ownerPrefsPathResolver func(string) (string, error)

func NewStore(ownerPrefsPath ...func(string) (string, error)) *Store {
	s := &Store{
		profiles: make(map[string][]TasteItem),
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

// NormalizeCategory normalizes and validates user input for taste categories.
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

func (svc *Service) loadTasteItems(ownerKey string) ([]TasteItem, bool, error) {
	if svc.DB != nil {
		var raw []byte
		err := svc.DB.QueryRowContext(context.Background(), "SELECT items FROM taste_profiles WHERE owner_id = $1", ownerKey).Scan(&raw)
		if err == nil {
			var items []TasteItem
			if unmarshalErr := json.Unmarshal(raw, &items); unmarshalErr != nil {
				return nil, false, unmarshalErr
			}
			return items, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		// One-time auto-import from legacy local JSON file on first read after migration.
		if legacy, legErr := readTastePreferences(ownerKey); legErr == nil && len(legacy) > 0 {
			_ = svc.saveTasteItems(ownerKey, legacy)
			return legacy, true, nil
		}
		return nil, false, nil
	}
	items, err := readTastePreferences(ownerKey)
	if err == nil && len(items) > 0 {
		return items, true, nil
	}
	return nil, false, nil
}

func (svc *Service) saveTasteItems(ownerKey string, items []TasteItem) error {
	if svc.DB != nil {
		raw, err := json.Marshal(items)
		if err != nil {
			return err
		}
		_, err = svc.DB.ExecContext(context.Background(),
			"INSERT INTO taste_profiles (owner_id, items, updated_at) VALUES ($1, $2::jsonb, NOW()) ON CONFLICT (owner_id) DO UPDATE SET items = EXCLUDED.items, updated_at = NOW()",
			ownerKey, string(raw),
		)
		return err
	}
	return writeTastePreferences(ownerKey, items)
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

	items, found, err := svc.loadTasteItems(ownerKey)
	if err != nil {
		return TasteProfile{}, err
	}
	if found && len(items) > 0 {
		svc.Store.profiles[ownerKey] = items
		return buildTasteProfile(items), nil
	}

	items = defaultTasteItems()
	if saveErr := svc.saveTasteItems(ownerKey, items); saveErr != nil {
		return TasteProfile{}, saveErr
	}
	svc.Store.profiles[ownerKey] = items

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
	if _, err := svc.GetTasteProfile(ownerKey); err != nil {
		return TasteItem{}, err
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := svc.Store.profiles[ownerKey]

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

	updated := append(append([]TasteItem(nil), current...), item)
	if err := svc.saveTasteItems(ownerKey, updated); err != nil {
		return TasteItem{}, err
	}
	svc.Store.profiles[ownerKey] = updated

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

	if _, err := svc.GetTasteProfile(ownerKey); err != nil {
		return TasteItem{}, err
	}

	svc.Store.Lock()
	defer svc.Store.Unlock()

	current := append([]TasteItem(nil), svc.Store.profiles[ownerKey]...)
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
	if err := svc.saveTasteItems(ownerKey, current); err != nil {
		return TasteItem{}, err
	}
	svc.Store.profiles[ownerKey] = current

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

	if _, err := svc.GetTasteProfile(ownerKey); err != nil {
		return err
	}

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

	updated := append(append([]TasteItem(nil), current[:foundIdx]...), current[foundIdx+1:]...)
	if err := svc.saveTasteItems(ownerKey, updated); err != nil {
		return err
	}
	svc.Store.profiles[ownerKey] = updated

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
	if err := svc.saveTasteItems(ownerKey, items); err != nil {
		return TasteProfile{}, err
	}
	svc.Store.profiles[ownerKey] = items

	return buildTasteProfile(items), nil
}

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

// FormatBrandTastePrompt formats active Brand/Product Taste preferences for Chat prompt injection
// and captures active taste grounding metadata when a capture sink is present in the context.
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

// FormatTechnicalTastePrompt formats active Technical Taste preferences for Dev Terminal session.md runner injection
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
