package project

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buchin/cuan/internal/crypto"
	"github.com/buchin/cuan/internal/executionpolicy"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/publication"
)

const VerificationPHPVersionSetting = "CUAN_VERIFICATION_PHP_VERSION"

var ErrSettingsConflict = errors.New("Project changed elsewhere. Reload before saving.")
var settingsMu sync.Mutex
var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnvironmentKey reports whether key is a portable environment name.
func ValidEnvironmentKey(key string) bool {
	return environmentNamePattern.MatchString(key)
}

// ValidateEnvironmentEntry enforces the single-line assignment contract shared
// by project settings, chat actions, and external tools.
func ValidateEnvironmentEntry(key, value string) error {
	if !ValidEnvironmentKey(key) {
		return errors.New("invalid environment variable name")
	}
	if strings.ContainsAny(value, "\r\n\x00") || strings.TrimSpace(value) != value {
		return errors.New("environment values must be single-line without surrounding whitespace")
	}
	if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, `'`) {
		return errors.New("pass unquoted environment values")
	}
	return nil
}

type ResourceGrant struct {
	ResourceID    string     `json:"resource_id"`
	Scope         string     `json:"scope"` // "project" or "task"
	TaskID        string     `json:"task_id,omitempty"`
	Status        string     `json:"status"` // "approved", "revoked", "pending"
	GrantedBy     string     `json:"granted_by,omitempty"`
	GrantedAt     time.Time  `json:"granted_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	PolicyVersion int        `json:"policy_version"`
}

type Settings struct {
	Goal                  string                   `json:"goal"`
	Instructions          string                   `json:"instructions"`
	WorkspaceRevision     string                   `json:"workspace_revision,omitempty"`
	AutoDeploy            *bool                    `json:"auto_deploy,omitempty"`
	DeployBranch          string                   `json:"deploy_branch,omitempty"`
	DeployScript          string                   `json:"deploy_script,omitempty"`
	Environment           string                   `json:"environment,omitempty"`
	ResourceAccessModes   map[string]string        `json:"resource_access_modes,omitempty"`
	ResourcePolicyVersion int                      `json:"resource_policy_version,omitempty"`
	ResourceGrants        map[string]ResourceGrant `json:"resource_grants,omitempty"`
}

// IsBroadScopeCredential conservatively identifies credentials whose blast
// radius spans multiple services, domains, or projects (for example
// CF_API_TOKEN) so they default to approval-gated isolation.
func IsBroadScopeCredential(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	exact := map[string]bool{
		"CF_API_TOKEN":          true,
		"CLOUDFLARE_API_TOKEN":  true,
		"CLOUDFLARE_API_KEY":    true,
		"AWS_SECRET_ACCESS_KEY": true,
		"AWS_SESSION_TOKEN":     true,
		"GITHUB_TOKEN":          true,
		"GH_TOKEN":              true,
		"STRIPE_SECRET_KEY":     true,
		"OPENAI_API_KEY":        true,
		"ANTHROPIC_API_KEY":     true,
		"DATABASE_URL":          true,
		"SSH_PRIVATE_KEY":       true,
	}
	if exact[upper] {
		return true
	}
	for _, token := range []string{"_ADMIN_", "_MASTER_", "_ROOT_", "_GLOBAL_", "_SUPERUSER_"} {
		if strings.Contains(upper, token) {
			return true
		}
	}
	for _, suffix := range []string{"_ADMIN_KEY", "_ADMIN_TOKEN", "_MASTER_KEY", "_ROOT_TOKEN", "_GLOBAL_TOKEN"} {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}

// DefaultSecretAccessMode returns "pull" for Owner-saved credentials so small
// teams do not hit repeated per-task approval friction. Secrets remain
// server-side leased, redacted, and audited; explicit per-resource "approval"
// policies and revocations always take precedence.
func DefaultSecretAccessMode(_ string) string {
	return "pull"
}

// TaskEnvKeyIncluded reports whether a project-local environment key may be
// copied into a new task snapshot. Cross-project shared secrets are never
// flattened into task snapshots; encrypted project secrets and broad-scope
// credentials default to approval-gated isolation unless explicitly configured
// as "auto".
func TaskEnvKeyIncluded(settings Settings, key string, encrypted bool) bool {
	if mode, ok := settings.ResourceAccessModes["secret:"+key]; ok {
		return mode == "auto"
	}
	if encrypted || IsBroadScopeCredential(key) {
		return false
	}
	return true
}

// EvaluateResourceAccess is the single policy check shared by owner catalog
// views and the authenticated task resource broker. Discovery never grants
// access; revocation takes effect immediately on the next check.
func EvaluateResourceAccess(settings Settings, resourceID, taskID, fallbackMode string, now time.Time) (authorized bool, mode string, reason string, grant *ResourceGrant) {
	mode = fallbackMode
	if configured, ok := settings.ResourceAccessModes[resourceID]; ok && (configured == "auto" || configured == "pull" || configured == "approval") {
		mode = configured
	}
	if existing, ok := settings.ResourceGrants[resourceID]; ok {
		copyGrant := existing
		grant = &copyGrant
		if existing.Status == "revoked" {
			return false, mode, "revoked", grant
		}
		if existing.ExpiresAt != nil && !now.Before(*existing.ExpiresAt) {
			return false, mode, "expired", grant
		}
	}
	switch mode {
	case "auto", "pull":
		return true, mode, "policy_" + mode, grant
	case "approval":
		if grant == nil || grant.Status != "approved" {
			return false, mode, "approval_required", grant
		}
		if grant.Scope == "task" && (taskID == "" || grant.TaskID != taskID) {
			return false, mode, "task_scope_mismatch", grant
		}
		if grant.ExpiresAt != nil && !now.Before(*grant.ExpiresAt) {
			return false, mode, "expired", grant
		}
		return true, mode, "grant_approved", grant
	default:
		return false, "approval", "invalid_mode", grant
	}
}

func (s Settings) IsAutoDeployEnabled() bool {
	if s.AutoDeploy == nil {
		return true
	}
	return *s.AutoDeploy
}

// HasLiveDeployChannel reports whether the project has a configured live
// deployment channel that can actually publish and verify a release: an
// effective deploy script (configured or repository scripts/deploy.sh /
// deploy.sh), managed release mode, or a configured publication verifier.
// A bare Git repoURL is only a source remote, NOT a live deployment channel.
func HasLiveDeployChannel(metadata json.RawMessage, localPath string) bool {
	if strings.TrimSpace(EffectiveDeployScript(metadata, localPath)) != "" {
		return true
	}
	env := ParseEnvironment(SettingsFromMetadata(metadata).Environment)
	if env["CUAN_MANAGED_RELEASE"] == "1" {
		return true
	}
	return publication.ConfigurationState(env) == "configured"
}

// HasPublicationChannel reports whether the project can actually publish a
// revision: it needs somewhere to push (a repository) or something that deploys
// (a deploy script).
func HasPublicationChannel(metadata json.RawMessage, repoURL, localPath string) bool {
	if strings.TrimSpace(repoURL) != "" {
		return true
	}
	return HasLiveDeployChannel(metadata, localPath)
}

// AutoDeployApplies reports whether live auto-deploy verification is a real,
// satisfiable obligation for this project.
//
// A bare Git repository URL is NOT a live production server, and no
// auto-populated required_stages=["publish"] label can conjure a deployment
// channel out of thin air. When no live deploy channel exists, code tasks
// finish once tests pass and changes are pushed instead of trapping green work
// in an infinite blocked/retry loop. Both claim and completion gates share
// this single rule.
func AutoDeployApplies(metadata json.RawMessage, explicit, deployDenied, autoDeploy bool, repoURL, localPath string) bool {
	_ = explicit
	_ = repoURL
	if deployDenied || !autoDeploy {
		return false
	}
	return HasLiveDeployChannel(metadata, localPath)
}

type UpdateSettingsRequest struct {
	Name              string    `json:"name"`
	Goal              string    `json:"goal"`
	Instructions      string    `json:"instructions"`
	RepoURL           string    `json:"repo_url"`
	DefaultBranch     string    `json:"default_branch"`
	DeployBranch      string    `json:"deploy_branch,omitempty"`
	DeployScript      string    `json:"deploy_script,omitempty"`
	AutoDeploy        *bool     `json:"auto_deploy,omitempty"`
	Environment       string    `json:"environment,omitempty"`
	ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
}
type workspaceBinding struct {
	LocalPath string `json:"local_path"`
	RepoURL   string `json:"repo_url"`
	Branch    string `json:"branch"`
}
type taskProjectSnapshot struct {
	IsolatedRepository bool   `json:"isolated_repository,omitempty"`
	ProjectID          string `json:"project_id"`
	Revision           string `json:"workspace_revision"`
	Goal               string `json:"goal,omitempty"`
	Instructions       string `json:"instructions,omitempty"`
	AutoDeploy         *bool  `json:"auto_deploy,omitempty"`
	DeployBranch       string `json:"deploy_branch,omitempty"`
	DeployScript       string `json:"deploy_script,omitempty"`
	// Environment is encrypted by SnapshotTaskGuidance before task instructions
	// are persisted. Empty/unprefixed values are legacy snapshots.
	Environment string `json:"environment,omitempty"`
}

// settingsSavedAtKey records when settings were last saved, separately from
// UpdatedAt, which also moves on mere task activity (project Touch).
const settingsSavedAtKey = "cuan_settings_updated_at"

func settingsSavedAt(raw json.RawMessage) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var metadata map[string]json.RawMessage
	if json.Unmarshal(raw, &metadata) != nil {
		return time.Time{}
	}
	var saved string
	if err := json.Unmarshal(metadata[settingsSavedAtKey], &saved); err != nil {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, saved)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func SettingsFromMetadata(raw json.RawMessage) Settings {
	var metadata struct {
		Settings Settings `json:"cuan_settings"`
	}
	_ = json.Unmarshal(raw, &metadata)
	if metadata.Settings.WorkspaceRevision == "" {
		metadata.Settings.WorkspaceRevision = "initial"
	}
	return metadata.Settings
}

// EnvironmentKeyNames returns only the names of credentials scoped to one
// project's settings. It deliberately excludes Owner-wide shared environment
// values, whose names and values are not discoverable from project tasks.
func EnvironmentKeyNames(metadata json.RawMessage) []string {
	keys := make(map[string]struct{})
	settings := SettingsFromMetadata(metadata)
	for key := range ParseEnvironment(settings.Environment) {
		if ValidEnvironmentKey(key) {
			keys[key] = struct{}{}
		}
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(metadata, &root) == nil {
		var encrypted map[string]string
		if json.Unmarshal(root["cuan_encrypted_environment"], &encrypted) == nil {
			for key := range encrypted {
				if ValidEnvironmentKey(key) {
					keys[key] = struct{}{}
				}
			}
		}
	}
	result := make([]string, 0, len(keys))
	for key := range keys {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

// EffectiveDeployScript returns the configured deploy_script or falls back to
// a repository-level scripts/deploy.sh or deploy.sh when present on disk.
func EffectiveDeployScript(metadata json.RawMessage, localPath string) string {
	settings := SettingsFromMetadata(metadata)
	if script := strings.TrimSpace(settings.DeployScript); script != "" {
		return script
	}
	root := strings.TrimSpace(localPath)
	if root == "" {
		return ""
	}
	for _, rel := range []string{filepath.Join("scripts", "deploy.sh"), "deploy.sh"} {
		info, err := os.Stat(filepath.Join(root, rel))
		if err == nil && !info.IsDir() {
			return "./" + filepath.ToSlash(rel)
		}
	}
	return ""
}

const snapshotMarker = "\n\nProject guidance snapshot:\n```cuan-project-context\n"
const legacySnapshotMarker = "\n\nProject guidance snapshot (context only; does not expand task authorization):\n```cuan-project-context\n"

// snapshotBody returns the JSON between the marker and its closing fence.
// Trailing whitespace after the fence is not part of the document: an extra
// newline left the fence inside the payload, so the JSON failed to parse and
// every task for that project was rejected before execution started.
func snapshotBody(text string, start, size int) string {
	body := text[start+size:]
	body = strings.TrimRight(body, "\n \t\r")
	body = strings.TrimSuffix(body, "```")
	return strings.TrimSpace(body)
}

// HasSnapshot reports whether instructions already contain an embedded project context snapshot.
func HasSnapshot(text string) bool {
	start, _ := findSnapshotMarker(text)
	return start >= 0
}

// HasPlaintextEnvironmentSnapshot detects legacy or externally supplied task
// contexts that still carry environment values without encryption.
func HasPlaintextEnvironmentSnapshot(text string) bool {
	start, size := findSnapshotMarker(text)
	if start < 0 {
		return false
	}
	var snapshot taskProjectSnapshot
	if json.Unmarshal([]byte(snapshotBody(text, start, size)), &snapshot) != nil {
		return false
	}
	return snapshot.Environment != "" && !strings.HasPrefix(snapshot.Environment, "encrypted:v1:")
}

// FindSnapshotMarker reports the start position and length of the embedded project guidance snapshot.
func FindSnapshotMarker(text string) (int, int) {
	return findSnapshotMarker(text)
}

func findSnapshotMarker(text string) (int, int) {
	if at := strings.LastIndex(text, snapshotMarker); at >= 0 {
		return at, len(snapshotMarker)
	}
	if at := strings.LastIndex(text, legacySnapshotMarker); at >= 0 {
		return at, len(legacySnapshotMarker)
	}
	return -1, 0
}

// TaskScopeInstructions separates approved work from snapshotted project defaults.
func TaskScopeInstructions(instructions string) string {
	if start, _ := findSnapshotMarker(instructions); start >= 0 {
		return executionpolicy.NormalizeManagedInstructions(instructions[:start])
	}
	return executionpolicy.NormalizeManagedInstructions(instructions)
}

// TaskReviewGuidance exposes the saved acceptance context without execution
// credentials. Never send the raw project snapshot to a review model.
func TaskReviewGuidance(instructions string) (goal, guidance string, err error) {
	start, size := findSnapshotMarker(instructions)
	if start < 0 {
		return "", "", nil
	}
	var snapshot taskProjectSnapshot
	if json.Unmarshal([]byte(snapshotBody(instructions, start, size)), &snapshot) != nil {
		return "", "", errors.New("Saved project guidance could not be verified")
	}
	return snapshot.Goal, snapshot.Instructions, nil
}

// SharedProjectNotes returns the live Project Instructions of active projects
// so both SM and Dev share one team memory instead of acting blind across
// projects. When currentID is non-empty it excludes that project (already in
// the task snapshot). It never includes environment values.
func (s *Service) SharedProjectNotes(ctx context.Context, currentID string) string {
	return s.siblingProjectNotes(ctx, currentID)
}

// siblingProjectNotes returns the live Project Instructions of the Owner's
// other active projects so one task can use facts recorded anywhere in the
// team's shared memory. It never includes environment values.
func (s *Service) siblingProjectNotes(ctx context.Context, currentID string) string {
	if s == nil || s.store == nil {
		return ""
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return ""
	}
	header := "Other projects owned by this team (shared reference; use these facts before calling anything unknown):"
	if currentID == "" {
		header = "All active projects owned by this team (shared memory; use these facts before asking the PO or spawning checks):"
	}
	var b strings.Builder
	for _, other := range projects {
		if other == nil || other.IsArchived || other.ID == currentID || other.ID == ProjectIDOps || len(other.Metadata) == 0 {
			continue
		}
		notes := strings.TrimSpace(SettingsFromMetadata(other.Metadata).Instructions)
		if notes == "" {
			continue
		}
		if b.Len() == 0 {
			b.WriteString(header + "\n")
		}
		fmt.Fprintf(&b, "\n### %s (%s)\n%s\n", other.Name, other.ID, notes)
	}
	return strings.TrimSpace(b.String())
}

// SnapshotProjectGuidance freezes guidance and repository identity at task
// creation. Historical workspace paths never come from task text.
func SnapshotProjectGuidance(instructions string, p *ProjectResponse) string {
	settings := SettingsFromMetadata(p.Metadata)
	// Snapshot only what the owner actually decided. Materialising the default
	// ("auto_deploy on when unset") into an explicit true made every task look like
	// a deliberate deploy request, so a project with no publication channel was
	// required to produce deployment evidence it could never produce.
	var autoDeploy *bool
	if settings.AutoDeploy != nil {
		autoDeploy = settings.AutoDeploy
	}
	raw, _ := json.Marshal(taskProjectSnapshot{
		IsolatedRepository: p.RepoURL != "",
		ProjectID:          p.ID,
		Revision:           settings.WorkspaceRevision,
		Goal:               settings.Goal,
		Instructions:       settings.Instructions,
		AutoDeploy:         autoDeploy,
		DeployBranch:       settings.DeployBranch,
		DeployScript:       settings.DeployScript,
	})
	return strings.TrimSpace(instructions) + snapshotMarker + string(raw) + "\n```"
}

// SnapshotTaskGuidance preserves historical execution environment while
// encrypting it before it enters task instructions, which are copied to chat
// history and operational logs.
func (s *Service) SnapshotTaskGuidance(instructions string, p *ProjectResponse) (string, error) {
	result := instructions
	start, size := findSnapshotMarker(result)
	var snapshot taskProjectSnapshot
	if start >= 0 {
		if json.Unmarshal([]byte(snapshotBody(result, start, size)), &snapshot) != nil {
			return "", errors.New("Project task context could not be verified")
		}
	} else {
		result = SnapshotProjectGuidance(instructions, p)
		start, size = findSnapshotMarker(result)
		if start < 0 || json.Unmarshal([]byte(snapshotBody(result, start, size)), &snapshot) != nil {
			return "", errors.New("Project task context could not be verified")
		}
		environment, environmentErr := s.environmentForNewTask(p.ID, p.Metadata)
		if environmentErr != nil {
			return "", environmentErr
		}
		snapshot.Environment = environment
	}
	if snapshot.Environment == "" || strings.HasPrefix(snapshot.Environment, "encrypted:v1:") {
		return result, nil
	}
	protected, err := crypto.Encrypt(snapshot.Environment, s.authSecret)
	if err != nil {
		return "", errors.New("Project environment could not be protected")
	}
	snapshot.Environment = "encrypted:v1:" + protected
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return "", errors.New("Project task context could not be protected")
	}
	return result[:start] + snapshotMarker + string(raw) + "\n```", nil
}

// UpsertSharedEnvironmentSecrets stores Owner-level encrypted secrets in the
// singleton Server Ops project so every authorized project task inherits them
// automatically as the Single Source of Truth (migration-safe with Cuan's DB).
func (s *Service) UpsertSharedEnvironmentSecrets(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	if s.authSecret == "" {
		return errors.New("shared environment encryption is unavailable")
	}
	for k, v := range values {
		if err := ValidateImportedEnvironmentSecret(k, v); err != nil {
			return err
		}
	}
	if _, err := s.EnsureOps(ctx); err != nil {
		return err
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, ProjectIDOps)
	if err != nil {
		return err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return errors.New("shared environment metadata is invalid")
	}
	const encryptedEnvironmentKey = "cuan_encrypted_environment"
	secrets := map[string]string{}
	if raw := metadata[encryptedEnvironmentKey]; len(raw) > 0 && json.Unmarshal(raw, &secrets) != nil {
		return errors.New("shared environment storage is invalid")
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	for k, v := range values {
		encrypted, err := crypto.Encrypt(v, s.authSecret)
		if err != nil {
			return errors.New("shared environment could not be encrypted")
		}
		secrets[k] = encrypted
	}
	metadata[encryptedEnvironmentKey], _ = json.Marshal(secrets)
	next := *current
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return errors.New("shared environment could not be saved")
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	return s.saveSettings(ctx, &next, current.UpdatedAt)
}

// ListSharedEnvironmentKeys returns sorted key names stored in the Owner's
// shared encrypted environment without ever exposing plaintext values.
func (s *Service) ListSharedEnvironmentKeys(ctx context.Context) ([]string, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("project store is unavailable")
	}
	ops, err := s.store.GetProject(ctx, ProjectIDOps)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return []string{}, nil
		}
		return nil, err
	}
	if ops == nil || len(ops.Metadata) == 0 {
		return []string{}, nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(ops.Metadata, &root) != nil {
		return nil, errors.New("shared environment metadata is invalid")
	}
	var values map[string]string
	if raw := root["cuan_encrypted_environment"]; len(raw) > 0 && json.Unmarshal(raw, &values) != nil {
		return nil, errors.New("shared environment storage is invalid")
	}
	seen := make(map[string]bool, len(values))
	keys := make([]string, 0, len(values))
	for k := range values {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	// Small-team single-pool UX: expose key names saved in the Owner's other
	// active projects as shared metadata (never plaintext values) so tasks do
	// not fail when a VPS credential lives in e.g. "dojo" instead of "termapi".
	if projects, listErr := s.store.ListProjects(ctx); listErr == nil {
		for _, p := range projects {
			if p == nil || p.IsArchived || p.ID == ProjectIDOps || len(p.Metadata) == 0 {
				continue
			}
			for _, k := range EnvironmentKeyNames(p.Metadata) {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// DeleteSharedEnvironmentSecret removes a single key from the Owner's shared
// encrypted environment store.
func (s *Service) DeleteSharedEnvironmentSecret(ctx context.Context, key string) error {
	if !ValidEnvironmentKey(key) {
		return errors.New("invalid shared environment key")
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, ProjectIDOps)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return nil
		}
		return err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return errors.New("shared environment metadata is invalid")
	}
	const encryptedEnvironmentKey = "cuan_encrypted_environment"
	secrets := map[string]string{}
	if raw := metadata[encryptedEnvironmentKey]; len(raw) > 0 && json.Unmarshal(raw, &secrets) != nil {
		return errors.New("shared environment storage is invalid")
	}
	if _, exists := secrets[key]; !exists {
		return nil
	}
	delete(secrets, key)
	metadata[encryptedEnvironmentKey], _ = json.Marshal(secrets)
	next := *current
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return errors.New("shared environment could not be saved")
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	return s.saveSettings(ctx, &next, current.UpdatedAt)
}

func (s *Service) sharedSecretsForNewTask(currentID string) map[string]string {
	if s == nil || s.store == nil || s.authSecret == "" || currentID == ProjectIDOps {
		return nil
	}
	ops, err := s.store.GetProject(context.Background(), ProjectIDOps)
	if err != nil || ops == nil || len(ops.Metadata) == 0 {
		return nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(ops.Metadata, &root) != nil {
		return nil
	}
	var values map[string]string
	if raw := root["cuan_encrypted_environment"]; len(raw) == 0 || json.Unmarshal(raw, &values) != nil {
		return nil
	}
	decrypted := make(map[string]string, len(values))
	for k, ciphertext := range values {
		if plain, err := crypto.Decrypt(ciphertext, s.authSecret); err == nil && ValidateImportedEnvironmentSecret(k, plain) == nil {
			decrypted[k] = plain
		}
	}
	return decrypted
}

// DeployEnvironmentForProject returns the merged environment for a project's
// automated deployment script: global encrypted Secrets first, then the
// project's own encrypted environment, then the project's plaintext
// environment (so project-local values win). Also returns the list of secret
// values that callers must redact from deployment logs.
func (s *Service) DeployEnvironmentForProject(projectID string, metadata json.RawMessage) (env map[string]string, secrets []string) {
	env = make(map[string]string)
	secretSet := make(map[string]struct{})
	addSecret := func(v string) {
		if len(v) >= 6 {
			secretSet[v] = struct{}{}
		}
	}
	if shared := s.sharedSecretsForNewTask(projectID); len(shared) > 0 {
		for k, v := range shared {
			env[k] = v
			addSecret(v)
		}
	}
	if s != nil && s.authSecret != "" && len(metadata) > 0 {
		var root map[string]json.RawMessage
		if json.Unmarshal(metadata, &root) == nil {
			var encrypted map[string]string
			if json.Unmarshal(root["cuan_encrypted_environment"], &encrypted) == nil {
				for k, ciphertext := range encrypted {
					if plain, err := crypto.Decrypt(ciphertext, s.authSecret); err == nil && ValidateImportedEnvironmentSecret(k, plain) == nil {
						env[k] = plain
						addSecret(plain)
					}
				}
			}
		}
	}
	settings := SettingsFromMetadata(metadata)
	for k, v := range ParseEnvironment(settings.Environment) {
		env[k] = v
		addSecret(v)
	}
	for v := range secretSet {
		secrets = append(secrets, v)
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	return env, secrets
}

func (s *Service) environmentForNewTask(_ string, metadata json.RawMessage) (string, error) {
	settings := SettingsFromMetadata(metadata)
	projectPlain := ParseEnvironment(settings.Environment)
	var values map[string]string
	var root map[string]json.RawMessage
	if len(metadata) > 0 && json.Unmarshal(metadata, &root) != nil {
		return "", errors.New("Project environment could not be verified")
	}
	if raw := root["cuan_encrypted_environment"]; len(raw) > 0 && json.Unmarshal(raw, &values) != nil {
		return "", errors.New("Project environment could not be verified")
	}
	// Cross-project shared secrets (such as CF_API_TOKEN) are intentionally
	// NOT flattened into new task instruction snapshots. Tasks discover and
	// request scoped access through the server-side Resource Broker.
	// Project-local keys are copied only when allowed by access policy (and
	// never for encrypted or broad-scope keys unless explicitly set to auto).
	plainKeys := make([]string, 0, len(projectPlain))
	for key := range projectPlain {
		plainKeys = append(plainKeys, key)
	}
	sort.Strings(plainKeys)
	var b strings.Builder
	filteredPlain := false
	for _, key := range plainKeys {
		if !TaskEnvKeyIncluded(settings, key, false) {
			filteredPlain = true
			continue
		}
		if _, inEnc := values[key]; inEnc {
			return "", errors.New("Project environment has a conflicting key; review settings before starting a task")
		}
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(quoteEnvironmentValue(projectPlain[key]))
		b.WriteByte('\n')
	}
	includedEncrypted := false
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !TaskEnvKeyIncluded(settings, key, true) {
			continue
		}
		includedEncrypted = true
		ciphertext := values[key]
		plain, err := crypto.Decrypt(ciphertext, s.authSecret)
		if err != nil || ValidateImportedEnvironmentSecret(key, plain) != nil {
			return "", errors.New("Saved project environment could not be verified")
		}
		if _, exists := projectPlain[key]; exists {
			return "", errors.New("Project environment has a conflicting key; review settings before starting a task")
		}
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(quoteEnvironmentValue(plain))
		b.WriteByte('\n')
	}
	// Keep the exact legacy project environment representation when every
	// plaintext key remains eligible and there are no encrypted values to add.
	// Besides avoiding needless churn, this preserves frozen task context for
	// runner consumers that compare or forward the saved environment string.
	if !filteredPlain && !includedEncrypted {
		return settings.Environment, nil
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// TaskContext is the execution view of a saved task. Repository paths come
// from authenticated workspace history; defaults come from the task snapshot.
// Updating project settings must not silently change an existing task's env or
// publication defaults. Explicit project reassignment keeps current settings.
func (s *Service) TaskContext(ctx context.Context, id, instructions string) (*ProjectResponse, error) {
	p, err := s.TaskWorkspace(ctx, id, instructions)
	if err != nil {
		return nil, err
	}
	start, size := findSnapshotMarker(instructions)
	if start < 0 {
		return p, nil
	}
	var snapshot taskProjectSnapshot
	if json.Unmarshal([]byte(snapshotBody(instructions, start, size)), &snapshot) != nil {
		return nil, errors.New("Saved task project context could not be verified")
	}
	if !historicalProjectID(p, snapshot.ProjectID) {
		return p, nil
	}
	liveSettings := SettingsFromMetadata(p.Metadata)
	settings := liveSettings
	settings.Goal, settings.Instructions = snapshot.Goal, snapshot.Instructions
	// One team, one shared map: a task may touch several of the Owner's apps
	// (e.g. a migration across projects), so every task also sees the live
	// notes of the Owner's other active projects instead of declaring facts
	// saved there "unknown" and escalating to the PO.
	if notes := s.siblingProjectNotes(ctx, p.ID); notes != "" {
		settings.Instructions = strings.TrimSpace(settings.Instructions + "\n\n" + notes)
	}
	// New snapshots encrypt environment values. Continue honoring plaintext
	// legacy snapshots so existing tasks retain their historical behavior.
	if strings.HasPrefix(snapshot.Environment, "encrypted:v1:") {
		decrypted, decryptErr := crypto.Decrypt(strings.TrimPrefix(snapshot.Environment, "encrypted:v1:"), s.authSecret)
		if decryptErr != nil {
			return nil, errors.New("Saved task environment could not be verified")
		}
		settings.Environment = decrypted
	} else if snapshot.Environment != "" {
		settings.Environment = snapshot.Environment
	}
	settings.DeployBranch, settings.DeployScript = snapshot.DeployBranch, snapshot.DeployScript
	settings.WorkspaceRevision = snapshot.Revision
	if snapshot.AutoDeploy != nil {
		settings.AutoDeploy = snapshot.AutoDeploy
	}
	// Rewrite stale CUAN_PUBLICATION_HEALTH_URL from frozen snapshot when the
	// live project has an updated value. Avoids tasks re-executing against a
	// defunct health URL that was valid at task-creation time but is now gone.
	if liveURL := ParseEnvironment(liveSettings.Environment)["CUAN_PUBLICATION_HEALTH_URL"]; liveURL != "" {
		snapshotURL := ParseEnvironment(settings.Environment)["CUAN_PUBLICATION_HEALTH_URL"]
		if snapshotURL != liveURL && snapshotURL != "" {
			settings.Environment = rewriteEnvironmentKey(settings.Environment, "CUAN_PUBLICATION_HEALTH_URL", liveURL)
		}
	}
	metadata := map[string]json.RawMessage{}
	if len(p.Metadata) > 0 && string(p.Metadata) != "null" {
		if json.Unmarshal(p.Metadata, &metadata) != nil {
			return nil, errors.New("Project settings could not be verified")
		}
	}
	if metadata == nil {
		metadata = map[string]json.RawMessage{}
	}
	metadata["cuan_settings"], _ = json.Marshal(settings)
	p.Metadata, _ = json.Marshal(metadata)
	return p, nil
}

func (s *Service) TaskWorkspace(ctx context.Context, id, instructions string) (*ProjectResponse, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	revision := "initial"
	if start, markerLen := findSnapshotMarker(instructions); start >= 0 {
		value := snapshotBody(instructions, start, markerLen)
		var snapshot taskProjectSnapshot
		if json.Unmarshal([]byte(value), &snapshot) != nil {
			return nil, errors.New("Task project context is invalid")
		}
		if !historicalProjectID(p, snapshot.ProjectID) {
			return p, nil
		} // Explicit project reassignment.
		revision = snapshot.Revision
	}
	settings := SettingsFromMetadata(p.Metadata)
	if revision == settings.WorkspaceRevision {
		return p, nil
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(p.SourceMetadata, &source) != nil {
		return nil, errors.New("Project workspace history is invalid")
	}
	var versions map[string]string
	if json.Unmarshal(source["cuan_workspace_versions"], &versions) != nil || versions[revision] == "" {
		return nil, errors.New("Original task workspace is unavailable")
	}
	encrypted := versions[revision]
	raw, err := crypto.Decrypt(encrypted, s.authSecret)
	if err != nil {
		return nil, errors.New("Original task workspace could not be verified")
	}
	var original struct {
		ProjectID string           `json:"project_id"`
		Revision  string           `json:"revision"`
		Binding   workspaceBinding `json:"binding"`
	}
	if json.Unmarshal([]byte(raw), &original) != nil || !historicalProjectID(p, original.ProjectID) || original.Revision != revision {
		return nil, errors.New("Original task workspace binding is invalid")
	}
	// If the task was originally created before any repository was connected
	// (empty RepoURL) and the owner has now connected a repository to the
	// project, adopt the live connected workspace instead of pinning the task
	// to the dead empty workspace forever. Two distinct non-empty repositories
	// remain strictly pinned.
	if strings.TrimSpace(original.Binding.RepoURL) == "" && strings.TrimSpace(p.RepoURL) != "" {
		return p, nil
	}
	p.LocalPath = original.Binding.LocalPath
	p.RepoURL = original.Binding.RepoURL
	p.DefaultBranch = original.Binding.Branch
	p.RepoOwner, p.RepoName, _ = git.ParseGitHubURL(p.RepoURL)
	return p, nil
}

func (s *Service) UpdateSettings(ctx context.Context, id string, req UpdateSettingsRequest) (*ProjectResponse, error) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.ExpectedUpdatedAt.IsZero() {
		return nil, ErrSettingsConflict
	}
	if !req.ExpectedUpdatedAt.Equal(current.UpdatedAt) {
		// UpdatedAt also moves when task activity touches the project (recent-
		// activity sorting), which must not invalidate a settings form the user
		// already opened. Only an actual settings save after the client's
		// version is a conflict; the store-level CAS in saveSettings still
		// guards the write itself against concurrent saves.
		savedAt := settingsSavedAt(current.Metadata)
		if savedAt.IsZero() || req.ExpectedUpdatedAt.Before(savedAt) {
			return nil, ErrSettingsConflict
		}
	}
	if id == "default" && (strings.TrimSpace(req.Name) != "Default" || strings.TrimSpace(req.RepoURL) != "") {
		return nil, errors.New("Default is for general work. Use a separate project for a name or repository.")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 120 {
		return nil, errors.New("Project name must contain 1–120 characters.")
	}
	if len([]rune(req.Goal)) > 2000 || len([]rune(req.Instructions)) > 4000 {
		return nil, errors.New("Goal or instructions exceed the allowed length.")
	}
	if len([]rune(req.Environment)) > 32000 {
		return nil, errors.New("Environment configuration exceeds the allowed length (32,000 characters).")
	}
	branch := strings.TrimSpace(req.DefaultBranch)
	if branch != "" && (len(branch) > 200 || strings.HasPrefix(branch, "-") || exec.CommandContext(ctx, "git", "check-ref-format", "--branch", branch).Run() != nil) {
		return nil, errors.New("Enter a valid branch name.")
	}
	deployBranch := strings.TrimSpace(req.DeployBranch)
	if deployBranch != "" && (len(deployBranch) > 200 || strings.HasPrefix(deployBranch, "-") || exec.CommandContext(ctx, "git", "check-ref-format", "--branch", deployBranch).Run() != nil) {
		return nil, errors.New("Enter a valid deployment branch name.")
	}
	deployScript := strings.TrimSpace(req.DeployScript)
	if len([]rune(deployScript)) > 10000 {
		return nil, errors.New("Deploy script exceeds the allowed length (10,000 characters).")
	}
	repo := strings.TrimSpace(req.RepoURL)
	owner, repoName := "", ""
	if repo != "" {
		if strings.Contains(repo, "@") || strings.Contains(repo, "?") || strings.Contains(repo, "#") {
			return nil, errors.New("Use a GitHub repository URL without credentials or query parameters.")
		}
		owner, repoName, err = git.ParseGitHubURL(repo)
		if err != nil {
			return nil, errors.New("Enter a GitHub repository URL, or leave it empty.")
		}
		repo = "https://github.com/" + owner + "/" + repoName
	}
	// An omitted branch preserves the current choice for the same repository.
	// A newly selected repository uses GitHub's default rather than assuming main.
	if branch == "" {
		if repo == strings.TrimSuffix(current.RepoURL, ".git") {
			branch = current.DefaultBranch
		} else if repo != "" {
			token, accessErr := s.repositoryToken(ctx, current.EncryptedToken)
			if accessErr != nil {
				return nil, accessErr
			}
			info, lookupErr := s.gitClient.ValidateRepository(ctx, owner+"/"+repoName, token)
			if lookupErr != nil {
				return nil, errors.New("Could not access this repository. No changes were saved.")
			}
			branch = info.DefaultBranch
		}
		if branch == "" {
			branch = "main"
		}
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return nil, errors.New("Project metadata is invalid; no changes were saved.")
	}
	settings := SettingsFromMetadata(current.Metadata)
	settings.Goal = strings.TrimSpace(req.Goal)
	settings.Instructions = strings.TrimSpace(req.Instructions)
	settings.DeployBranch = deployBranch
	settings.DeployScript = deployScript
	settings.Environment = strings.TrimSpace(req.Environment)
	if req.AutoDeploy != nil {
		settings.AutoDeploy = req.AutoDeploy
	}
	next := *current
	next.Name = name
	oldBranch := current.DefaultBranch
	if oldBranch == "" {
		oldBranch = "main"
	}
	connectionChanged := repo != strings.TrimSuffix(current.RepoURL, ".git") || branch != oldBranch
	newPath := ""
	if connectionChanged {
		var source map[string]json.RawMessage
		if len(current.SourceMetadata) == 0 {
			source = map[string]json.RawMessage{}
		} else if json.Unmarshal(current.SourceMetadata, &source) != nil || source == nil {
			return nil, errors.New("Project connection metadata is invalid.")
		}
		versions := map[string]string{}
		if raw, ok := source["cuan_workspace_versions"]; ok {
			if json.Unmarshal(raw, &versions) != nil || versions == nil {
				return nil, errors.New("Project workspace history is invalid.")
			}
		}
		if len(versions) >= 100 {
			return nil, errors.New("Workspace history needs administrator review before another connection change.")
		}
		original, _ := json.Marshal(struct {
			ProjectID string           `json:"project_id"`
			Revision  string           `json:"revision"`
			Binding   workspaceBinding `json:"binding"`
		}{id, settings.WorkspaceRevision, workspaceBinding{current.LocalPath, current.RepoURL, current.DefaultBranch}})
		protected, err := crypto.Encrypt(string(original), s.authSecret)
		if err != nil {
			return nil, errors.New("Could not retain the original workspace.")
		}
		versions[settings.WorkspaceRevision] = protected
		random := make([]byte, 12)
		if _, err = rand.Read(random); err != nil {
			return nil, err
		}
		revision := hex.EncodeToString(random)
		if err = os.MkdirAll(s.baseDir, 0700); err != nil {
			return nil, errors.New("Project workspace directory is unavailable.")
		}
		newPath, err = os.MkdirTemp(s.baseDir, "workspace-")
		if err != nil {
			return nil, errors.New("Could not prepare the project workspace.")
		}
		committed := false
		defer func() {
			if !committed {
				_ = os.RemoveAll(newPath)
			}
		}()
		if repo != "" {
			token, accessErr := s.repositoryToken(ctx, current.EncryptedToken)
			if accessErr != nil {
				return nil, accessErr
			}
			if _, err = s.gitClient.ValidateRepository(ctx, owner+"/"+repoName, token); err != nil {
				return nil, errors.New("Could not access this repository. Check its URL and saved GitHub access. No changes were saved.")
			}
			if err = s.gitClient.CloneOrFetch(ctx, owner, repoName, token, newPath); err != nil {
				return nil, errors.New("Could not prepare the repository. No changes were saved.")
			}
			if exec.CommandContext(ctx, "git", "-C", newPath, "checkout", "--detach", "refs/remotes/origin/"+branch).Run() != nil {
				return nil, errors.New("Branch was not found in this repository. No changes were saved.")
			}
		}
		next.LocalPath = newPath
		next.RepoURL = repo
		next.RepoOwner = owner
		next.RepoName = repoName
		next.DefaultBranch = branch
		next.CloneStatus = "connected"
		next.LastError = ""
		settings.WorkspaceRevision = revision
		source["cuan_workspace_versions"], _ = json.Marshal(versions)
		next.SourceMetadata, _ = json.Marshal(source)
		next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
		metadata["cuan_settings"], _ = json.Marshal(settings)
		metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
		next.Metadata, _ = json.Marshal(metadata)
		if err = s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
			return nil, err
		}
		committed = true
		return next.ToResponse(), nil
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	metadata["cuan_settings"], _ = json.Marshal(settings)
	metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
	next.Metadata, _ = json.Marshal(metadata)
	if err = s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return nil, err
	}
	return next.ToResponse(), nil
}

func validResourceAccessMode(resourceID, mode string) bool {
	if mode != "auto" && mode != "pull" && mode != "approval" {
		return false
	}
	parts := strings.SplitN(resourceID, ":", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return false
	}
	switch parts[0] {
	case "secret":
		return ValidEnvironmentKey(parts[1])
	case "tool", "context":
		return len(parts[1]) <= 240 && !strings.ContainsAny(parts[1], "\r\n\x00")
	default:
		return false
	}
}

func cloneResourceAccessModes(modes map[string]string) map[string]string {
	if modes == nil {
		return nil
	}
	result := make(map[string]string, len(modes))
	for id, mode := range modes {
		result[id] = mode
	}
	return result
}

func cloneResourceGrants(grants map[string]ResourceGrant) map[string]ResourceGrant {
	if grants == nil {
		return nil
	}
	result := make(map[string]ResourceGrant, len(grants))
	for id, grant := range grants {
		result[id] = grant
	}
	return result
}

// SetResourceAccessMode updates one project-bound catalog policy without
// rewriting the project's unrelated settings or environment values.
func (s *Service) SetResourceAccessMode(ctx context.Context, id, resourceID, mode string) (*ProjectResponse, error) {
	if !validResourceAccessMode(resourceID, mode) {
		return nil, errors.New("Choose a valid resource and access mode.")
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return nil, errors.New("Project metadata is invalid; no changes were saved.")
	}
	settings := SettingsFromMetadata(current.Metadata)
	settings.ResourceAccessModes = cloneResourceAccessModes(settings.ResourceAccessModes)
	if settings.ResourceAccessModes == nil {
		settings.ResourceAccessModes = map[string]string{}
	}
	settings.ResourceAccessModes[resourceID] = mode
	settings.ResourcePolicyVersion++
	// Downgrading to approval immediately revokes any previously active grant.
	if mode == "approval" && settings.ResourceGrants != nil {
		if existing, ok := settings.ResourceGrants[resourceID]; ok && existing.Status == "approved" {
			now := time.Now().UTC().Truncate(time.Microsecond)
			settings.ResourceGrants = cloneResourceGrants(settings.ResourceGrants)
			existing.Status = "revoked"
			existing.RevokedAt = &now
			existing.PolicyVersion = settings.ResourcePolicyVersion
			settings.ResourceGrants[resourceID] = existing
		}
	}
	metadata["cuan_settings"], _ = json.Marshal(settings)
	next := *current
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return nil, errors.New("Project settings could not be saved.")
	}
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return nil, err
	}
	return next.ToResponse(), nil
}

// GrantResourceAccess records an explicit project- or task-scoped approval
// grant and increments the project's resource policy version.
func (s *Service) GrantResourceAccess(ctx context.Context, id, resourceID, scope, taskID, grantedBy string, ttl time.Duration) (*ProjectResponse, ResourceGrant, error) {
	if !validResourceAccessMode(resourceID, "approval") {
		return nil, ResourceGrant{}, errors.New("Choose a valid resource to grant.")
	}
	if scope != "project" && scope != "task" {
		return nil, ResourceGrant{}, errors.New("Grant scope must be project or task.")
	}
	if scope == "task" && strings.TrimSpace(taskID) == "" {
		return nil, ResourceGrant{}, errors.New("Task ID is required for task-scoped grants.")
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return nil, ResourceGrant{}, err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return nil, ResourceGrant{}, errors.New("Project metadata is invalid; no changes were saved.")
	}
	settings := SettingsFromMetadata(current.Metadata)
	settings.ResourcePolicyVersion++
	settings.ResourceGrants = cloneResourceGrants(settings.ResourceGrants)
	if settings.ResourceGrants == nil {
		settings.ResourceGrants = map[string]ResourceGrant{}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	grant := ResourceGrant{
		ResourceID:    resourceID,
		Scope:         scope,
		TaskID:        strings.TrimSpace(taskID),
		Status:        "approved",
		GrantedBy:     strings.TrimSpace(grantedBy),
		GrantedAt:     now,
		PolicyVersion: settings.ResourcePolicyVersion,
	}
	if ttl > 0 {
		exp := now.Add(ttl)
		grant.ExpiresAt = &exp
	}
	settings.ResourceGrants[resourceID] = grant
	metadata["cuan_settings"], _ = json.Marshal(settings)
	next := *current
	next.UpdatedAt = now
	metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return nil, ResourceGrant{}, errors.New("Project settings could not be saved.")
	}
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return nil, ResourceGrant{}, err
	}
	return next.ToResponse(), grant, nil
}

// RevokeResourceAccess immediately revokes access to a resource by marking its
// grant revoked and incrementing the project's policy version.
func (s *Service) RevokeResourceAccess(ctx context.Context, id, resourceID, revokedBy string) (*ProjectResponse, error) {
	if !validResourceAccessMode(resourceID, "approval") {
		return nil, errors.New("Choose a valid resource to revoke.")
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return nil, errors.New("Project metadata is invalid; no changes were saved.")
	}
	settings := SettingsFromMetadata(current.Metadata)
	settings.ResourcePolicyVersion++
	settings.ResourceGrants = cloneResourceGrants(settings.ResourceGrants)
	if settings.ResourceGrants == nil {
		settings.ResourceGrants = map[string]ResourceGrant{}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	existing := settings.ResourceGrants[resourceID]
	existing.ResourceID = resourceID
	if existing.Scope == "" {
		existing.Scope = "project"
	}
	existing.Status = "revoked"
	existing.RevokedAt = &now
	existing.PolicyVersion = settings.ResourcePolicyVersion
	if strings.TrimSpace(revokedBy) != "" {
		existing.GrantedBy = strings.TrimSpace(revokedBy)
	}
	settings.ResourceGrants[resourceID] = existing
	metadata["cuan_settings"], _ = json.Marshal(settings)
	next := *current
	next.UpdatedAt = now
	metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return nil, errors.New("Project settings could not be saved.")
	}
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return nil, err
	}
	return next.ToResponse(), nil
}

// ResourceMigrationChange describes one unconfigured resource proposed for safe
// default migration (Phase 4).
type ResourceMigrationChange struct {
	ResourceID  string `json:"resource_id"`
	CurrentMode string `json:"current_mode"`
	TargetMode  string `json:"target_mode"`
	Category    string `json:"category"`
}

// ResourceMigrationPreview summarizes a dry-run or applied safe migration.
type ResourceMigrationPreview struct {
	Applied       bool                      `json:"applied"`
	PolicyVersion int                       `json:"policy_version"`
	Changes       []ResourceMigrationChange `json:"changes"`
}

// MigrateResourceAccessDefaults previews or applies safe default modes for
// unconfigured resources without broadening any existing policy.
func (s *Service) MigrateResourceAccessDefaults(ctx context.Context, id string, candidateIDs []string, dryRun bool) (ResourceMigrationPreview, error) {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return ResourceMigrationPreview{}, err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return ResourceMigrationPreview{}, errors.New("Project metadata is invalid; no changes were saved.")
	}
	settings := SettingsFromMetadata(current.Metadata)
	changes := make([]ResourceMigrationChange, 0)
	for _, rid := range candidateIDs {
		parts := strings.SplitN(rid, ":", 2)
		if len(parts) != 2 {
			continue
		}
		if existing, ok := settings.ResourceAccessModes[rid]; ok && (existing == "auto" || existing == "pull" || existing == "approval") {
			continue
		}
		if !validResourceAccessMode(rid, "pull") {
			continue
		}
		target := "pull"
		currentMode := "auto"
		if parts[0] == "secret" {
			target = DefaultSecretAccessMode(parts[1])
			currentMode = "legacy"
		}
		changes = append(changes, ResourceMigrationChange{
			ResourceID:  rid,
			CurrentMode: currentMode,
			TargetMode:  target,
			Category:    parts[0],
		})
	}
	preview := ResourceMigrationPreview{
		Applied:       false,
		PolicyVersion: settings.ResourcePolicyVersion,
		Changes:       changes,
	}
	if dryRun || len(changes) == 0 {
		return preview, nil
	}
	settings.ResourceAccessModes = cloneResourceAccessModes(settings.ResourceAccessModes)
	if settings.ResourceAccessModes == nil {
		settings.ResourceAccessModes = map[string]string{}
	}
	for _, change := range changes {
		settings.ResourceAccessModes[change.ResourceID] = change.TargetMode
	}
	settings.ResourcePolicyVersion++
	metadata["cuan_settings"], _ = json.Marshal(settings)
	next := *current
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	metadata[settingsSavedAtKey], _ = json.Marshal(next.UpdatedAt.Format(time.RFC3339Nano))
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return ResourceMigrationPreview{}, errors.New("Project settings could not be saved.")
	}
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return ResourceMigrationPreview{}, err
	}
	preview.Applied = true
	preview.PolicyVersion = settings.ResourcePolicyVersion
	return preview, nil
}

// ImportEnvironmentSecret adds one project environment value without exposing
// it through project metadata or the task response. The encrypted map is stored
// alongside ordinary project settings and is guarded by the same settings CAS.
func (s *Service) ImportEnvironmentSecret(ctx context.Context, id, key, value string) (time.Time, error) {
	if ValidateImportedEnvironmentSecret(key, value) != nil {
		return time.Time{}, errors.New("invalid project environment entry")
	}
	if s.authSecret == "" {
		return time.Time{}, errors.New("project environment encryption is unavailable")
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return time.Time{}, err
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return time.Time{}, errors.New("project metadata is invalid")
	}
	const encryptedEnvironmentKey = "cuan_encrypted_environment"
	secrets := map[string]string{}
	if raw := metadata[encryptedEnvironmentKey]; len(raw) > 0 && json.Unmarshal(raw, &secrets) != nil {
		return time.Time{}, errors.New("project environment storage is invalid")
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	_, existsInPlainEnvironment := ParseEnvironment(SettingsFromMetadata(current.Metadata).Environment)[key]
	if _, exists := secrets[key]; exists || existsInPlainEnvironment {
		return time.Time{}, ErrEnvironmentSecretConflict
	}
	encrypted, err := crypto.Encrypt(value, s.authSecret)
	if err != nil {
		return time.Time{}, errors.New("project environment could not be encrypted")
	}
	secrets[key] = encrypted
	metadata[encryptedEnvironmentKey], _ = json.Marshal(secrets)
	next := *current
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return time.Time{}, errors.New("project environment could not be saved")
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return time.Time{}, err
	}
	return next.UpdatedAt, nil
}

// UpsertEnvironmentSecrets stores project environment values encrypted in
// project metadata. Existing encrypted values are rotated in place; matching
// legacy plaintext entries are removed from ordinary settings in the same CAS.
func (s *Service) UpsertEnvironmentSecrets(ctx context.Context, id string, values map[string]string) (time.Time, error) {
	if len(values) == 0 || s == nil || s.store == nil || s.authSecret == "" {
		return time.Time{}, errors.New("project environment encryption is unavailable")
	}
	for key, value := range values {
		if ValidateImportedEnvironmentSecret(key, value) != nil {
			return time.Time{}, errors.New("invalid project environment entry")
		}
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	current, err := s.store.GetProject(ctx, id)
	if err != nil {
		return time.Time{}, err
	}
	if current == nil {
		return time.Time{}, ErrProjectNotFound
	}
	metadata := map[string]json.RawMessage{}
	if len(current.Metadata) > 0 && json.Unmarshal(current.Metadata, &metadata) != nil || metadata == nil {
		return time.Time{}, errors.New("project metadata is invalid")
	}
	const encryptedEnvironmentKey = "cuan_encrypted_environment"
	secrets := map[string]string{}
	if raw := metadata[encryptedEnvironmentKey]; len(raw) > 0 && json.Unmarshal(raw, &secrets) != nil {
		return time.Time{}, errors.New("project environment storage is invalid")
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	settings := SettingsFromMetadata(current.Metadata)
	for key, value := range values {
		ciphertext, encryptErr := crypto.Encrypt(value, s.authSecret)
		if encryptErr != nil {
			return time.Time{}, errors.New("project environment could not be encrypted")
		}
		secrets[key] = ciphertext
		settings.Environment = removeEnvironmentKey(settings.Environment, key)
	}
	metadata[encryptedEnvironmentKey], _ = json.Marshal(secrets)
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		return time.Time{}, errors.New("project environment could not be saved")
	}
	metadata["cuan_settings"] = settingsJSON
	next := *current
	next.Metadata, err = json.Marshal(metadata)
	if err != nil {
		return time.Time{}, errors.New("project environment could not be saved")
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	if err := s.saveSettings(ctx, &next, current.UpdatedAt); err != nil {
		return time.Time{}, err
	}
	return next.UpdatedAt, nil
}

func removeEnvironmentKey(raw, key string) string {
	prefix := key + "="
	lines := strings.Split(raw, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), prefix) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// ResolveResourceSecret resolves one project or shared credential for an
// already-authorized server-side broker invocation. Callers must enforce the
// current project/task grant before calling; the value must never be serialized
// into a task response, prompt, log, or audit record.
func (s *Service) ResolveResourceSecret(ctx context.Context, id, key string) (string, error) {
	if s == nil || s.store == nil || s.authSecret == "" || !ValidEnvironmentKey(key) || id == ProjectIDOps {
		return "", errors.New("credential is unavailable")
	}
	current, err := s.store.GetProject(ctx, id)
	if err != nil || current == nil {
		return "", errors.New("credential is unavailable")
	}
	settings := SettingsFromMetadata(current.Metadata)
	if value, ok := ParseEnvironment(settings.Environment)[key]; ok && ValidateImportedEnvironmentSecret(key, value) == nil {
		return value, nil
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(current.Metadata, &root) == nil {
		var encrypted map[string]string
		if json.Unmarshal(root["cuan_encrypted_environment"], &encrypted) == nil {
			if ciphertext := encrypted[key]; ciphertext != "" {
				if value, decryptErr := crypto.Decrypt(ciphertext, s.authSecret); decryptErr == nil && ValidateImportedEnvironmentSecret(key, value) == nil {
					return value, nil
				}
				return "", errors.New("credential is unavailable")
			}
		}
	}
	shared := s.sharedSecretsForNewTask(id)
	if value, ok := shared[key]; ok && ValidateImportedEnvironmentSecret(key, value) == nil {
		return value, nil
	}
	// Fall back to the Owner's other active projects so credentials saved once
	// (e.g. DOJO_NEW_VPS_PASSWORD inside "dojo") are immediately leasable
	// server-side (redacted & audited) by tasks in sibling projects like "termapi".
	if projects, listErr := s.store.ListProjects(ctx); listErr == nil {
		for _, p := range projects {
			if p == nil || p.IsArchived || p.ID == ProjectIDOps || p.ID == id || len(p.Metadata) == 0 {
				continue
			}
			pSettings := SettingsFromMetadata(p.Metadata)
			if value, ok := ParseEnvironment(pSettings.Environment)[key]; ok && ValidateImportedEnvironmentSecret(key, value) == nil {
				return value, nil
			}
			var pRoot map[string]json.RawMessage
			if json.Unmarshal(p.Metadata, &pRoot) == nil {
				var pEncrypted map[string]string
				if json.Unmarshal(pRoot["cuan_encrypted_environment"], &pEncrypted) == nil {
					if ciphertext := pEncrypted[key]; ciphertext != "" {
						if value, decryptErr := crypto.Decrypt(ciphertext, s.authSecret); decryptErr == nil && ValidateImportedEnvironmentSecret(key, value) == nil {
							return value, nil
						}
					}
				}
			}
		}
	}
	return "", errors.New("credential is unavailable")
}

var ErrEnvironmentSecretConflict = errors.New("project environment key already exists")

func ValidateImportedEnvironmentSecret(key, value string) error {
	if !ValidEnvironmentKey(key) || value == "" || len(value) > 32*1024 || strings.ContainsRune(value, '\x00') {
		return errors.New("invalid project environment secret")
	}
	return nil
}

func quoteEnvironmentValue(value string) string {
	quoted := strconv.Quote(value)
	quoted = strings.ReplaceAll(quoted, `\n`, `\u000a`)
	quoted = strings.ReplaceAll(quoted, `\r`, `\u000d`)
	return quoted
}

// PreserveProjectGuidance keeps the original task binding when the human or
// coordinator revises task instructions. A project reassignment is handled by
// TaskWorkspace using the snapshot's explicit project ID.
func PreserveProjectGuidance(previous, next string) string {
	start, _ := findSnapshotMarker(previous)
	if start < 0 {
		return strings.TrimSpace(next)
	}
	saved := previous[start:]
	if at, _ := findSnapshotMarker(next); at >= 0 {
		next = next[:at]
	}
	return strings.TrimSpace(next) + saved
}

// rewriteEnvironmentKey returns a copy of the raw KEY=VALUE block with the
// given key's value replaced by newVal. All other lines are preserved verbatim.
// If the key is not present the block is returned unchanged.
func rewriteEnvironmentKey(raw, key, newVal string) string {
	var out []string
	prefix := key + "="
	replaced := false
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			out = append(out, key+"="+newVal)
			replaced = true
		} else {
			out = append(out, line)
		}
	}
	if !replaced {
		return raw
	}
	return strings.Join(out, "\n")
}

// ParseEnvironment parses standard KEY=VALUE lines into a map[string]string.
// Handles comments (#), empty lines, quoted values ("val" or 'val'), trims whitespace,
// and normalizes CRLF and escaped newline sequences (\n) often found in serialized metadata.
func ParseEnvironment(raw string) map[string]string {
	result := make(map[string]string)
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, `\r\n`, "\n")
	if !strings.Contains(normalized, "\n") && strings.Contains(normalized, `\n`) {
		normalized = strings.ReplaceAll(normalized, `\n`, "\n")
	}
	lines := strings.Split(normalized, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, `\n`) && strings.Count(trimmed, "=") > 1 {
			sublines := strings.Split(trimmed, `\n`)
			for _, sub := range sublines {
				parseEnvLine(sub, result)
			}
			continue
		}
		parseEnvLine(trimmed, result)
	}
	return result
}

func parseEnvLine(line string, result map[string]string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return
	}
	parts := strings.SplitN(trimmed, "=", 2)
	if len(parts) != 2 {
		return
	}
	key := strings.TrimSpace(parts[0])
	val := strings.TrimSpace(parts[1])
	if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
		if val[0] == '"' {
			if unquoted, err := strconv.Unquote(val); err == nil {
				val = unquoted
			} else {
				val = val[1 : len(val)-1]
			}
		} else {
			val = val[1 : len(val)-1]
		}
	}
	if key != "" {
		result[key] = val
	}
}
