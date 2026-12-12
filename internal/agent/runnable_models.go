package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/taskprocess"
)

var nativeCatalogCache = struct {
	sync.Mutex
	entries map[string]nativeCatalogEntry
}{entries: map[string]nativeCatalogEntry{}}

type nativeCatalogEntry struct {
	at     time.Time
	models map[string]bool
}
type catalogOutput struct {
	data     []byte
	overflow bool
}

// ProviderAccountModels returns the installed provider's catalog for this
// signed-in account. Catalog membership is not a promise of available quota.
func ProviderAccountModels(ctx context.Context, owner, id string) ([]ModelInfo, error) {
	account, err := GetProviderAccount(owner, id)
	if err != nil {
		return nil, err
	}
	if account.Legacy || !account.CredentialsPresent {
		return nil, errors.New("Connect this account before choosing a model")
	}
	if account.IsCodexSubscription() {
		return codexSubscriptionModels(ctx, owner, id)
	}
	if (account.Provider == HarnessCodex || account.Provider == ProviderOpenAI) && account.EncryptedAPIKey != "" {
		key, endpoint, err := account.CodexAPIConnection()
		if err != nil {
			return nil, err
		}
		return FetchEndpointModels(ctx, account.Provider, endpoint, key)
	}
	if account.Provider != "agy" {
		// API-key (BYOK) brains have no quota RPC, but their model catalog is
		// the endpoint's own /models list. Without this, a connected OpenCode /
		// OpenRouter / DeepSeek brain could never choose a model.
		if strings.HasPrefix(account.ID, "byok_") || IsBYOKProvider(account.Provider) {
			return byokAccountModels(ctx, account)
		}
		// A subscription brain lists its models through the provider's own
		// catalog (its CLI, or the built-in list when the CLI is unavailable).
		// Returning "not available" here hid CommandCode's whole catalog from the
		// owner, so it could never name a fallback — even though those models,
		// including the free ones, are exactly what a fallback should use.
		if catalogue, err := DefaultCatalogCache().DiscoverModels(ctx, DefaultRegistry(), account.Provider, false); err == nil && len(catalogue) > 0 {
			for i := range catalogue {
				catalogue[i].Provider = account.Provider
			}
			return catalogue, nil
		}
		return nil, errors.New("Model discovery is not available for this provider yet")
	}
	catalog, ok := nativeAccountModelCatalog(ctx, owner, id)
	if !ok {
		return nil, errors.New("Could not load models. Try again when the account is idle")
	}
	ids := make([]string, 0, len(catalog))
	for model := range catalog {
		ids = append(ids, model)
	}
	sort.Strings(ids)
	models := make([]ModelInfo, 0, len(ids))
	for _, model := range ids {
		supportsVision := IsModelVisionCapable(account.Provider, model)
		models = append(models, ModelInfo{
			ID:             model,
			Name:           model,
			Provider:       account.Provider,
			SupportsVision: supportsVision,
			Capabilities: ModelCapabilities{
				Vision:         supportsVision,
				SupportsVision: supportsVision,
			},
		})
	}
	return models, nil
}

var accountVisionCache = struct {
	sync.Mutex
	entries map[string]accountVisionEntry
}{entries: map[string]accountVisionEntry{}}

type accountVisionEntry struct {
	at     time.Time
	vision bool
}

// AccountModelReadsImages answers the vision question for one concrete
// account. The generic provider catalog is asked first; when it cannot name
// the model — gateway and router ids such as "openrouter/free" declare image
// input only in their own endpoint's model list — an API-key brain's endpoint
// catalog is authoritative. Without this fallback every image-carrying turn
// skipped the BYOK brain while reporting that no capacity existed.
func AccountModelReadsImages(ctx context.Context, owner, accountID, provider, modelID string) bool {
	if modelID == "" {
		return true
	}
	if ModelReadsImages(provider, modelID) {
		return true
	}
	if owner == "" || accountID == "" {
		return false
	}
	account, err := GetProviderAccount(owner, accountID)
	if err != nil || account.Legacy || !account.CredentialsPresent {
		return false
	}
	if !strings.HasPrefix(account.ID, "byok_") && !IsBYOKProvider(account.Provider) {
		return false
	}
	norm := NormalizeModelAlias(modelID)
	key := owner + "\x00" + account.ID + "\x00" + norm
	accountVisionCache.Lock()
	if entry, ok := accountVisionCache.entries[key]; ok && time.Since(entry.at) < 5*time.Minute {
		accountVisionCache.Unlock()
		return entry.vision
	}
	accountVisionCache.Unlock()
	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	models, err := ProviderAccountModels(fetchCtx, owner, account.ID)
	if err != nil {
		return false
	}
	for _, m := range models {
		if m.ID == modelID || NormalizeModelAlias(m.ID) == norm {
			vision := m.SupportsVision || m.Capabilities.Vision || m.Capabilities.SupportsVision
			accountVisionCache.Lock()
			if len(accountVisionCache.entries) >= 128 {
				accountVisionCache.entries = map[string]accountVisionEntry{}
			}
			accountVisionCache.entries[key] = accountVisionEntry{at: time.Now(), vision: vision}
			accountVisionCache.Unlock()
			return vision
		}
	}
	return false
}

// IsBYOKProvider reports whether a provider is backed by a user API key stored
// in the AI provider store instead of a CLI/Google sign-in profile.
func IsBYOKProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderOpenAI, ProviderDeepSeek, ProviderAnthropic, "claude", ProviderGrok, ProviderXAI,
		ProviderOpenRouter, ProviderOpenCode, ProviderGroq, ProviderOllama:
		return true
	default:
		return false
	}
}

// byokAccountModels lists an API-key brain's models from the configured
// endpoint, falling back to the built-in catalog. Discovery failure is not a
// credential failure: the saved selection and defaults stay usable.
func byokAccountModels(ctx context.Context, account *ProviderAccount) ([]ModelInfo, error) {
	pType := strings.ToLower(strings.TrimSpace(account.Provider))
	store := DefaultAIProviderStore()
	cfg := store.GetConfig(pType)
	apiKey, _ := store.GetDecryptedAPIKey(pType)

	models, err := FetchEndpointModels(ctx, pType, cfg.BaseURL, apiKey)
	if err != nil || len(models) == 0 {
		models = DefaultBYOKModels(pType)
		if len(models) == 0 {
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %s has no model catalog", ErrProviderNotFound, pType)
		}
	}
	// The OpenCode CLI also serves its own provider (free hosted models) that the
	// configured endpoint knows nothing about. Without them in this catalog the
	// settings picker refuses the model the CLI can actually run.
	if pType == ProviderOpenCode {
		seen := make(map[string]bool, len(models))
		for _, m := range models {
			seen[m.ID] = true
		}
		for _, builtin := range DefaultBYOKModels(ProviderOpenCode) {
			if !seen[builtin.ID] {
				models = append(models, builtin)
			}
		}
	}
	for i := range models {
		NormalizeModelInfo(&models[i], pType)
		models[i].Provider = account.Provider
	}
	return models, nil
}

func (b *catalogOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := 65536 - len(b.data)
	if n > remaining {
		b.overflow = true
		p = p[:remaining]
	}
	b.data = append(b.data, p...)
	return n, nil
}

// FetchRunnableAccountModelUsage combines quota evidence with the actual
// installed CLI's catalog. The quota RPC may include obsolete model IDs that
// the CLI rejects before starting any runtime session. This never runs inference.
func FetchRunnableAccountModelUsage(ctx context.Context, owner, id string) AccountModelUsage {
	if strings.HasPrefix(id, "byok_") {
		// API-key endpoints generally have no quota RPC. Their readiness probe
		// performs inference, so leave it to explicit verification or a turn
		// that has actually been routed to this account.
		return AccountModelUsage{Message: "API-key quota is not available for routing."}
	}
	usage := FetchAccountModelUsage(ctx, owner, id)
	if !usage.Available {
		return usage
	}
	models, ok := nativeAccountModelCatalog(ctx, owner, id)
	if !ok {
		usage.Available = false
		usage.Models = []ModelUsage{}
		usage.Message = "The installed AI model catalog could not be checked. Try again when the account is idle."
		return usage
	}
	// Supported catalog entries without quota metadata remain unknown, not
	// exhausted and not 100% available. Runtime results still decide availability.
	byID := map[string]ModelUsage{}
	for _, model := range usage.Models {
		norm := NormalizeModelAlias(model.Model)
		if models[model.Model] {
			byID[model.Model] = model
		} else if models[norm] {
			model.Model = norm
			byID[norm] = model
		}
	}
	familyRemaining := func(catalogID string) (ModelUsage, bool) {
		lower := strings.ToLower(strings.TrimSpace(catalogID))
		var prefix string
		for _, suffix := range []string{"-xhigh", "-high", "-medium", "-low"} {
			if strings.HasSuffix(lower, suffix) {
				prefix = strings.TrimSuffix(lower, suffix) + "-"
				break
			}
		}
		if prefix == "" {
			return ModelUsage{}, false
		}
		for _, model := range usage.Models {
			mLower := strings.ToLower(strings.TrimSpace(model.Model))
			if strings.HasPrefix(mLower, prefix) {
				return ModelUsage{Model: catalogID, Remaining: model.Remaining, ResetAt: model.ResetAt}, true
			}
		}
		return ModelUsage{}, false
	}
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	// Preference order, not dictionary order: a tiered family must offer its
	// balanced tier before the extremes, or every catalog-wide fallback silently
	// picks the most expensive tier.
	SortModelsForUse(ids)
	filtered := make([]ModelUsage, 0, len(ids))
	for _, id := range ids {
		if known, ok := byID[id]; ok {
			filtered = append(filtered, known)
		} else if fam, ok := familyRemaining(id); ok {
			filtered = append(filtered, fam)
		} else {
			filtered = append(filtered, ModelUsage{Model: id, Remaining: -1})
		}
	}
	usage.Models = filtered
	return usage
}

func nativeAccountModelCatalog(ctx context.Context, owner, id string) (map[string]bool, bool) {
	home, err := ProviderAccountHome(owner, id)
	if err != nil {
		return nil, false
	}
	binary, err := ResolveAGYBinaryPath()
	if err != nil {
		return nil, false
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil, false
	}
	key := home + "\x00" + binary + "\x00" + info.ModTime().UTC().Format(time.RFC3339Nano)
	nativeCatalogCache.Lock()
	cached, ok := nativeCatalogCache.entries[key]
	nativeCatalogCache.Unlock()
	if ok && time.Since(cached.at) < 5*time.Minute {
		return cached.models, true
	}
	release, err := TryLeaseProviderAccountRefresh(owner, id)
	if err != nil {
		// A supported-name cache does not grant quota. Reuse a bounded stale
		// catalog for this exact binary while another session holds the profile,
		// rather than making a second execution slot unusable after five minutes.
		if errors.Is(err, ErrAccountBusy) && ok && time.Since(cached.at) < 24*time.Hour {
			return cached.models, true
		}
		return nil, false
	}
	defer release()
	probe, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, binary, "models")
	cmd.Env = AntigravityProfileEnvironment(home)
	cmd.Dir = home
	cmd.SysProcAttr = taskprocess.SysProcAttr()
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	output := &catalogOutput{}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if cmd.Run() != nil || output.overflow {
		return nil, false
	}
	models := map[string]bool{}
	for _, line := range strings.Split(string(output.data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && IsTextModel(fields[0]) {
			models[fields[0]] = true
		}
	}
	if len(models) == 0 {
		return nil, false
	}
	nativeCatalogCache.Lock()
	if len(nativeCatalogCache.entries) >= 128 {
		oldestKey := ""
		var oldest time.Time
		for candidate, entry := range nativeCatalogCache.entries {
			if oldestKey == "" || entry.at.Before(oldest) {
				oldestKey, oldest = candidate, entry.at
			}
		}
		delete(nativeCatalogCache.entries, oldestKey)
	}
	nativeCatalogCache.entries[key] = nativeCatalogEntry{time.Now(), models}
	nativeCatalogCache.Unlock()
	return models, true
}
