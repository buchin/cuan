package config

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// GitCommit can be populated at build time using ldflags:
// -ldflags "-X github.com/buchin/cuan/internal/config.GitCommit=abc1234"
var GitCommit = ""

// SourceRepository is embedded by release builders, never project environment.
// An unknown source stays empty and cannot identify a project's live result.
var SourceRepository = ""

var buildSourceIdentity = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*/[a-z0-9][a-z0-9_.-]*$`)
var buildRevision = regexp.MustCompile(`^[a-f0-9]{40}$`)

func (c *Config) SourceRepositoryURL() string {
	if c == nil || !buildSourceIdentity.MatchString(c.SourceRepository) {
		return ""
	}
	return "https://github.com/" + c.SourceRepository
}

type Config struct {
	// Empty keeps standalone/embedded operation. Native installations use
	// "api" and a separately supervised "worker" for Inbox execution.
	InboxExecutionRole        string
	Environment               string
	ServerPort                string
	DatabaseURL               string
	DBMaxOpenConns            int
	DBMaxIdleConns            int
	DBConnMaxLifetime         time.Duration
	DBConnMaxIdleTime         time.Duration
	AutoMigrate               bool
	StaticDir                 string
	RunnerInterval            time.Duration
	RunnerID                  string
	RunnerToken               string
	RunnerServerURL           string
	RunnerLeaseDuration       time.Duration
	RunnerMaxLogLines         int
	RunnerDetachedWorkers     bool
	RunnerNativeRelease       bool
	RunnerWorkerRegistryDir   string
	RunnerBinPath             string
	RunnerAutoSupervise       bool
	PreferredCodeRunnerID     string
	PreferredCodeProjectID    string
	InstaboxMachineID         string
	AuthSecret                string
	GitAuthorName             string
	GitAuthorEmail            string
	WorkspacesDir             string
	ProjectsDir               string
	SkillsDir                 string
	AppVersion                string
	CommitSHA                 string
	SourceRepository          string
	DojoWebhookSecret         string
	DojoWaitingListWebhookURL string
	DojoCheckoutURL           string
	SponsorLogosDir           string
	ReadmePath                string
	SponsorsArchiveDir        string
	AutoSyncReadme            bool
	SyncGitCommit             bool
	BaseDomain                string
	CaddyAdminURL             string
	AppMode                   string
	MCPAllowPrivateNetwork    bool
}

func loadEnvFiles() {
	if os.Getenv("CUAN_ENV") == "testing" {
		return
	}
	candidates := []string{".env", filepath.Join("..", ".env"), "/opt/cuan/current/.env"}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(parts[0])
				val := strings.TrimSpace(parts[1])
				if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
					val = val[1 : len(val)-1]
				}
				if _, exists := os.LookupEnv(key); !exists {
					_ = os.Setenv(key, val)
				}
			}
		}
		break
	}
}

func Load() *Config {
	loadEnvFiles()
	sourceRepository := SourceRepository
	if !buildRevision.MatchString(GitCommit) {
		sourceRepository = "" // Runtime/fallback revisions are not build provenance.
	}
	env := getEnv("CUAN_ENV", "development")
	port := getEnv("PORT", "8080")
	dbURL := getEnv("DATABASE_URL", "postgres://cuan:cuan@localhost:5432/cuan?sslmode=disable")
	runnerID := getEnv("CUAN_RUNNER_ID", "runner-01")
	authSecret := getEnv("CUAN_AUTH_SECRET", "dev-secret-change-in-production")
	runnerToken := getEnv("CUAN_RUNNER_TOKEN", authSecret)
	serverURL := getEnv("CUAN_SERVER_URL", "http://localhost:"+port)
	staticDir := getEnv("CUAN_STATIC_DIR", "web/dist")
	gitAuthorName := getEnv("GIT_AUTHOR_NAME", "")
	gitAuthorEmail := getEnv("GIT_AUTHOR_EMAIL", "")
	workspacesDir := getEnv("CUAN_WORKSPACES_DIR", "data/workspaces")
	skillsDir := getEnv("CUAN_SKILLS_DIR", ".agents/skills")
	projectsDir := getEnv("CUAN_PROJECTS_DIR", "")
	if projectsDir == "" && workspacesDir != "" {
		projectsDir = filepath.Join(filepath.Dir(workspacesDir), "projects")
	}
	if projectsDir == "" {
		projectsDir = filepath.Join("data", "projects")
	}
	appVersion := getEnv("CUAN_APP_VERSION", "0.1.0")
	commitSHA := GitCommit
	if commitSHA == "" {
		commitSHA = getEnv("CUAN_COMMIT_SHA", "")
	}
	if commitSHA == "" {
		candidates := []string{
			"release.json",
			filepath.Join("..", "release.json"),
			"/opt/cuan/current/release.json",
		}
		for _, candidate := range candidates {
			if data, err := os.ReadFile(candidate); err == nil && len(data) > 0 {
				var manifest struct {
					SHA string `json:"sha"`
				}
				if json.Unmarshal(data, &manifest) == nil && manifest.SHA != "" {
					commitSHA = manifest.SHA
					break
				}
			}
		}
	}
	dojoWebhookSecret := getEnv("DOJO_WEBHOOK_SECRET", "")
	dojoWaitingListWebhookURL := getEnv("DOJO_WAITING_LIST_WEBHOOK_URL", "")
	dojoCheckoutURL := getEnv("DOJO_CHECKOUT_URL", "https://dojo.cc/checkout/cuan-founding-backer")
	sponsorLogosDir := getEnv("CUAN_SPONSOR_LOGOS_DIR", "data/sponsors/logos")
	readmePath := getEnv("CUAN_README_PATH", "README.md")
	sponsorsArchiveDir := getEnv("CUAN_SPONSORS_ARCHIVE_DIR", "sponsors")
	autoSyncReadme := getEnv("CUAN_AUTO_SYNC_README", "true") != "false"
	syncGitCommit := getEnv("CUAN_SYNC_GIT_COMMIT", "false") == "true"
	baseDomain := getEnv("BASE_DOMAIN", getEnv("CUAN_BASE_DOMAIN", "localhost"))
	if strings.Contains(baseDomain, "dojo.cc") {
		baseDomain = "app.cuan.work"
	}
	caddyAdminURL := getEnv("CADDY_ADMIN_URL", "http://localhost:2019")
	appMode := strings.ToLower(strings.TrimSpace(getEnv("APP_MODE", "marketing")))
	if appMode != "studio" {
		appMode = "marketing"
	}
	mcpAllowPrivateNetwork := strings.EqualFold(strings.TrimSpace(getEnv("CUAN_MCP_ALLOW_PRIVATE_NETWORK", "false")), "true")

	intervalSec, _ := strconv.Atoi(getEnv("CUAN_RUNNER_INTERVAL_SEC", "5"))
	if intervalSec < 1 {
		intervalSec = 5
	}

	leaseSec, _ := strconv.Atoi(getEnv("CUAN_RUNNER_LEASE_DURATION_SEC", "120"))
	if leaseSec < 5 {
		leaseSec = 120
	}

	maxLogLines, _ := strconv.Atoi(getEnv("CUAN_RUNNER_MAX_LOG_LINES", "5000"))
	if maxLogLines < 100 {
		maxLogLines = 5000
	}

	maxOpenConns, _ := strconv.Atoi(getEnv("CUAN_DB_MAX_OPEN_CONNS", "25"))
	if maxOpenConns < 1 {
		maxOpenConns = 25
	}

	maxIdleConns, _ := strconv.Atoi(getEnv("CUAN_DB_MAX_IDLE_CONNS", "10"))
	if maxIdleConns < 1 {
		maxIdleConns = 10
	}

	connMaxLifetime, err := time.ParseDuration(getEnv("CUAN_DB_CONN_MAX_LIFETIME", "5m"))
	if err != nil {
		connMaxLifetime = 5 * time.Minute
	}

	connMaxIdleTime, err := time.ParseDuration(getEnv("CUAN_DB_CONN_MAX_IDLE_TIME", "1m"))
	if err != nil {
		connMaxIdleTime = 1 * time.Minute
	}

	autoMigrate := getEnv("CUAN_AUTO_MIGRATE", "true") != "false"

	runnerDetachedWorkers := getEnv("CUAN_RUNNER_DETACHED_WORKERS", "true") != "false"
	runnerWorkerRegistryDir := getEnv("CUAN_WORKER_REGISTRY_DIR", "/tmp/cuan-workers")
	runnerBinPath := getEnv("CUAN_RUNNER_BIN", "/opt/cuan/current/bin/cuan-runner")
	runnerAutoSupervise := getEnv("CUAN_RUNNER_AUTO_SUPERVISE", "true") != "false"

	return &Config{
		Environment:               env,
		ServerPort:                port,
		DatabaseURL:               dbURL,
		DBMaxOpenConns:            maxOpenConns,
		DBMaxIdleConns:            maxIdleConns,
		DBConnMaxLifetime:         connMaxLifetime,
		DBConnMaxIdleTime:         connMaxIdleTime,
		AutoMigrate:               autoMigrate,
		StaticDir:                 staticDir,
		RunnerInterval:            time.Duration(intervalSec) * time.Second,
		RunnerID:                  runnerID,
		RunnerToken:               runnerToken,
		RunnerServerURL:           serverURL,
		RunnerLeaseDuration:       time.Duration(leaseSec) * time.Second,
		RunnerMaxLogLines:         maxLogLines,
		RunnerDetachedWorkers:     runnerDetachedWorkers,
		RunnerNativeRelease:       getEnv("CUAN_RUNNER_NATIVE_RELEASE", "false") == "true",
		RunnerWorkerRegistryDir:   runnerWorkerRegistryDir,
		RunnerBinPath:             runnerBinPath,
		RunnerAutoSupervise:       runnerAutoSupervise,
		PreferredCodeRunnerID:     strings.TrimSpace(os.Getenv("CUAN_PREFERRED_CODE_RUNNER_ID")),
		PreferredCodeProjectID:    strings.TrimSpace(os.Getenv("CUAN_PREFERRED_CODE_PROJECT_ID")),
		InstaboxMachineID:         strings.TrimSpace(os.Getenv("CUAN_INSTABOX_MACHINE_ID")),
		AuthSecret:                authSecret,
		GitAuthorName:             gitAuthorName,
		GitAuthorEmail:            gitAuthorEmail,
		WorkspacesDir:             workspacesDir,
		ProjectsDir:               projectsDir,
		SkillsDir:                 skillsDir,
		AppVersion:                appVersion,
		CommitSHA:                 commitSHA,
		SourceRepository:          sourceRepository,
		DojoWebhookSecret:         dojoWebhookSecret,
		DojoWaitingListWebhookURL: dojoWaitingListWebhookURL,
		DojoCheckoutURL:           dojoCheckoutURL,
		SponsorLogosDir:           sponsorLogosDir,
		ReadmePath:                readmePath,
		SponsorsArchiveDir:        sponsorsArchiveDir,
		AutoSyncReadme:            autoSyncReadme,
		SyncGitCommit:             syncGitCommit,
		BaseDomain:                baseDomain,
		CaddyAdminURL:             caddyAdminURL,
		AppMode:                   appMode,
		MCPAllowPrivateNetwork:    mcpAllowPrivateNetwork,
	}
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

const (
	defaultDevAuthSecret = "dev-secret-change-in-production"
	defaultDevDojoSecret = "dev-dojo-secret"
)

// ValidateProductionSecrets ensures critical server secrets are not left empty
// or set to development defaults when running with CUAN_ENV=production.
func (c *Config) ValidateProductionSecrets() error {
	if c == nil || !strings.EqualFold(strings.TrimSpace(c.Environment), "production") {
		return nil
	}
	var missing []string
	authSecret := strings.TrimSpace(c.AuthSecret)
	if authSecret == "" || authSecret == defaultDevAuthSecret {
		missing = append(missing, "CUAN_AUTH_SECRET")
	}
	runnerToken := strings.TrimSpace(c.RunnerToken)
	if runnerToken == "" || runnerToken == defaultDevAuthSecret {
		missing = append(missing, "CUAN_RUNNER_TOKEN")
	}
	if strings.TrimSpace(c.DojoWebhookSecret) == defaultDevDojoSecret {
		missing = append(missing, "DOJO_WEBHOOK_SECRET (must not use dev placeholder)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("invalid production secrets: configure %s", strings.Join(missing, ", "))
	}
	return nil
}

// SecretHealthStatus reports boolean-only readiness metadata for critical
// server secrets. It never exposes secret values, lengths, or hashes.
type SecretHealthStatus struct {
	AuthSecretStrong      bool `json:"auth_secret_strong"`
	RunnerTokenConfigured bool `json:"runner_token_configured"`
	RunnerTokenStrong     bool `json:"runner_token_strong"`
	RunnerTokenDistinct   bool `json:"runner_token_distinct"`
	DojoWebhookConfigured bool `json:"dojo_webhook_configured"`
	ProductionReady       bool `json:"production_ready"`
}

// SecretHealth computes boolean-only health metadata for critical secrets.
func (c *Config) SecretHealth() SecretHealthStatus {
	if c == nil {
		return SecretHealthStatus{}
	}
	authSecret := strings.TrimSpace(c.AuthSecret)
	runnerToken := strings.TrimSpace(c.RunnerToken)
	dojoSecret := strings.TrimSpace(c.DojoWebhookSecret)

	authStrong := len(authSecret) >= 32 && authSecret != defaultDevAuthSecret
	runnerOK := runnerToken != "" && runnerToken != defaultDevAuthSecret
	runnerStrong := len(runnerToken) >= 32 && runnerToken != defaultDevAuthSecret
	runnerDistinct := runnerOK && subtle.ConstantTimeCompare([]byte(runnerToken), []byte(authSecret)) != 1
	dojoOK := dojoSecret != "" && dojoSecret != defaultDevDojoSecret

	return SecretHealthStatus{
		AuthSecretStrong:      authStrong,
		RunnerTokenConfigured: runnerOK,
		RunnerTokenStrong:     runnerStrong,
		RunnerTokenDistinct:   runnerDistinct,
		DojoWebhookConfigured: dojoOK,
		ProductionReady:       authStrong && runnerStrong && runnerDistinct,
	}
}
