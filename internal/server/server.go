package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	extensionSDK "github.com/buchin/cuan/pkg/extensions"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/campaign"
	"github.com/buchin/cuan/internal/config"
	"github.com/buchin/cuan/internal/creator"
	"github.com/buchin/cuan/internal/crypto"
	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/deployer"
	"github.com/buchin/cuan/internal/domain"
	"github.com/buchin/cuan/internal/git"
	"github.com/buchin/cuan/internal/inspector"
	"github.com/buchin/cuan/internal/mcp"
	"github.com/buchin/cuan/internal/observability"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/publication"
	"github.com/buchin/cuan/internal/publisher"
	"github.com/buchin/cuan/internal/resend"
	"github.com/buchin/cuan/internal/runner"
	"github.com/buchin/cuan/internal/scheduler"
	"github.com/buchin/cuan/internal/sponsorship"
	"github.com/buchin/cuan/internal/studio"
	"github.com/buchin/cuan/internal/server/workspacegc"
	"github.com/buchin/cuan/internal/task"
	"github.com/buchin/cuan/internal/terminal"
	"github.com/buchin/cuan/internal/updater"
	"github.com/buchin/cuan/internal/wordpress"
)

type Server struct {
	instanceID                    string
	publicationVerifier           func(context.Context, publication.Config, string) error
	publicationObserver           func(context.Context, publication.Config) (string, error)
	releaseObservations           sync.Map
	broadcastUnsubscribes         sync.Map
	deployCancels                 sync.Map
	deployEnqueueLocks            sync.Map
	reviewAssessmentLocks         sync.Map
	deployWatchLastErr            sync.Map
	deployWatchRetryLogged        sync.Map
	deployPipelineStarter         func(func())
	deploymentEventsPublished     sync.Map
	scopeAuditNext                atomic.Int64
	inboxDeliveryDiagnosticNext   atomic.Int64
	inboxLegacyAuditNext          atomic.Int64
	inboxReconcileNext            atomic.Int64
	extensions                    *extensionSDK.Registry
	extensionStateRepo            cuanDB.ExtensionStateRepository
	crm                           *crmStore
	broadcastHistory              *broadcastHistoryStore
	canned                        *cannedStore
	terminalQuickReplies          *terminalQuickReplyStore
	taste                         *tasteStore
	cfg                           *config.Config
	db                            *sql.DB
	authSvc                       *auth.Service
	projectSvc                    *project.Service
	taskSvc                       *task.Service
	runnerSvc                     *runner.RunnerService
	runnerSupervisor              *RunnerSupervisor
	sponsorshipSvc                *sponsorship.Service
	deployerDriver                deployer.DeployDriver
	serverRepo                    cuanDB.ServerRepository
	domainRepo                    cuanDB.DomainRepository
	dnsVerifier                   *domain.DNSVerifier
	dnsPoller                     *domain.DNSHealthPoller
	keyVault                      *crypto.KeyVault
	sshManager                    deployer.SSHManager
	healthPoller                  *deployer.ProcessHealthPoller
	caddyRouter                   *deployer.CaddyRouter
	obsRepo                       cuanDB.ObservabilityRepository
	obsHealthPoller               *observability.HealthPoller
	obsMetricsCollector           *observability.MetricsCollector
	obsAlertDispatcher            *observability.AlertDispatcher
	projectStudioRepo             cuanDB.ProjectStudioRepository
	mediaRepo                     cuanDB.MediaAttachmentRepository
	mediaBackfillOwners           sync.Map
	batchCampaignRepo             cuanDB.BatchCampaignRepository
	agentRepo                     cuanDB.AgentRepository
	blueprintEngine               *creator.BlueprintEngine
	taskExecutionEngine           *creator.TaskExecutionEngine
	inspectorEngine               *inspector.Engine
	providerRegistry              *agent.ProviderRegistry
	catalogCache                  *agent.ModelCatalogCache
	aiProviderStore               *agent.AIProviderStore
	binaryManager                 *agent.BinaryManager
	distillerEngine               *studio.DistillerEngine
	agentExecutionHook            studio.AgentExecutionHook
	campaignDecompiler            *campaign.DecompilerEngine
	campaignRunner                *campaign.MultiProjectRunner
	campaignAggregator            *campaign.RollupAggregator
	inboxSlots                    chan struct{}
	inboxStopping                 atomic.Bool
	disableBackgroundInboxUpdates atomic.Bool
	inboxAdmission                sync.RWMutex
	inboxWorkers                  sync.Map
	taskLaunches                  sync.Map
	brainHandoffs                 sync.Map
	taskAgentGrants               sync.Map
	taskAgentMCPCheckpointMu      sync.Mutex
	taskAgentURL                  string
	inboxCancels                  sync.Map
	inboxInterruptible            sync.Map
	inboxSuperseded               sync.Map
	messageGrounding              sync.Map
	secretVault                   sync.Map
	githubDeviceMu                sync.Mutex
	githubDeviceJobs              map[string]*githubDeviceLogin
	codexDeviceMu                 sync.Mutex
	codexDeviceJobs               map[string]*codexDeviceJob
	roomEventBroker               *RoomEventBroker
	streamDrainCh                 chan struct{}
	streamDrainOnce               sync.Once
	systemNoticesMu               sync.Mutex
	systemNotices                 map[string][]SystemNoticeEvent
	terminalManager               *terminal.Manager
	terminalHandler               *terminal.Handler
	remoteTerminalWatch           terminal.RemoteWatch
	projectTerminalMu             sync.Mutex
	projectTerminalState          map[string]*projectTerminalBrainState
	projectTerminalReplaceMu      sync.Mutex
	projectTerminalLastReplace    map[string]time.Time
	projectDeploymentRepo         cuanDB.ProjectDeploymentRepository
	cuanCurrentPath               string
	cuanReleasesPath              string
	projectIntegrationRepo        cuanDB.ProjectIntegrationRepository
	publisherEngine               *publisher.Engine
	defaultAgentRoomsOnce         sync.Once
	scriptDeployRepo              cuanDB.ScriptDeploymentRepository
	provisionedDBRepo             cuanDB.ProvisionedDatabaseRepository
	provisionerEngine             *deployer.DatabaseProvisioner
	scriptRunner                  *deployer.ScriptRunner
	processSupervisor             *deployer.ProcessSupervisor
	wordpressRepo                 cuanDB.WordPressRepository
	wordpressOrchestrator         *wordpress.Orchestrator
	wordpressWebmaster            *wordpress.WebmasterEngine
	projectRepo                   cuanDB.ProjectRepository
	taskProjectRepo               cuanDB.TaskProjectRepository
	agentSessionStore             agent.SessionStore
	mcpRegistry                   *mcp.Registry
	mcpSyncMu                     sync.Mutex
	mcpRestoreMu                  sync.Mutex
	syncedRemoteMCP               map[string]syncedRemoteMCPRecord
	remoteMCPRepo                 cuanDB.RemoteMCPConnectorRepository
	remoteMCPOAuthMu              sync.Mutex
	remoteMCPOAuthFlows           map[string]*remoteMCPOAuthFlow
	agentSkillPermRepo            cuanDB.AgentSkillPermissionRepository
	scheduler                     *scheduler.Scheduler
	taskManager                   *scheduler.TaskManager
	updater                       *updater.Service
	resendClient                  resend.Client
	deployCoordinator             *DeployCoordinator
	taskCountsMu                  sync.RWMutex
	taskCountsCached              scopedTaskCounts
	taskCountsExpires             time.Time
	taskCountsTTL                 time.Duration
	router                        *chi.Mux
}

func NewServer(cfg *config.Config, db *sql.DB, authSvc ...*auth.Service) *Server {
	configureResourceAuditStore(db)
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	defaultTimeout := middleware.Timeout(60 * time.Second)
	r.Use(func(next http.Handler) http.Handler {
		timed := defaultTimeout(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if isTaskAgentArchiveRequest(req) {
				next.ServeHTTP(w, req)
				return
			}
			timed.ServeHTTP(w, req)
		})
	})
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			next.ServeHTTP(w, r)
		})
	})

	var svc *auth.Service
	if len(authSvc) > 0 && authSvc[0] != nil {
		svc = authSvc[0]
	} else if db != nil {
		svc = auth.NewService(auth.NewDBStore(db))
	} else {
		svc = auth.NewService(auth.NewMemoryStore())
	}

	var pSvc *project.Service
	projectBaseDir := cfg.ProjectsDir
	if projectBaseDir == "" {
		projectBaseDir = filepath.Join("data", "projects")
	}
	if db != nil {
		pSvc = project.NewService(project.NewDBStore(db), git.NewClient(), cfg.AuthSecret, projectBaseDir)
	} else {
		pSvc = project.NewService(project.NewMemoryStore(), git.NewClient(), cfg.AuthSecret, projectBaseDir)
	}
	if _, err := pSvc.EnsureDefault(context.Background()); err != nil {
		log.Print("Default project initialization unavailable")
	}
	if _, err := pSvc.EnsureOps(context.Background()); err != nil {
		log.Print("Ops project initialization unavailable")
	}

	var tStore task.Store
	if db != nil {
		tStore = task.NewDBStore(db)
	} else {
		tStore = task.NewMemoryStore()
	}
	tSvc := task.NewService(tStore, pSvc)
	tSvc.SetProjectGuidanceSnapshotter(pSvc)

	var rStore runner.Store
	if db != nil {
		rStore = runner.NewDBStore(db)
	} else {
		rStore = runner.NewMemoryStore(tStore)
	}
	rSvc := runner.NewService(rStore, tStore, pSvc)

	var spStore sponsorship.Store
	if db != nil {
		spStore = sponsorship.NewDBStore(db)
	} else {
		spStore = sponsorship.NewMemoryStore()
	}
	logosDir := cfg.SponsorLogosDir
	if logosDir == "" {
		logosDir = filepath.Join("data", "sponsors", "logos")
	}
	logoStorage, _ := sponsorship.NewLogoStorage(logosDir)
	spSvc := sponsorship.NewService(spStore, logoStorage, cfg.DojoWebhookSecret)
	if cfg.DojoWaitingListWebhookURL != "" {
		spSvc.SetDojoWebhookURL(cfg.DojoWaitingListWebhookURL)
	}
	if cfg.DojoCheckoutURL != "" {
		spSvc.SetCheckoutBaseURL(cfg.DojoCheckoutURL)
	}
	if cfg.AutoSyncReadme {
		syncer := sponsorship.NewSyncer(spStore, sponsorship.SyncerConfig{
			ReadmePath:         cfg.ReadmePath,
			SponsorsArchiveDir: cfg.SponsorsArchiveDir,
			AutoGitCommit:      cfg.SyncGitCommit,
			AuthorName:         cfg.GitAuthorName,
			AuthorEmail:        cfg.GitAuthorEmail,
		})
		spSvc.SetSyncer(syncer)
	}

	var depStore deployer.Store
	if db != nil {
		depStore = deployer.NewDBStore(db)
	} else {
		depStore = deployer.NewMemoryStore()
	}
	deploymentsDir := filepath.Join("data", "deployments")
	depStorage, _ := deployer.NewStorageEngine(deploymentsDir)
	caddyCfg := deployer.DefaultCaddyConfig()
	if cfg.BaseDomain != "" {
		caddyCfg.BaseDomain = cfg.BaseDomain
	}
	if cfg.CaddyAdminURL != "" {
		caddyCfg.AdminURL = cfg.CaddyAdminURL
	}
	caddyRouter := deployer.NewCaddyRouter(caddyCfg)
	portPool := deployer.NewPortPool()
	localDriver := deployer.NewLocalDriverWithRouter(depStorage, depStore, portPool, caddyRouter)

	var srvRepo cuanDB.ServerRepository
	if db != nil {
		srvRepo = cuanDB.NewSQLServerRepository(db)
	} else {
		srvRepo = cuanDB.NewMemoryServerRepository()
	}

	var domRepo cuanDB.DomainRepository
	if db != nil {
		domRepo = cuanDB.NewSQLDomainRepository(db)
	} else {
		domRepo = cuanDB.NewMemoryDomainRepository()
	}

	vault := crypto.DefaultKeyVault()
	sshMgr := deployer.NewClientPool(deployer.DefaultSSHTimeout)

	remoteDriver := deployer.NewRemoteSSHDriver(srvRepo, vault, sshMgr, depStore, portPool, caddyRouter)
	remoteDriver.SetStorage(depStorage)
	depDriver := deployer.NewDriverFactory(localDriver, remoteDriver, depStore)

	healthPoller := deployer.NewProcessHealthPoller(depStore, srvRepo, vault, sshMgr, portPool)
	remoteDriver.SetHealthPoller(healthPoller)

	baseHost := ""
	if cfg.BaseDomain != "" {
		baseHost = cfg.BaseDomain
	}
	canonicalHosts := []string{"cuan.work", "app.cuan.work", "cuan.chat"}
	if baseHost != "" && baseHost != "localhost" {
		canonicalHosts = append([]string{baseHost}, canonicalHosts...)
	}
	dnsVerifier := domain.NewDNSVerifier(domain.DNSVerifierConfig{
		CanonicalHosts: canonicalHosts,
		TargetIPs:      []string{"127.0.0.1", "::1"},
	})
	dnsPoller := domain.NewDNSHealthPoller(domRepo, dnsVerifier, depDriver, srvRepo, caddyRouter)

	var obsRepo cuanDB.ObservabilityRepository
	if db != nil {
		obsRepo = cuanDB.NewSQLObservabilityRepository(db)
	} else {
		obsRepo = cuanDB.NewMemoryObservabilityRepository()
	}
	var extensionStateRepo cuanDB.ExtensionStateRepository
	if db != nil {
		extensionStateRepo = cuanDB.NewSQLExtensionStateRepository(db)
	} else {
		extensionStateRepo = cuanDB.NewMemoryExtensionStateRepository()
	}
	obsHealthPoller := observability.NewHealthPoller(obsRepo)
	defaultSSHRunner := observability.NewDefaultSSHRunner(vault, sshMgr)
	obsMetricsCollector := observability.NewMetricsCollector(
		obsRepo,
		observability.WithSSHRunner(defaultSSHRunner),
		observability.WithServerRepo(srvRepo),
	)

	alertBaseURL := os.Getenv("CUAN_PUBLIC_APP_URL")
	if alertBaseURL == "" && baseHost != "" && baseHost != "localhost" {
		alertBaseURL = fmt.Sprintf("https://%s", baseHost)
	}
	obsAlertDispatcher := observability.NewAlertDispatcher(
		obsRepo,
		observability.WithAlertKeyVault(vault),
		observability.WithAlertBaseURL(alertBaseURL),
		observability.WithProjectResolver(func(ctx context.Context, targetType, targetID string) string {
			if targetType == "deployment" && depStore != nil {
				dep, err := depStore.GetDeployment(ctx, targetID)
				if err == nil && dep != nil && pSvc != nil {
					projects, err := pSvc.List(ctx)
					if err == nil {
						for _, p := range projects {
							if p.Name == dep.ProjectName || p.RepoName == dep.Slug {
								return p.ID
							}
						}
						if len(projects) == 1 {
							return projects[0].ID
						}
					}
				}
			}
			return "default"
		}),
	)

	obsHealthPoller.SetProbeCallback(func(hc *cuanDB.HealthCheck, res *observability.ProbeResult) {
		_ = obsAlertDispatcher.HandleHealthProbe(context.Background(), hc, res)
	})
	obsMetricsCollector.SetMetricCallback(func(metric *cuanDB.ServerMetric) {
		_ = obsAlertDispatcher.HandleServerMetric(context.Background(), metric)
	})

	var studioRepo cuanDB.ProjectStudioRepository
	if db != nil {
		studioRepo = cuanDB.NewSQLProjectStudioRepository(db)
	} else {
		studioRepo = cuanDB.NewMemoryProjectStudioRepository()
	}

	var batchRepo cuanDB.BatchCampaignRepository
	if db != nil {
		batchRepo = cuanDB.NewSQLBatchCampaignRepository(db)
	} else {
		batchRepo = cuanDB.NewMemoryBatchCampaignRepository()
	}

	var agentRepo cuanDB.AgentRepository
	if db != nil {
		agentRepo = cuanDB.NewSQLAgentRepository(db)
	} else {
		agentRepo = cuanDB.NewMemoryAgentRepository()
	}
	if agentRepo != nil {
		_ = cuanDB.EnsureBuiltinAgents(context.Background(), agentRepo)
	}

	var hookDispatcher studio.ExecutionDispatcher
	if tStore != nil {
		hookDispatcher = studio.NewRunnerTaskBridgeDispatcher(tStore)
	}
	agentHook := studio.NewAgentExecutionHook(hookDispatcher)
	distiller := studio.NewDistillerEngine(studio.WithExecutionHook(agentHook))

	campaignResolver := campaign.NewDefaultProjectResolver(pSvc, studioRepo)
	campaignDecompiler := campaign.NewDecompilerEngine(
		campaign.WithProjectResolver(campaignResolver),
		campaign.WithProjectStudioRepo(studioRepo),
		campaign.WithMinDoDItems(3),
	)
	campaignAggregator := campaign.NewRollupAggregator(
		campaign.WithAggregatorStudioRepo(studioRepo),
		campaign.WithAggregatorBatchRepo(batchRepo),
	)
	campaignRunner := campaign.NewMultiProjectRunner(
		campaign.WithMaxWorkers(campaign.DefaultMaxWorkers),
		campaign.WithRunnerBatchRepo(batchRepo),
		campaign.WithRunnerStudioRepo(studioRepo),
		campaign.WithDecompiler(campaignDecompiler),
		campaign.WithRunnerAggregator(campaignAggregator),
	)

	workspacesDir := cfg.WorkspacesDir
	if workspacesDir == "" {
		workspacesDir = filepath.Join("data", "workspaces")
	}
	termMgr := terminal.NewManager(terminal.ManagerConfig{
		WorkspacesDir:         workspacesDir,
		DefaultShell:          "",
		DefaultCols:           80,
		DefaultRows:           24,
		IdleTimeout:           30 * time.Minute,
		DisconnectGracePeriod: 30 * time.Second,
	})
	termHandler := terminal.NewHandler(terminal.HandlerConfig{
		Manager:     termMgr,
		AttachOnly:  true,
		AuthService: svc,
	})

	var bpEngine *creator.BlueprintEngine
	var inspEngine *inspector.Engine
	if pSvc != nil {
		bpEngine = creator.NewBlueprintEngine(
			creator.WithProjectStore(pSvc.Store()),
			creator.WithStudioRepo(studioRepo),
			creator.WithAgentRepo(agentRepo),
		)
		inspEngine = inspector.NewEngine(
			inspector.WithProjectStore(pSvc.Store()),
			inspector.WithStudioRepo(studioRepo),
			inspector.WithAgentRepo(agentRepo),
			inspector.WithBaseDir(projectBaseDir),
		)
	}

	roomBroker := NewRoomEventBroker()
	var pStore project.Store
	if pSvc != nil {
		pStore = pSvc.Store()
	}
	taskExecEngine := creator.NewTaskExecutionEngine(
		creator.WithExecutionStudioRepo(studioRepo),
		creator.WithExecutionAgentRepo(agentRepo),
		creator.WithExecutionProjectStore(pStore),
		creator.WithEventBroadcaster(roomBroker),
	)

	var intRepo cuanDB.ProjectIntegrationRepository
	if db != nil {
		intRepo = cuanDB.NewSQLProjectIntegrationRepository(db)
	} else {
		intRepo = cuanDB.NewMemoryProjectIntegrationRepository()
	}

	pubSecret := cfg.AuthSecret
	if pubSecret == "" {
		pubSecret = "cuan-default-publisher-secret-key-32b"
	}
	pubEngine := publisher.NewEngine(
		publisher.WithStudioRepo(studioRepo),
		publisher.WithIntegrationRepo(intRepo),
		publisher.WithSecretKey(pubSecret),
	)

	var scriptDeployRepo cuanDB.ScriptDeploymentRepository
	var provisionedDBRepo cuanDB.ProvisionedDatabaseRepository
	if db != nil {
		scriptDeployRepo = cuanDB.NewSQLScriptDeploymentRepository(db)
		provisionedDBRepo = cuanDB.NewSQLProvisionedDatabaseRepository(db)
	} else {
		scriptDeployRepo = cuanDB.NewMemoryScriptDeploymentRepository()
		provisionedDBRepo = cuanDB.NewMemoryProvisionedDatabaseRepository()
	}

	provSecret := cfg.AuthSecret
	if provSecret == "" {
		provSecret = "cuan-default-database-provisioner-vault-key"
	}
	provEngine := deployer.NewDatabaseProvisioner(deployer.ProvisionerConfig{
		DBRepo:           provisionedDBRepo,
		VaultSecret:      provSecret,
		ProjectBaseDir:   projectBaseDir,
		PostgresAdminURL: cfg.DatabaseURL,
	})

	scriptRunner := deployer.NewScriptRunner()
	processSupervisor := deployer.NewProcessSupervisor(deployer.ProcessSupervisorConfig{
		PortPool:          portPool,
		Router:            caddyRouter,
		Repo:              scriptDeployRepo,
		ProvisionedDBRepo: provisionedDBRepo,
		ServerRepo:        srvRepo,
		SSHManager:        sshMgr,
		KeyVault:          vault,
		ProjectBaseDir:    projectBaseDir,
		DeploymentsDir:    deploymentsDir,
		VaultSecret:       provSecret,
	})

	var wpRepo cuanDB.WordPressRepository
	if db != nil {
		wpRepo = cuanDB.NewSQLWordPressRepository(db)
	} else {
		wpRepo = cuanDB.NewMemoryWordPressRepository()
	}

	wpDeployDir := filepath.Join(deploymentsDir, "wordpress")
	wpCacheDir := filepath.Join("data", "wordpress", "cache")
	wpOrchestrator := wordpress.NewOrchestrator(wordpress.Config{
		DBRepo:        wpRepo,
		DBProvisioner: provEngine,
		PortPool:      portPool,
		Router:        caddyRouter,
		VaultSecret:   provSecret,
		BaseDeployDir: wpDeployDir,
		CoreCacheDir:  wpCacheDir,
	})

	wpWebmaster := wordpress.NewWebmasterEngine(wordpress.WebmasterConfig{
		DBRepo:        wpRepo,
		BaseDeployDir: wpDeployDir,
	})

	var projRepo cuanDB.ProjectRepository
	var tpRepo cuanDB.TaskProjectRepository
	var projDepRepo cuanDB.ProjectDeploymentRepository
	var remoteMCPRepo cuanDB.RemoteMCPConnectorRepository
	var agentSkillPermRepo cuanDB.AgentSkillPermissionRepository
	if db != nil {
		projRepo = cuanDB.NewSQLProjectRepository(db)
		tpRepo = cuanDB.NewSQLTaskProjectRepository(db)
		projDepRepo = cuanDB.NewSQLProjectDeploymentRepository(db)
		remoteMCPRepo = cuanDB.NewSQLRemoteMCPConnectorRepository(db)
		agentSkillPermRepo = cuanDB.NewSQLAgentSkillPermissionRepository(db)
	} else {
		projRepo = cuanDB.NewMemoryProjectRepository()
		tpRepo = cuanDB.NewMemoryTaskProjectRepository()
		projDepRepo = cuanDB.NewMemoryProjectDeploymentRepository()
		remoteMCPRepo = cuanDB.NewMemoryRemoteMCPConnectorRepository()
		agentSkillPermRepo = cuanDB.NewMemoryAgentSkillPermissionRepository()
	}

	sched := scheduler.New()
	updateSvc := updater.NewService(updater.Config{
		CurrentVersion: cfg.AppVersion,
		CurrentCommit:  cfg.CommitSHA,
		StoragePath:    filepath.Join("data", "system_update.json"),
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "system_update_check",
		Name:         "Pemeriksaan Pembaruan Aplikasi",
		Description:  "Memeriksa rilis terbaru Cuan secara otomatis dari remote repository",
		ScheduleType: scheduler.ScheduleDaily,
		TimeOfDay:    updateSvc.GetInfo().AutoUpdateTime,
		Enabled:      updateSvc.GetInfo().AutoUpdateEnabled,
		Handler: func(ctx context.Context) error {
			_, err := updateSvc.CheckForUpdate(ctx)
			return err
		},
	})
	var s *Server
	taskMgr := scheduler.NewTaskManager(filepath.Join("data", "scheduled_tasks.json"), func(ctx context.Context, task *scheduler.ScheduledTask) error {
		if s != nil {
			return s.executeScheduledTask(ctx, task)
		}
		return nil
	})
	s = &Server{
		instanceID:             cuanDB.GenerateUUID(),
		extensions:             extensionSDK.New(),
		extensionStateRepo:     extensionStateRepo,
		crm:                    &crmStore{contacts: make(map[string]CRMContact)},
		broadcastHistory:       newBroadcastHistoryStore(),
		canned:                 newCannedStore(),
		terminalQuickReplies:   newTerminalQuickReplyStore(),
		taste:                  newTasteStore(),
		cfg:                    cfg,
		db:                     db,
		authSvc:                svc,
		projectSvc:             pSvc,
		taskSvc:                tSvc,
		runnerSvc:              rSvc,
		sponsorshipSvc:         spSvc,
		deployerDriver:         depDriver,
		serverRepo:             srvRepo,
		domainRepo:             domRepo,
		dnsVerifier:            dnsVerifier,
		dnsPoller:              dnsPoller,
		keyVault:               vault,
		sshManager:             sshMgr,
		healthPoller:           healthPoller,
		caddyRouter:            caddyRouter,
		obsRepo:                obsRepo,
		obsHealthPoller:        obsHealthPoller,
		obsMetricsCollector:    obsMetricsCollector,
		obsAlertDispatcher:     obsAlertDispatcher,
		projectStudioRepo:      studioRepo,
		mediaRepo:              mediaRepoFor(db),
		batchCampaignRepo:      batchRepo,
		agentRepo:              agentRepo,
		blueprintEngine:        bpEngine,
		taskExecutionEngine:    taskExecEngine,
		inspectorEngine:        inspEngine,
		providerRegistry:       agent.DefaultRegistry(),
		distillerEngine:        distiller,
		agentExecutionHook:     agentHook,
		campaignDecompiler:     campaignDecompiler,
		campaignRunner:         campaignRunner,
		campaignAggregator:     campaignAggregator,
		roomEventBroker:        roomBroker,
		streamDrainCh:          make(chan struct{}),
		inboxSlots:             make(chan struct{}, 4),
		terminalManager:        termMgr,
		terminalHandler:        termHandler,
		projectDeploymentRepo:  projDepRepo,
		projectIntegrationRepo: intRepo,
		publisherEngine:        pubEngine,
		scriptDeployRepo:       scriptDeployRepo,
		provisionedDBRepo:      provisionedDBRepo,
		provisionerEngine:      provEngine,
		scriptRunner:           scriptRunner,
		processSupervisor:      processSupervisor,
		wordpressRepo:          wpRepo,
		deployCoordinator:      NewDeployCoordinator(),
		wordpressOrchestrator:  wpOrchestrator,
		wordpressWebmaster:     wpWebmaster,
		projectRepo:            projRepo,
		taskProjectRepo:        tpRepo,
		agentSessionStore:      agent.NewMemorySessionStore(),
		mcpRegistry:            mcp.NewRegistry(),
		remoteMCPRepo:          remoteMCPRepo,
		agentSkillPermRepo:     agentSkillPermRepo,
		scheduler:              sched,
		taskManager:            taskMgr,
		updater:                updateSvc,
		taskCountsTTL: func() time.Duration {
			if cfg != nil && cfg.Environment == "testing" {
				return 0
			}
			return 2 * time.Second
		}(),
		router: r,
	}
	if cfg != nil {
		s.mcpRegistry.SetAllowPrivateRemoteMCP(cfg.MCPAllowPrivateNetwork)
	}

	s.wireTaskService(tSvc)

	_ = sched.Register(&scheduler.Job{
		ID:           "cleanup_stale_anonymous_contacts",
		Name:         "Pembersihan Kontak Anonim Usang",
		Description:  "Menghapus sesi kontak pengunjung anonim tanpa pesan yang berusia lebih dari 24 jam",
		ScheduleType: scheduler.ScheduleDaily,
		TimeOfDay:    "04:00",
		Enabled:      true,
		Handler: func(ctx context.Context) error {
			_, err := s.PruneStaleAnonymousContacts(ctx, 24*time.Hour)
			return err
		},
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "chat_idle_email_digest",
		Name:         "Notifikasi Email Chat Idle",
		Description:  "Memeriksa percakapan Live Chat yang belum terbaca dan mengirim transkrip via Resend",
		ScheduleType: scheduler.ScheduleInterval,
		Interval:     1 * time.Minute,
		Enabled:      true,
		Handler: func(ctx context.Context) error {
			_, err := s.CheckAndNotifyIdleChats(ctx)
			return err
		},
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "gc_task_workspaces",
		Name:         "GC: Task Workspace Cleanup",
		Description:  "Menghapus worktree dan workspace task yang sudah selesai (terminal, >48 jam; agresif >6 jam saat disk >80%)",
		ScheduleType: scheduler.ScheduleInterval,
		// Every 6h with a 25-dir batch could not keep up with workspace churn:
		// data/workspaces and task-workspaces grew faster than the sweep on a
		// busy host and drove the disk to 100%, which then broke deploys and
		// slowed every task. Hourly keeps the trees bounded at negligible cost.
		Interval: 1 * time.Hour,
		Enabled:  true,
		Handler: func(ctx context.Context) error {
			s.runTaskWorkspaceGC()
			return nil
		},
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "gc_old_releases",
		Name:         "GC: Old Release Cleanup",
		Description:  "Menghapus release binary lama di /opt/cuan/releases, hanya mempertahankan 3 release terbaru",
		ScheduleType: scheduler.ScheduleInterval,
		Interval:     6 * time.Hour,
		Enabled:      true,
		Handler: func(ctx context.Context) error {
			s.runReleaseGC()
			return nil
		},
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "gc_oversized_logs",
		Name:         "GC: Oversized Log Truncation",
		Description:  "Memotong file log nginx/postgresql yang melebihi 200 MB untuk mencegah disk penuh",
		ScheduleType: scheduler.ScheduleInterval,
		Interval:     6 * time.Hour,
		Enabled:      true,
		Handler: func(ctx context.Context) error {
			s.runLogGC()
			return nil
		},
	})

	_ = sched.Register(&scheduler.Job{
		ID:           "gc_merged_remote_task_branches",
		Name:         "GC: Merged Remote Task Branches",
		Description:  "Menghapus branch remote task/* yang commit-nya sudah ter-merge ke default branch project",
		ScheduleType: scheduler.ScheduleInterval,
		Interval:     24 * time.Hour,
		Enabled:      true,
		Handler: func(ctx context.Context) error {
			if cfg.Environment == "testing" || s.projectSvc == nil {
				return nil
			}
			projects, err := s.projectSvc.List(ctx)
			if err != nil {
				return err
			}
			for _, p := range projects {
				if p == nil || p.IsArchived || project.IsSystemProjectID(p.ID) {
					continue
				}
				deleted, delErr := s.projectSvc.CleanupMergedRemoteTaskBranches(ctx, p.ID)
				if delErr != nil {
					log.Printf("[gc_merged_remote_task_branches] project=%s skipped: %v", p.ID, delErr)
					continue
				}
				if len(deleted) > 0 {
					log.Printf("[gc_merged_remote_task_branches] project=%s deleted=%d branches=%v", p.ID, len(deleted), deleted)
				}
			}
			return nil
		},
	})

	if cfg.Environment != "testing" {
		go func() {
			if err := agent.DefaultBinaryManager().EnsurePinnedCodexIfInstalled(context.Background()); err != nil {
				log.Printf("[codex] background upgrade to pinned version failed (retaining installed fallback): %v", err)
			}
		}()
		base := cfg.ProjectsDir
		if base == "" {
			base = filepath.Join("data", "projects")
		}
		if usedPct, ok := workspacegc.DiskUsedPercent(base); ok && usedPct > 70.0 {
			go func() {
				log.Printf("[gc] startup disk usage %.1f%% > 70%%: running immediate task workspace GC", usedPct)
				s.runTaskWorkspaceGC()
			}()
		}
	}

	termHandler.SetTaskResolver(s.resolveTaskID)
	tSvc.SetProjectFinder(liveProjectFinder{server: s})
	tSvc.SetLocalAttemptActiveChecker(s.isTaskActiveOnHost)
	if s.runnerSvc != nil {
		s.runnerSvc.SetChatNotifier(runner.NewDefaultBusinessChatNotifier(func(ctx context.Context, roomID, messageContent string) error {
			if s.projectStudioRepo == nil || roomID == "" {
				return nil
			}
			// Single-bubble idempotency: avoid inserting duplicate message if already present in room
			if msgs, err := s.projectStudioRepo.ListRecentMessagesByRoomID(ctx, roomID, 5); err == nil && len(msgs) > 0 {
				for i := len(msgs) - 1; i >= 0 && i >= len(msgs)-5; i-- {
					if msgs[i].Content == messageContent {
						return nil
					}
				}
			}
			msg := &cuanDB.ProjectMessage{
				ID:         cuanDB.GenerateUUID(),
				RoomID:     roomID,
				AuthorType: "agent",
				AuthorID:   "cuan_assistant",
				AuthorName: "Cuan",
				Content:    messageContent,
				CreatedAt:  time.Now().UTC(),
				UpdatedAt:  time.Now().UTC(),
			}
			populateMessagePromptChoices(msg)
			err := s.projectStudioRepo.CreateMessage(ctx, msg)
			if err == nil {
				s.publishInbox(roomID)
			}
			return err
		}))
	}
	s.registerStorageMaintenance()
	s.registerVisitorReplyEmail()
	s.InitScrumEngine(context.Background())
	s.configureSharedGitHubAccess()
	s.routes()
	s.setupStaticRoutes()
	s.SetExtensionRegistry(s.extensions)
	s.bootstrapExtensions(context.Background())
	if cfg != nil && cfg.SkillsDir != "" {
		s.mcpRegistry.SetSkillsDir(cfg.SkillsDir)
	}
	if err := s.mcpRegistry.LoadDiskSkills(); err != nil {
		log.Printf("[Startup] LoadDiskSkills error: %v", err)
	}
	if db != nil {
		go func() {
			restoreCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.RestoreRemoteMCPConnectors(restoreCtx)
		}()
	}
	if cfg.InboxExecutionRole != "worker" {
		s.reconcileStartupState(context.Background())
	}
	return s
}

// StartBackgroundServices starts process-level scheduler workers after the
// server has been constructed. Keeping startup separate from NewServer lets
// handler fixtures build isolated servers without leaking idle worker loops.
func (s *Server) StartBackgroundServices() {
	if s == nil || s.cfg == nil || s.cfg.InboxExecutionRole == "worker" {
		return
	}
	if s.scheduler != nil {
		s.scheduler.Start(context.Background())
	}
	if s.taskManager != nil {
		s.taskManager.Start(context.Background())
	}
}

func (s *Server) reconcileStartupState(ctx context.Context) {
	now := time.Now().UTC()
	if s.taskSvc != nil {
		if err := s.taskSvc.ReconcileStartupLaunches(ctx, now); err != nil {
			log.Printf("[Startup] ReconcileStartupLaunches error: %v", err)
		}
		if err := s.taskSvc.RecoverStartupLocalAttempts(ctx); err != nil {
			log.Printf("[Startup] RecoverStartupLocalAttempts error: %v", err)
		}
		if err := s.taskSvc.ReconcileOrphanLaunches(ctx, now, s.isTaskActiveOnHost); err != nil {
			log.Printf("[Startup] ReconcileOrphanLaunches error: %v", err)
		}
	}
	if s.runnerSvc != nil {
		if _, err := s.runnerSvc.ReconcileExpiredLeases(ctx); err != nil {
			log.Printf("[Startup] ReconcileExpiredLeases error: %v", err)
		}
	}
	if err := s.ReconcileZombies(ctx); err != nil {
		log.Printf("[Startup] ReconcileZombies error: %v", err)
	}
	if err := s.ReconcileStaleRunners(ctx); err != nil {
		log.Printf("[Startup] ReconcileStaleRunners error: %v", err)
	}
	s.reconcileVerifiedPublicationTasks(ctx)
	s.deliverInboxTaskUpdates(ctx)
	s.kickTaskLaunches()
}

// StartRunnerSupervisor launches the background task worker auto-supervisor daemon.
func (s *Server) StartRunnerSupervisor(ctx context.Context) {
	if s.runnerSupervisor == nil {
		s.runnerSupervisor = NewRunnerSupervisor(s)
	}
	s.runnerSupervisor.Start(ctx)
}

// ReconcileStaleRunners resets runners left in 'busy' status due to unexpected server/runner crash
// or DB snapshot restore where the worker process is no longer heartbeating.
func (s *Server) ReconcileStaleRunners(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	cutoff := time.Now().UTC().Add(-2 * time.Minute)
	_, err := s.db.ExecContext(ctx, `
		UPDATE runners 
		SET status = 'idle', current_task_id = NULL, current_attempt_id = NULL, updated_at = NOW()
		WHERE status = 'busy' AND (last_heartbeat_at IS NULL OR last_heartbeat_at < $1)
	`, cutoff)
	return err
}

// PrepareGracefulShutdown broadcasts restart notifications to active terminal sessions
// and flushes/closes active session runners cleanly before server exit.
func (s *Server) PrepareGracefulShutdown(_ time.Duration) {
	s.drainEventStreams()
	s.remoteTerminalWatch.Close()
	if s.taskManager != nil {
		s.taskManager.Stop()
	}
	if s.scheduler != nil {
		s.scheduler.Stop()
	}
	if s.terminalManager == nil {
		return
	}
	sessions := s.terminalManager.ActiveSessions()
	if len(sessions) > 0 {
		notice := []byte("\r\n\x1b[1;33m[⚡ Pembaruan sistem sedang diterapkan... Sesi akan otomatis tersambung kembali setelah restart]\x1b[0m\r\n")
		s.terminalManager.BroadcastNotice(notice)
		time.Sleep(200 * time.Millisecond)
	}
	_ = s.terminalManager.CloseAll()
}

func (s *Server) streamDrainSignal() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.streamDrainCh
}

func (s *Server) drainEventStreams() {
	if s == nil || s.streamDrainCh == nil {
		return
	}
	s.streamDrainOnce.Do(func() { close(s.streamDrainCh) })
}

func (s *Server) Router() http.Handler {
	return s.router
}

func (s *Server) routes() {
	s.router.Use(s.projectTerminalCapabilityMiddleware)
	s.router.Get("/api/v1/task-agent/{id}", s.handleTaskAgent)
	s.router.Post("/api/v1/task-agent/{id}", s.handleTaskAgent)
	s.router.Get("/api/v1/task-agent/{id}/attachments/{attachmentID}", s.handleTaskAgentSourceAttachment)
	s.router.Post("/api/v1/task-agent/{id}/push", s.handleTaskAgent)
	s.router.Post("/api/v1/task-agent/{id}/publish", s.handleTaskAgent)
	s.router.Get("/api/v1/task-agent/{id}/github/pulls", s.handleTaskAgentGitHubPulls)
	s.router.Get("/api/v1/task-agent/{id}/github/issues", s.handleTaskAgentGitHubIssues)
	s.router.Get("/api/v1/task-agent/{id}/github/repository", s.handleTaskAgentGitHubRepositoryInspect)
	s.router.Get("/api/v1/task-agent/{id}/github/repository/{owner}/{repo}/metadata", s.handleTaskAgentGitHubRepositoryMetadata)
	s.router.Get("/api/v1/task-agent/{id}/github/archive/{owner}/{repo}", s.handleTaskAgentGitHubArchive)
	s.router.Post("/api/v1/task-agent/{id}/github/repository", s.handleTaskAgentGitHubRepositoryCreate)
	s.router.Get("/api/v1/task-agent/{id}/github-git/{owner}/{repo}/info/refs", s.handleTaskAgentGitHubGitProxy)
	s.router.Post("/api/v1/task-agent/{id}/github-git/{owner}/{repo}/git-upload-pack", s.handleTaskAgentGitHubGitProxy)
	s.router.Get("/api/v1/task-agent/{id}/chat/conversations", s.handleTaskAgentChatList)
	s.router.Post("/api/v1/task-agent/{id}/chat/conversations", s.handleTaskAgentChatCreate)
	s.router.Get("/api/v1/task-agent/{id}/chat/conversations/{roomID}/messages", s.handleTaskAgentChatMessages)
	s.router.Post("/api/v1/task-agent/{id}/chat/conversations/{roomID}/messages", s.handleTaskAgentChatSendMessage)
	s.router.Patch("/api/v1/task-agent/{id}/chat/conversations/{roomID}/resolution", s.handleTaskAgentChatResolve)
	s.router.Get("/api/v1/task-agent/{id}/mcp/remote-tools", s.handleTaskAgentRemoteMCPTools)
	s.router.Post("/api/v1/task-agent/{id}/mcp/remote-tools/call", s.handleTaskAgentRemoteMCPToolCall)
	s.router.Get("/api/v1/task-agent/{id}/resources/search", s.handleTaskAgentResourceSearch)
	s.router.Post("/api/v1/task-agent/{id}/resources/read", s.handleTaskAgentResourceRead)
	s.router.Post("/api/v1/task-agent/{id}/resources/invoke", s.handleTaskAgentResourceInvoke)
	s.router.Get("/api/v1/task-agent/{id}/resources/grants", s.handleTaskAgentResourceGrants)
	s.router.Post("/api/v1/task-agent/{id}/apps/provision-remote", s.handleTaskAgentProvisionRemoteApp)
	s.router.Post("/api/v1/task-agent/{id}/project-environment/import", s.handleTaskAgentEnvironmentImport)
	s.router.Get("/api/v1/task-agent/{id}/contact-credentials", s.handleTaskAgentContactCredentials)
	s.router.Post("/api/v1/task-agent/{id}/contact-credentials/{credID}/reveal", s.handleTaskAgentContactCredentialReveal)
	s.router.Post("/api/v1/task-agent/{id}/deployment-config", s.handleTaskAgentUpdateDeploymentConfig)
	s.router.Post("/api/v1/task-agent/{id}/events/boundary", s.handleTaskAgentBoundaryEvent)
	s.router.Get("/api/v1/task-agent/{id}/mcp/remote-context", s.handleTaskAgentRemoteMCPContext)
	s.router.Post("/api/v1/task-agent/{id}/mcp/remote-context/resources/read", s.handleTaskAgentRemoteMCPResourceRead)
	s.router.Post("/api/v1/task-agent/{id}/mcp/remote-context/prompts/get", s.handleTaskAgentRemoteMCPPromptGet)
	s.router.Get("/api/v1/task-agent/{id}/reads/tasks", s.handleTaskAgentReadTasks)
	s.router.Get("/api/v1/task-agent/{id}/reads/tasks/{otherID}", s.handleTaskAgentReadTask)
	s.router.Get("/api/v1/task-agent/{id}/reads/projects", s.handleTaskAgentReadProjects)
	s.router.Get("/api/v1/task-agent/{id}/reads/projects/{projectID}", s.handleTaskAgentReadProject)
	s.router.Get("/api/v1/task-agent/{id}/reads/deployments", s.handleTaskAgentReadDeployments)
	s.router.Get("/api/v1/task-agent/{id}/reads/deployments/{depID}", s.handleTaskAgentReadDeployment)
	s.router.Get("/api/v1/task-agent/{id}/reads/server-metrics", s.handleTaskAgentReadProjectServerMetrics)
	s.router.Get("/api/v1/task-agent/{id}/workspace/projects", s.handleTaskAgentWorkspaceProjects)
	s.router.Post("/api/v1/task-agent/{id}/workspace/projects/{projectRef}/open", s.handleTaskAgentWorkspaceProjectOpen)
	s.router.Post("/api/v1/task-agent/{id}/workspace/projects/{projectRef}/push", s.handleTaskAgentWorkspaceProjectPush)
	s.router.Get("/api/v1/projects/{id}/terminal/git-credentials", s.handleProjectTerminalGitCredentials)
	s.router.With(auth.Middleware(s.authSvc)).Post("/api/v1/projects/{id}/terminal/rotate-git-token", s.handleProjectTerminalRotateGitToken)

	// Domain route registrations (root router)
	s.registerSystemRoutes(s.router)
	s.registerTasksRootRoutes(s.router)
	s.registerDeployerRoutes(s.router)
	s.registerWordPressRoutes(s.router)
	s.registerCampaignRoutes(s.router)
	s.registerSponsorshipRoutes(s.router)
	s.registerAgentRoutes(s.router)
	s.registerVisitorChatRoutes(s.router)
	s.registerTeamRoutes(s.router)

	s.router.Get("/api/v1/item-preferences", s.handleItemPreferences)
	s.router.Patch("/api/v1/item-preferences", s.handleItemPreferences)
	s.router.With(auth.Middleware(s.authSvc)).Get("/api/inbox/conversations", s.handleInternalListContacts)
	s.router.With(auth.Middleware(s.authSvc)).Get("/api/conversations", s.handleInternalListContacts)

	s.router.Route("/api/v1", func(r chi.Router) {
		// Domain endpoints in v1
		s.registerSystemV1Routes(r)
		s.registerAuthV1Routes(r)
		s.registerTasksV1Routes(r)
		s.registerDeployerV1Routes(r)
		s.registerWordPressV1Routes(r)
		s.registerCampaignV1Routes(r)
		s.registerSponsorshipV1Routes(r)
		s.registerAgentV1Routes(r)
		s.registerTeamV1Routes(r)

		// Public aliases
		r.Get("/task-agent/{id}", s.handleTaskAgent)
		r.Post("/task-agent/{id}", s.handleTaskAgent)
		r.Post("/task-agent/{id}/push", s.handleTaskAgent)
		r.Post("/task-agent/{id}/publish", s.handleTaskAgent)
		r.Get("/item-preferences", s.handleItemPreferences)
		r.Patch("/item-preferences", s.handleItemPreferences)

		// Public endpoints
		r.Get("/integrations/github/oauth/callback", s.handleGitHubOAuthCallback)
		r.Get("/integrations/google-sheets/oauth/callback", s.handleGoogleSheetsOAuthCallback)
		r.Get("/integrations/google-workspace/oauth/callback", s.handleGoogleWorkspaceOAuthCallback)
		r.Get("/apps/connect-remote/oauth/callback", s.handleRemoteMCPOAuthCallback)
		r.Get("/apps/connect-remote/oauth/client-metadata", s.handleRemoteMCPOAuthClientMetadata)
		r.Get("/auth-status", s.handleGetHarnessAuthStatus)
		r.Post("/auth-init", s.handleInitHarnessAuth)
		r.Post("/auth-code", s.handleSubmitHarnessAuthCode)

		// Runner outbound endpoints (T5 - Authenticated via X-Runner-Token or Owner Token)
		r.Group(func(rr chi.Router) {
			rr.Use(s.runnerAuthMiddleware)
			rr.Post("/runner/heartbeat", s.handleRunnerHeartbeat)
			rr.Post("/runner/claim", s.handleRunnerClaim)
			rr.Post("/runner/attempts/{id}/visual-verification", s.handleRunnerVisualVerification)
			rr.Get("/runner/attempts/{id}/logs", s.handleRunnerGetStreamLogs)
			rr.Get("/runner/attempts/{id}/verification-source", s.handleRunnerVerificationSource)
			rr.Get("/runner/attempts/{id}/terminal-watch", s.handleRunnerTerminalWatch)
			rr.Get("/runner/attempts/{id}/report", s.handleRunnerReadAttemptReport)
			rr.Post("/runner/attempts/{id}/publication/verify", s.handleRunnerVerifyPublication)
			rr.Post("/runner/attempts/{id}/release/prepare", s.handleRunnerNativeReleasePreparation)
			rr.Post("/runner/attempts/{id}/logs", s.handleRunnerStreamLogs)
			rr.Post("/runner/attempts/{id}/steer", s.handleRunnerSteer)
			rr.Post("/runner/attempts/{id}/complete", s.handleRunnerComplete)
		})

		// Protected endpoints (Single-Owner access only)
		r.Group(func(pr chi.Router) {
			pr.Use(auth.Middleware(s.authSvc))

			pr.Get("/auth/me", s.handleAuthMe)
			pr.Patch("/auth/username", s.handleUsername)
			pr.Patch("/auth/email", s.handleEmail)
			pr.Get("/integrations/github/oauth", s.handleGitHubOAuth)
			pr.Post("/integrations/github/oauth", s.handleGitHubOAuth)
			pr.Get("/integrations/github/device/{loginID}", s.handleGitHubDeviceLogin)
			pr.Post("/integrations/github/device/{loginID}/cancel", s.handleGitHubDeviceLogin)
			pr.Get("/integrations/github", s.handleGitHubConnection)
			pr.Put("/integrations/github", s.handleGitHubConnection)
			pr.Delete("/integrations/github", s.handleGitHubConnection)
			pr.Get("/integrations/github/repositories", s.handleGitHubRepositories)
			pr.Get("/integrations/github/repositories/search", s.handleGitHubRepositoriesList)
			pr.Post("/integrations/github/repositories", s.handleGitHubRepositoryCreate)
			pr.Post("/integrations/github/issues", s.handleGitHubIssue)
			pr.Post("/integrations/github/issues/close", s.handleGitHubIssueClose)
			pr.Get("/integrations/github/pulls", s.handleGitHubPullRequests)
			pr.Post("/integrations/github/pulls/close", s.handleGitHubPullRequestClose)
			pr.Get("/integrations/github/open-issues", s.handleGitHubIssuesList)
			pr.With(auth.RequireOwner()).Get("/integrations/google-workspace/oauth/config", s.handleGoogleWorkspaceOAuthConfig)
			pr.With(auth.RequireOwner()).Put("/integrations/google-workspace/oauth/config", s.handleGoogleWorkspaceOAuthConfig)
			pr.Post("/apps/connect-remote/oauth/start", s.handleStartRemoteMCPOAuth)
			pr.Get("/apps/connect-remote/oauth/status/{flowID}", s.handleRemoteMCPOAuthStatus)
			pr.Post("/apps/connect-remote/oauth/cancel/{flowID}", s.handleCancelRemoteMCPOAuth)
			pr.Get("/profile", s.handleProfile)
			pr.Patch("/profile", s.handleProfile)
			pr.Get("/notifications", s.handleNotifications)
			pr.Patch("/notifications", s.handleNotifications)
			pr.Get("/notifications/preferences", s.handleNotificationPreferences)
			pr.Patch("/notifications/preferences", s.handleNotificationPreferences)
			pr.Get("/notifications/push", s.handlePushSubscription)
			pr.Post("/notifications/push", s.handlePushSubscription)
			pr.Delete("/notifications/push", s.handlePushSubscription)
			pr.Post("/auth/password", s.handleAuthPassword)

			// Shared Owner-level encrypted environment (Single Source of Truth)
			pr.With(auth.RequireOwner()).Get("/settings/shared-env", s.handleListSharedEnv)
			pr.With(auth.RequireOwner()).Put("/settings/shared-env", s.handleUpsertSharedEnv)
			pr.With(auth.RequireOwner()).Delete("/settings/shared-env/{key}", s.handleDeleteSharedEnv)

			// Resend Email Integration & Notification Settings (Chat Idle)
			pr.Get("/settings/resend", s.handleGetResendSettings)
			pr.Post("/settings/resend", s.handleSaveResendSettings)
			pr.Patch("/settings/resend", s.handleSaveResendSettings)
			pr.Post("/settings/resend/validate", s.handleValidateResendKey)
			pr.Post("/settings/resend/test", s.handleTestResendEmail)
			pr.Post("/chat/idle/check", s.handleTriggerChatIdleCheck)

			// Instabox / Remote Browser Service Integration
			pr.Get("/settings/instabox", s.handleGetInstaboxSettings)
			pr.Post("/settings/instabox", s.handleSaveInstaboxSettings)
			pr.Patch("/settings/instabox", s.handleSaveInstaboxSettings)
			pr.Post("/settings/instabox/validate", s.handleValidateInstaboxEndpoint)
			pr.With(auth.RequireOwner()).Get("/settings/instabox/runner", s.handleInstaboxRunner)
			pr.With(auth.RequireOwner()).Post("/settings/instabox/runner/exec", s.handleInstaboxRunnerExec)
			pr.With(auth.RequireOwner()).Post("/settings/instabox/runner/{action}", s.handleInstaboxRunnerAction)

			// Tasks endpoints (T4 & T5)
			s.registerTaskRoutes(pr)

			// Projects endpoints (T3)
			s.registerProjectRoutes(pr)

			// Deployer, BYOS, domain, alert, provisioner & script-deploy endpoints (Owner-only)
			s.registerDeployerProtectedRoutes(pr)

			// Sponsorship moderation endpoints (S02.4)
			s.registerSponsorshipProtectedRoutes(pr)

			// Conversational Inbox & Direct Messenger Hub (Sprint 17 & 18)
			s.registerInboxRoutes(pr)

			// Taste & Agent Memory Management (Sprint 43 S43-T2)
			s.registerTasteRoutes(pr)
		})
	})
}

func respondJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]interface{}{
		"error": message,
	})
}
