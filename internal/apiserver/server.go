package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/oauth/oserver"
	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/apps"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/buildinfo"
	"github.com/DarlingGoose/lma/internal/chat"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/deviceauth"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/itemshares"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/media"
	"github.com/DarlingGoose/lma/internal/models"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/peerauth"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/presence"
	"github.com/DarlingGoose/lma/internal/scheduler"
	"github.com/DarlingGoose/lma/internal/shares"
	"github.com/DarlingGoose/lma/internal/tunnel"
	workflowapi "github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/DarlingGoose/mserve"
	"github.com/DarlingGoose/rbac"
	"github.com/go-sql-driver/mysql"
)

type Config struct {
	Listen, DSN, RBACDatabase, OAuthDatabase, SessionSecret string
	PeerSecret, PodID, PeerURL                              string
	RegistrationMode                                        string
	AllowedUsernames                                        []string
	BootstrapAdminUsername                                  string
	BootstrapAdminPassword                                  string
	BootstrapAdminPasswordFile                              string
	Port                                                    int
	PublicURL                                               *url.URL
	SessionRotationInterval                                 time.Duration
	HeartbeatInterval                                       time.Duration
	LeaseTTL                                                time.Duration
	ModelEstimator                                          models.Estimator
	MCPRateLimitPerMin                                      int
	WorkEnabled                                             bool
	Logger                                                  *slog.Logger
}

var databaseName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// Validate requires an explicit shared signing key and one canonical browser origin.
func (c Config) Validate() error {
	if c.PublicURL == nil || c.PublicURL.Host == "" || c.PublicURL.User != nil || c.PublicURL.RawQuery != "" || c.PublicURL.Fragment != "" || c.PublicURL.Path != "" {
		return errors.New("public-url must be an origin without path, query, fragment, or credentials")
	}
	if c.PublicURL.Scheme != "https" {
		host := c.PublicURL.Hostname()
		if c.PublicURL.Scheme != "http" || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
			return errors.New("public-url requires HTTPS except for loopback development")
		}
	}
	if c.DSN == "" {
		return errors.New("db-dsn is required")
	}
	if len(c.SessionSecret) < 32 {
		return errors.New("session-secret must contain at least 32 bytes")
	}
	if c.PeerSecret != "" && len(c.PeerSecret) < peerauth.MinSecretBytes {
		return errors.New("peer-secret must contain at least 32 bytes when configured")
	}
	if !databaseName.MatchString(c.RBACDatabase) || !databaseName.MatchString(c.OAuthDatabase) {
		return errors.New("database names must contain only letters, numbers, and underscores")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("invalid listen port")
	}
	if host, _, err := net.SplitHostPort(c.Listen); err != nil || (host != "" && host != "0.0.0.0" && host != "::") {
		return errors.New("mserve requires listen address 0.0.0.0:port or :port")
	}
	if _, err := NormalizeRegistrationMode(c.RegistrationMode); err != nil {
		return err
	}
	return nil
}

// Runtime holds the initialized LMA API server and its backing services.
type Runtime struct {
	DB          *sql.DB
	RBAC        *rbac.Manager
	Users       user.Store
	SessionKeys *session.RotatingKeyRing
	Policy      authz.Policy
	Devices     deviceauth.Service
	Hub         *tunnel.Hub
	Models      models.Service
	MCP         mcp.Service
	Workspaces  workspace.Service
	DataStore   datastore.Service
	Files       files.Service
	Shares      shares.Service
	ItemShares  itemshares.Service
	Apps        apps.Service
	Scheduler   scheduler.Service
	Media       media.Service
	Presence    presence.Service
	Chat        *chat.Service
	Work        *workflowapi.Service
	workRuntime *workRuntime
	Audit       *AuditStore
	Metrics     *Metrics
	Server      *mserve.Server
	Config      Config
}

func (r *Runtime) Close() error {
	if r == nil {
		return nil
	}
	if r.workRuntime != nil {
		r.workRuntime.close()
	}
	if r.Hub != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		r.Hub.Shutdown(ctx)
		cancel()
	}
	if r.DB != nil {
		return r.DB.Close()
	}
	return nil
}

// Build validates configuration, connects to MySQL/MariaDB, runs migrations,
// seeds LMA RBAC roles, and registers all HTTP endpoints on mserve.
type compositeShareChecker struct {
	checkers []authz.ShareChecker
}

func (c compositeShareChecker) AllowedShare(ctx context.Context, recipientUserID, ownerUserID, connectorID string, action authz.Action, viaApp bool) (bool, error) {
	for _, ch := range c.checkers {
		if ch == nil {
			continue
		}
		ok, err := ch.AllowedShare(ctx, recipientUserID, ownerUserID, connectorID, action, viaApp)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func Build(ctx context.Context, cfg Config) (*Runtime, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	dsn, err := mysql.ParseDSN(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse db-dsn: %w", err)
	}
	dsn.ParseTime = true
	if dsn.DBName != "" && databaseName.MatchString(dsn.DBName) {
		bootstrapDSN := *dsn
		bootstrapDSN.DBName = ""
		if bdb, berr := sql.Open("mysql", bootstrapDSN.FormatDSN()); berr == nil {
			bctx, bcancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = bdb.ExecContext(bctx, "CREATE DATABASE IF NOT EXISTS `"+dsn.DBName+"`")
			bcancel()
			_ = bdb.Close()
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(20)
	db.SetConnMaxLifetime(5 * time.Minute)
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}
	for _, name := range []string{cfg.RBACDatabase, cfg.OAuthDatabase} {
		if _, err := db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+name+"`"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("create database %s: %w", name, err)
		}
	}
	manager, err := rbac.NewMySQLStoreManagerWithDatabase(ctx, db, cfg.RBACDatabase)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize RBAC: %w", err)
	}
	if err := authz.SeedRBAC(ctx, manager); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed RBAC: %w", err)
	}
	oauth, err := oserver.NewMySQLServerWithDatabase(ctx, db, cfg.OAuthDatabase)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize OAuth: %w", err)
	}
	store, err := user.NewMySQLStore(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize user store: %w", err)
	}
	rotation := cfg.SessionRotationInterval
	if rotation <= 0 {
		rotation = 6 * time.Hour
	}
	keys, err := session.NewRotatingKeyRing([]byte(cfg.SessionSecret), rotation, 7*24*time.Hour)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize session keyring: %w", err)
	}
	identity, err := user.NewServerWithKeyRing(store, manager, keys, cfg.PublicURL.Hostname(), "LMA", cfg.PublicURL.String())
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize browser login: %w", err)
	}
	sessions, err := session.NewClientWithKeyRing(oauth, manager, keys, browserSessionTTL)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize session client: %w", err)
	}
	if err := deviceauth.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := MigrateTOTP(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := MigrateRegistrationInvites(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := MigrateUserDiscoverability(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := MigrateOnboardingState(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateWidgetDashboards(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate widget dashboards: %w", err)
	}
	if err := migrateWidgetInstances(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate widget instances: %w", err)
	}
	if err := migrateWidgetBackgroundJobs(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate widget background jobs: %w", err)
	}
	if err := migrateWidgetPlaybackSessions(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate widget playback sessions: %w", err)
	}
	if err := migrateWidgetPlaybackRequests(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate widget playback requests: %w", err)
	}
	if err := plugins.MigrateStore(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	_ = (plugins.Store{DB: db}).SeedOfficialPresets(ctx)
	if err := BootstrapAdminAccount(ctx, store, manager, cfg.BootstrapAdminUsername, cfg.BootstrapAdminPassword, cfg.BootstrapAdminPasswordFile, cfg.Logger); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := MigrateAudit(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := peerauth.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := tunnel.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := models.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := files.MigratePreferences(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := mcp.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := workspace.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := datastore.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateWidgetArtifacts(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := chat.MigrateReliabilityPreferences(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := pluginoauth.Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	shareStore := shares.Store{DB: db}
	if err := shareStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	appStore := apps.Store{DB: db}
	if err := appStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	itemShareStore := itemshares.Store{DB: db}
	if err := itemShareStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	schedStore := scheduler.Store{DB: db}
	if err := schedStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	followUpStore := chat.FollowUpQueueStore{DB: db}
	if err := followUpStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	mediaStore := media.Store{DB: db}
	if err := mediaStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	presenceStore := presence.Store{DB: db}
	if err := presenceStore.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	metrics := NewMetrics()
	auditStore := &AuditStore{DB: db, Metrics: metrics}
	mcpStore := mcp.Store{DB: db}
	policy := authz.Policy{
		Grants: authz.RBACGrantChecker{Manager: manager},
		Shares: compositeShareChecker{
			checkers: []authz.ShareChecker{
				shareStore,
				mcp.GrantShareChecker{Store: mcpStore},
			},
		},
		AppGrants: appStore,
	}
	secureCookie := cfg.PublicURL.Scheme == "https"
	durableLogin := DurableLoginService{
		DB:          db,
		Users:       store,
		SessionKeys: keys,
		PublicHost:  cfg.PublicURL.Hostname(),
		Secure:      secureCookie,
		Audit:       auditStore,
		Metrics:     metrics,
	}
	devices := deviceauth.Service{
		DB:            db,
		Users:         store,
		SessionSecret: []byte(cfg.SessionSecret),
		SessionKeys:   keys,
		Origin:        cfg.PublicURL.String(),
		Policy:        policy,
		OnAudit:       auditStore.Record,
	}

	peerURL := cfg.PeerURL
	if peerURL == "" {
		peerURL = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}
	hub := tunnel.NewHub(
		tunnel.HubConfig{
			PodID:              cfg.PodID,
			PeerURL:            peerURL,
			PeerSecret:         cfg.PeerSecret,
			HeartbeatInterval:  cfg.HeartbeatInterval,
			LeaseTTL:           cfg.LeaseTTL,
			RequirePrivatePeer: true,
			Logger:             cfg.Logger,
		},
		tunnel.Store{DB: db},
		devices.AuthenticateToken,
		func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		policy,
		peerauth.MySQLNonceStore{DB: db},
	)
	devices.OnRevoke = func(ctx context.Context, connectorID string) {
		_ = hub.RevokeConnector(ctx, connectorID)
	}
	devices.OnPurge = func(ctx context.Context, connectorID, ownerUserID string) {
		_ = hub.RevokeConnector(ctx, connectorID)
		_ = tunnel.Store{DB: db}.DeleteConnector(ctx, connectorID, ownerUserID)
	}
	skillStore := plugins.SkillStore{DB: db}
	hub.OnCapabilitiesSync = func(ctx context.Context, connectorID, ownerUserID string, caps tunnel.Capabilities, leaseExpiresAt time.Time) {
		_ = mcpStore.SyncConnectorCatalog(ctx, connectorID, ownerUserID, caps, leaseExpiresAt)
		if caps.Plugins != nil {
			_ = skillStore.SyncConnectorSkills(ctx, ownerUserID, connectorID, caps.Plugins.Skills)
		}
	}
	hub.OnConnectorOffline = func(ctx context.Context, connectorID string) {
		_ = mcpStore.MarkConnectorOffline(ctx, connectorID)
	}
	hub.OnSweepStale = func(ctx context.Context) {
		_ = mcpStore.ExpireStaleServers(ctx)
	}
	hub.TargetCLIVersion = func() string {
		return buildinfo.CurrentInfo().CLI.Latest
	}
	hub.StartSweeper(ctx, cfg.HeartbeatInterval)

	shareSvc := shares.Service{
		Store:      shareStore,
		Connectors: tunnel.Store{DB: db},
		Users:      store,
		Tracker:    shares.NewActiveTracker(),
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		OnAudit: func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int) {
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind:  string(authz.BrowserPrincipal),
				ActorID:    actorUserID,
				ScopeKind:  scopeKind,
				ScopeID:    scopeID,
				Operation:  operation,
				TargetID:   targetID,
				Decision:   decision,
				StatusCode: statusCode,
			})
		},
	}
	appSvc := apps.Service{
		Store:      appStore,
		Connectors: tunnel.Store{DB: db},
		Shares:     &shareSvc,
		Hub:        hub,
		Policy:     policy,
		Tracker:    apps.NewActiveTracker(),
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		OnAudit: func(ctx context.Context, actorKind, actorID, operation, targetID, decision string, statusCode int) {
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind:  actorKind,
				ActorID:    actorID,
				ScopeKind:  string(authz.UserScope),
				ScopeID:    actorID,
				Operation:  operation,
				TargetID:   targetID,
				Decision:   decision,
				StatusCode: statusCode,
			})
		},
	}
	schedSvc := scheduler.Service{
		Store:      schedStore,
		Connectors: tunnel.Store{DB: db},
		Policy:     policy,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	openAISvc := opencode.OpenAIAdapterService{
		Connectors: tunnel.Store{DB: db},
		Hub:        hub,
		Policy:     policy,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	openCodeWS := opencode.WorkspaceHTTPService{
		Connectors: tunnel.Store{DB: db},
		Hub:        hub,
		Policy:     policy,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	modelSvc := models.Service{
		Store:       models.Store{DB: db},
		Connectors:  tunnel.Store{DB: db},
		Hub:         hub,
		Policy:      policy,
		ShareFilter: shareSvc,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		Estimator: cfg.ModelEstimator,
	}
	mcpSvc := mcp.Service{
		UIEnabled:  os.Getenv("LMA_MCP_UI_ENABLED") == "1",
		Store:      mcpStore,
		Connectors: tunnel.Store{DB: db},
		Hub:        hub,
		Policy:     policy,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		TokenAuth:   devices.AuthenticateToken,
		RateLimiter: mcp.NewRateLimiter(cfg.MCPRateLimitPerMin, time.Minute),
		OnAudit: func(ctx context.Context, actorUserID, action, scopeKind, scopeID, outcome string, detail map[string]any) {
			target, _ := detail["server_id"].(string)
			if tn, _ := detail["tool_name"].(string); tn != "" {
				target = target + "/" + tn
			}
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind: string(authz.BrowserPrincipal),
				ActorID:   actorUserID,
				ScopeKind: scopeKind,
				ScopeID:   scopeID,
				Operation: action,
				TargetID:  target,
				Decision:  outcome,
			})
		},
	}
	workspaceSvc := workspace.Service{
		Store:      workspace.Store{DB: db},
		Connectors: tunnel.Store{DB: db},
		Users:      store,
		PublicURL:  cfg.PublicURL.String(),
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		OnAudit: func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int) {
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind:  string(authz.BrowserPrincipal),
				ActorID:    actorUserID,
				ScopeKind:  scopeKind,
				ScopeID:    scopeID,
				Operation:  operation,
				TargetID:   targetID,
				Decision:   decision,
				StatusCode: statusCode,
			})
		},
	}
	dataSvc := datastore.Service{
		Hosted:     datastore.HostedStore{DB: db, EncryptionKey: datastore.DeriveEncryptionKey(cfg.SessionSecret)},
		Workspaces: workspaceSvc.Store,
		Connectors: tunnel.Store{DB: db},
		Hub:        hub,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		OnAudit: func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int) {
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind:  string(authz.BrowserPrincipal),
				ActorID:    actorUserID,
				ScopeKind:  scopeKind,
				ScopeID:    scopeID,
				Operation:  operation,
				TargetID:   targetID,
				Decision:   decision,
				StatusCode: statusCode,
			})
		},
	}
	pluginOAuthProviders := &pluginoauth.ProviderStore{
		DB:            db,
		EncryptionKey: pluginoauth.DeriveProviderKey(cfg.SessionSecret),
	}
	pluginOAuthResolver := pluginoauth.NewResolver(func(ctx context.Context, userID string) (datastore.Backend, datastore.StorageMode, error) {
		backend, mode, _, err := dataSvc.ResolveBackend(ctx, userID, "")
		return backend, mode, err
	}, nil)
	pluginOAuthResolver.Providers = pluginOAuthProviders
	mcpSvc.OAuthResolver = pluginOAuthResolver
	mcpSvc.CheckProjectMCPServer = func(ctx context.Context, userID, projectID, serverID string) error {
		acc, err := workspaceSvc.Store.CheckProjectAccess(ctx, userID, projectID)
		if err != nil {
			return fmt.Errorf("project access denied: %w", err)
		}
		if !acc.Project.IsMCPServerAllowed(serverID) {
			return fmt.Errorf("MCP server %q is not allowed in project %q", serverID, acc.Project.Name)
		}
		return nil
	}
	publicAPIURL := ""
	if cfg.PublicURL != nil {
		publicAPIURL = cfg.PublicURL.String()
	}
	pluginOAuthSvc := pluginoauth.Service{
		Resolver:     pluginOAuthResolver,
		States:       &pluginoauth.StateStore{DB: db},
		Providers:    pluginOAuthProviders,
		PublicAPIURL: publicAPIURL,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		IsAdmin: func(ctx context.Context, userID string) bool {
			return policy.Check(ctx, authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}, authz.Resource{ScopeKind: authz.PlatformScope, ScopeID: "platform"}, authz.AuditRead) == nil
		},
		LookupAuth: func(ctx context.Context, connectorID, serverID string) (*tunnel.MCPAuthMetadata, error) {
			srv, err := mcpSvc.Store.GetServer(ctx, connectorID, serverID)
			if err != nil || srv == nil {
				return nil, err
			}
			return srv.Auth, nil
		},
	}
	fileShareStore := &files.FileShareStore{DB: db}
	if err := files.MigrateFileShares(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate file shares: %w", err)
	}
	filesSvc := files.Service{
		DB:              db,
		Connectors:      tunnel.Store{DB: db},
		Hub:             hub,
		Policy:          policy,
		FileShares:      fileShareStore,
		ShareUsers:      store,
		ShareWorkspaces: fileShareWorkspaceAdapter{store: workspaceSvc.Store},
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	itemShareSvc := itemshares.Service{
		Store:      itemShareStore,
		DataStore:  dataSvc,
		Workspaces: workspaceSvc.Store,
		Users:      store,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		OnAudit: func(ctx context.Context, actorUserID, operation, targetID, decision string, statusCode int) {
			auditStore.Record(ctx, deviceauth.AuditEvent{
				ActorKind:  string(authz.BrowserPrincipal),
				ActorID:    actorUserID,
				ScopeKind:  string(authz.UserScope),
				ScopeID:    actorUserID,
				Operation:  operation,
				TargetID:   targetID,
				Decision:   decision,
				StatusCode: statusCode,
			})
		},
	}
	mediaSvc := media.Service{
		Store: mediaStore,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	presenceSvc := presence.Service{
		Store:      presenceStore,
		Workspaces: workspaceSvc.Store,
		Avatars:    mediaStore,
		Users:      store,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
	}
	chatBudgets, err := readChatBudgetEnvironment()
	if err != nil {
		return nil, err
	}
	chatSvc := &chat.Service{
		MCPUIEnabled:         os.Getenv("LMA_MCP_UI_ENABLED") == "1",
		ContextBudgetChars:   chatBudgets.contextBudgetChars,
		KeepRecentMessages:   chatBudgets.keepRecentMessages,
		MemoryRecallLimit:    chatBudgets.memoryRecallLimit,
		ToolBudgetCaps:       chatBudgets.toolCaps,
		VerifierMCPReadTools: chat.ParseVerifierMCPReadTools(os.Getenv("LMA_VERIFIER_MCP_READ_TOOLS")),
		DataStore:            dataSvc,
		Workspaces:           workspaceSvc.Store,
		Connectors:           tunnel.Store{DB: db},
		MCPStore:             mcpStore,
		OAuthResolver:        pluginOAuthResolver,
		Files:                &filesSvc,
		OpenCode:             &openCodeWS,
		ModelContextLookup: func(ctx context.Context, connectorID, modelName string) (string, int, bool) {
			rec, ok, err := modelSvc.Store.GetModelContextSetting(ctx, connectorID, modelName)
			if err != nil || !ok {
				return "", 0, false
			}
			return rec.ContextMode, rec.ContextMaxTokens, true
		},
		OnModelPulled:    modelSvc.RecordPulledModel,
		Shares:           &shareSvc,
		FollowUps:        followUpStore,
		ReliabilityPrefs: &chat.ReliabilityPreferencesStore{DB: db},
		Hub:              hub,
		PeerURL:          peerURL,
		Policy:           policy,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		Speed:       chat.NewSpeedTracker(),
		Skills:      chatSkillAdapter{store: skillStore},
		PluginStore: chatPluginStoreAdapter{store: plugins.Store{DB: db}},
		OnItemDeleted: func(ctx context.Context, ownerID, itemKind, itemID string) {
			_ = itemShareStore.CloseForDeletedItem(ctx, ownerID, itemKind, itemID)
		},
		UsernameLookup: func(ctx context.Context, userID string) string {
			if u, err := store.GetUserByID(ctx, userID); err == nil && u != nil && u.Username != "" {
				return u.Username
			}
			return ""
		},
	}

	workSvc, workRunner, err := buildWorkService(ctx, db, cfg, workspaceSvc.Store, dataSvc, func(r *http.Request) (*session.UserSessionData, error) {
		return session.GetSessionFromCookieWithKeyRing(r, keys)
	}, hub, &policy, shareSvc)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	s := mserve.NewServer("lma", manager, nil, sessions, mserve.SSLConfig{Port: cfg.Port, DefaultHostName: cfg.PublicURL.Hostname()})
	s.AddOrigin(cfg.PublicURL.String())
	s.AddMiddleware(requestLogMiddleware(cfg.Logger, metrics))
	s.AddMiddleware(originGuard(cfg.PublicURL.String()))
	s.AddMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
			}
			next.ServeHTTP(w, r)
		})
	})

	regMode, err := NormalizeRegistrationMode(cfg.RegistrationMode)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	cfg.RegistrationMode = regMode
	registrationSvc := RegistrationService{
		DB:               db,
		Users:            store,
		Mode:             regMode,
		AllowedUsernames: NormalizeAllowedUsernames(cfg.AllowedUsernames),
		Policy:           policy,
		PublicURL:        cfg.PublicURL.String(),
		InnerRegister:    identity.RegisterHandler,
		Audit:            auditStore,
	}
	privacySvc := UserPrivacyService{
		DB:    db,
		Users: store,
	}
	pluginStoreSvc := plugins.StoreService{
		Store:      plugins.Store{DB: db},
		Skills:     skillStore,
		Connectors: tunnel.Store{DB: db},
		Hub:        hub,
		Users:      store,
		SessionUser: func(r *http.Request) (*session.UserSessionData, error) {
			return session.GetSessionFromCookieWithKeyRing(r, keys)
		},
		IsAdmin: func(ctx context.Context, userID string) bool {
			return policy.Check(ctx, authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}, authz.Resource{ScopeKind: authz.PlatformScope, ScopeID: "platform"}, authz.AuditRead) == nil
		},
		DeviceAuth: func(ctx context.Context, rawToken string) (string, error) {
			_, uid, err := devices.AuthenticateToken(ctx, rawToken)
			return uid, err
		},
	}

	widgetSvc := &widgetRuntime{db: db, connectors: tunnel.Store{DB: db}, mcp: mcpSvc, files: &filesSvc, hlsKey: []byte(cfg.SessionSecret)}
	widgetSvc.actionGuards = make(map[widgetActionGuardKey]widgetActionGuard)
	for _, toolName := range []string{"set_default_output", "move_stream", "unmute_output", "start_playback"} {
		widgetSvc.actionGuards[widgetActionGuardKey{pluginID: "audio", toolName: toolName}] = widgetSvc.guardAudioDestination
	}
	chatSvc.WidgetSnapshot = widgetSvc.snapshotForChat
	chatSvc.WidgetRegister = widgetSvc.registerInstance
	chatSvc.WidgetInteract = widgetSvc.agentInteract
	widgetDashboardSvc := widgetDashboardService{DB: db, Workspaces: workspaceSvc.Store, Connectors: tunnel.Store{DB: db}, Runtime: widgetSvc, SessionUser: mcpSvc.SessionUser}
	if err := s.AddEndpoints(ctx,
		&mserve.Endpoint{Path: "/v1/plugins/store", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleList},
		&mserve.Endpoint{Path: "/v1/plugins/store", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandlePublish},
		&mserve.Endpoint{Path: "/v1/plugins/store/verify", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleVerify},
		&mserve.Endpoint{Path: "/v1/plugins/store/{slug}/preview", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandlePreview},
		&mserve.Endpoint{Path: "/v1/plugins/store/{slug}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleGet},
		&mserve.Endpoint{Path: "/v1/plugins/store/{slug}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleDelete},
		&mserve.Endpoint{Path: "/v1/plugins/store/{slug}/install", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleInstall},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/plugins/manage", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginStoreSvc.HandleRemoteManage},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/configs/validate", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginStoreSvc.HandleValidateRemoteYAML},
		&mserve.Endpoint{Path: "/v1/skills", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleListSkills},
		&mserve.Endpoint{Path: "/v1/skills", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleCreateSkill},
		&mserve.Endpoint{Path: "/v1/skills/{slug}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleUpdateSkill},
		&mserve.Endpoint{Path: "/v1/skills/{slug}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Public: true}, Handler: pluginStoreSvc.HandleDeleteSkill},
		&mserve.Endpoint{Path: "/user/registration-policy", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: registrationSvc.HandlePolicy},
		&mserve.Endpoint{Path: "/user/register", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: registrationSvc.HandleRegister},
		&mserve.Endpoint{Path: "/v1/user/privacy", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: privacySvc.HandleUpdatePrivacy},
		&mserve.Endpoint{Path: "/v1/user/onboarding", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleGet},
		&mserve.Endpoint{Path: "/v1/user/onboarding", Methods: []string{http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandlePatch},
		&mserve.Endpoint{Path: "/v1/user/onboarding/complete", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleComplete},
		&mserve.Endpoint{Path: "/v1/user/onboarding/skip", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleSkip},
		&mserve.Endpoint{Path: "/v1/user/onboarding/reset", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleReset},
		&mserve.Endpoint{Path: "/v1/user/preferences", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleGetUIPreferences},
		&mserve.Endpoint{Path: "/v1/user/preferences", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: (OnboardingService{DB: db}).HandleUpdateUIPreferences},
		&mserve.Endpoint{Path: "/v1/users/search", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: privacySvc.HandleSearchUsers},
		&mserve.Endpoint{Path: "/v1/admin/invites", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: registrationSvc.HandleListInvites},
		&mserve.Endpoint{Path: "/v1/admin/invites", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: registrationSvc.HandleCreateInvite},
		&mserve.Endpoint{Path: "/v1/admin/invites/{id}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: registrationSvc.HandleRevokeInvite},
		&mserve.Endpoint{Path: "/user/login", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: durableLogin.LoginPasswordHandler},
		&mserve.Endpoint{Path: "/user/login/totp", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: durableLogin.LoginTOTPHandler},
		&mserve.Endpoint{Path: "/user/logout", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: func(w http.ResponseWriter, _ *http.Request) {
			cookie := &http.Cookie{Name: "session", Path: "/", MaxAge: -1, HttpOnly: true, Secure: secureCookie, SameSite: http.SameSiteLaxMode}
			if secureCookie {
				cookie.SameSite = http.SameSiteNoneMode
				cookie.Partitioned = true
			}
			http.SetCookie(w, cookie)
			w.WriteHeader(http.StatusNoContent)
		}},
		&mserve.Endpoint{Path: "/user", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
				http.Error(w, "browser session required", http.StatusUnauthorized)
				return
			}
			ses, err := session.GetSession(r.Context())
			if err != nil || ses.UserID == "" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			u, err := store.GetUserByID(r.Context(), ses.UserID)
			if err != nil {
				http.Error(w, "user unavailable", http.StatusUnauthorized)
				return
			}
			resp := map[string]any{
				"id":           u.ID,
				"username":     u.Username,
				"is_admin":     registrationSvc.IsPlatformAdmin(r.Context(), u.ID),
				"discoverable": GetUserDiscoverable(r.Context(), db, u.ID),
			}
			if etag := mediaStore.GetAvatarETag(r.Context(), u.ID); etag != "" {
				resp["avatar_url"] = fmt.Sprintf("/v1/users/%s/avatar?v=%s", u.ID, etag)
			}
			if ws, defProj, err := workspaceSvc.Store.EnsurePersonalWorkspace(r.Context(), u.ID); err == nil {
				resp["personal_workspace_id"] = ws.ID
				resp["default_project_id"] = defProj.ID
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		}},
		&mserve.Endpoint{Path: "/v1/auth/cli/authorize", Methods: []string{http.MethodGet, http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.Authorize},
		&mserve.Endpoint{Path: "/v1/auth/cli/sign-in", Methods: []string{http.MethodGet, http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: browserLogin(durableLogin)},
		&mserve.Endpoint{Path: "/v1/auth/cli/token", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.Token},
		&mserve.Endpoint{Path: "/v1/auth/cli/token", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.RevokeSelf},
		&mserve.Endpoint{Path: "/v1/auth/cli/token/rotate", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.RotateToken},
		&mserve.Endpoint{Path: "/v1/auth/device/authorize", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.DeviceAuthorize},
		&mserve.Endpoint{Path: "/v1/auth/device/verify", Methods: []string{http.MethodGet, http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: devices.DeviceVerify},
		&mserve.Endpoint{Path: "/v1/auth/device/token", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: devices.DeviceToken},
		&mserve.Endpoint{Path: "/v1/devices", Methods: []string{http.MethodGet, http.MethodPatch, http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: devices.Devices},
		&mserve.Endpoint{Path: "/v1/connectors/tunnel", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: hub.HandleTunnelWS},
		&mserve.Endpoint{Path: "/v1/connectors", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: hub.HandleListConnectors},
		&mserve.Endpoint{Path: "/v1/connectors/events", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: hub.HandleConnectorEvents},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: hub.HandleGetConnector},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/update", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: hub.HandleRemoteUpdate},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/prefer", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleSetPreferred},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/default-model", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleSetDefaultModel},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/inference-pause", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSetInferencePaused},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/single-model", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSetSingleModelPerDevice},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/unload-models", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleUnloadModels},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/benchmark", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleBenchmarkModel},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/speeds", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetConnectorSpeeds},
		&mserve.Endpoint{Path: "/v1/models/preferences", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleGetPreferences},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/models", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleListModels},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/models/context", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleSetModelContext},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/models/pull/preflight", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandlePreflight},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/models/pull", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandlePullModel},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/models/{modelName}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleDeleteModel},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/queue/policy", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: schedSvc.HandleGetPolicy},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/queue/policy", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: schedSvc.HandleSavePolicy},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/queue", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: schedSvc.HandleGetQueue},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/queue/{itemId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: schedSvc.HandleCancelQueueItem},
		&mserve.Endpoint{Path: "/v1/files/preferences", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleGetPreferences},
		&mserve.Endpoint{Path: "/v1/files/preferences", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleSetPreferences},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleList},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleDelete},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/quota", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleQuota},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/audit", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleAudit},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/download", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleDownload},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/upload", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleUpload},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/rename", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleRename},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/execute", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleExecute},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/files/execute/events", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleExecuteEvents},
		&mserve.Endpoint{Path: "/v1/shares", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleListShares},
		&mserve.Endpoint{Path: "/v1/shares", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleCreateShare},
		&mserve.Endpoint{Path: "/v1/shares/connectors", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleListSharedConnectors},
		&mserve.Endpoint{Path: "/v1/shares/{shareId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleUpdateShare},
		&mserve.Endpoint{Path: "/v1/shares/{shareId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleRevokeShare},
		&mserve.Endpoint{Path: "/v1/shares/{shareId}/respond", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleRespondShare},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/devices", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleListWorkspaceDevices},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/devices", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleShareWorkspaceDevice},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/devices/{connectorId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: shareSvc.HandleUnshareWorkspaceDevice},
		&mserve.Endpoint{Path: "/v1/item-shares", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleList},
		&mserve.Endpoint{Path: "/v1/item-shares", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleCreate},
		&mserve.Endpoint{Path: "/v1/item-shares/{shareId}/respond", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleRespond},
		&mserve.Endpoint{Path: "/v1/item-shares/{shareId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleRevoke},
		&mserve.Endpoint{Path: "/v1/item-shares/{shareId}/conversations/{conversationId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleReadSharedConversation},
		&mserve.Endpoint{Path: "/v1/item-shares/memories/recall", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: itemShareSvc.HandleRecallSharedMemories},
		&mserve.Endpoint{Path: "/v1/apps", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: appSvc.HandleListAppsAndGrants},
		&mserve.Endpoint{Path: "/v1/apps", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: appSvc.HandleRegisterApp},
		&mserve.Endpoint{Path: "/v1/apps/grants/{grantId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: appSvc.HandleUpdateGrant},
		&mserve.Endpoint{Path: "/v1/apps/grants/{grantId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: appSvc.HandleRevokeGrant},
		&mserve.Endpoint{Path: "/v1/oauth/authorize", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: appSvc.HandleAuthorize},
		&mserve.Endpoint{Path: "/v1/oauth/token", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: appSvc.HandleToken},
		&mserve.Endpoint{Path: "/v1/ext/connectors", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: appSvc.HandleExternalConnectors},
		&mserve.Endpoint{Path: "/v1/ext/inference/stream", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: appSvc.HandleExternalInferenceStream},
		&mserve.Endpoint{Path: "/v1/ext/inference/managed", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: appSvc.HandleExternalManagedInference},
		&mserve.Endpoint{Path: "/v1/openai/v1/chat/completions", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openAISvc.HandleChatCompletions},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleListSessions},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleCreateSession},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleGetSession},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleCloseSession},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/files", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleListFiles},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/file", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleReadFile},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/edits", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleProposeEdit},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/edits/{editId}/apply", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleApplyEdit},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/commands", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleRequestCommand},
		&mserve.Endpoint{Path: "/v1/connectors/{connectorId}/opencode/sessions/{sessionId}/commands/{cmdId}/respond", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: openCodeWS.HandleRespondCommand},
		&mserve.Endpoint{Path: "/v1/inference/stream", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: modelSvc.HandleInferenceStream},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/sources/{sourceId}/snapshot", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleSnapshot},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleResource},
		&mserve.Endpoint{
			Path:    "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/playback",
			Methods: []string{http.MethodPost},
			Access:  mserve.AccessPolicy{Authenticated: true},
			Handler: widgetSvc.HandleCreatePlayback,
		},
		&mserve.Endpoint{
			Path:    "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/playback/{sessionId}",
			Methods: []string{http.MethodDelete},
			Access:  mserve.AccessPolicy{Authenticated: true},
			Handler: widgetSvc.HandleClosePlayback,
		},
		&mserve.Endpoint{
			Path:    "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/playback/{sessionId}/stream",
			Methods: []string{http.MethodGet},
			Access:  mserve.AccessPolicy{Authenticated: true},
			Handler: widgetSvc.HandlePlaybackVideo,
		},
		&mserve.Endpoint{
			Path:    "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/playback/{sessionId}/hls",
			Methods: []string{http.MethodGet},
			Access:  mserve.AccessPolicy{Authenticated: true},
			Handler: widgetSvc.HandlePlaybackHLS,
		},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/stream", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleVideoStream},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/resources/{resourceId}/hls", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleHLSStream},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/sources/{sourceId}/artifacts/{artifactId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleArtifact},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/assets/{digest}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleAsset},
		&mserve.Endpoint{Path: "/v1/widgets/dashboard", Methods: []string{http.MethodGet, http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetDashboardSvc.Handle},
		&mserve.Endpoint{Path: "/v1/widgets/workspace-layout", Methods: []string{http.MethodGet, http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetDashboardSvc.HandleWorkspaceLayout},
		&mserve.Endpoint{Path: "/v1/widget-instances", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstanceCollection},
		&mserve.Endpoint{Path: "/v1/widget-instances/{instanceId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstance},
		&mserve.Endpoint{Path: "/v1/widget-instances/{instanceId}/state", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstanceState},
		&mserve.Endpoint{Path: "/v1/widget-instances/{instanceId}/sources/{sourceId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstanceSource},
		&mserve.Endpoint{Path: "/v1/widget-instances/{instanceId}/refresh", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstanceRefresh},
		&mserve.Endpoint{Path: "/v1/widget-instances/{instanceId}/actions/{actionId}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleInstanceAction},
		&mserve.Endpoint{Path: "/v1/widgets/dashboards", Methods: []string{http.MethodGet, http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetDashboardSvc.HandleNamedCollection},
		&mserve.Endpoint{Path: "/v1/widgets/dashboards/{dashboardId}", Methods: []string{http.MethodGet, http.MethodPut, http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetDashboardSvc.HandleNamedItem},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/sources/{sourceId}/subscriptions", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleSubscribe},
		&mserve.Endpoint{Path: "/v1/widgets/subscriptions/{subscriptionId}", Methods: []string{http.MethodGet, http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleSubscription},
		&mserve.Endpoint{Path: "/v1/widgets/subscriptions/{subscriptionId}/events", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleSubscriptionEvents},
		&mserve.Endpoint{Path: "/v1/widgets/background-jobs", Methods: []string{http.MethodGet, http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleBackgroundJobs},
		&mserve.Endpoint{Path: "/v1/widgets/background-jobs/{jobId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleBackgroundJob},
		&mserve.Endpoint{Path: "/v1/widgets/background-notifications", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleBackgroundNotifications},
		&mserve.Endpoint{Path: "/v1/widgets/background-notifications/{notificationId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleBackgroundNotification},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/actions/{actionId}/approve", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleApprove},
		&mserve.Endpoint{Path: "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/actions/{actionId}/invoke", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: widgetSvc.HandleAction},
		&mserve.Endpoint{
			Path:    "/v1/widgets/{connectorId}/{pluginId}/{widgetId}/parameters/{parameterId}/options",
			Methods: []string{http.MethodPost},
			Access: mserve.AccessPolicy{
				Authenticated: true,
			},
			Handler: widgetSvc.HandleParameterOptions,
		},
		&mserve.Endpoint{Path: "/v1/mcp/servers", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: mcpSvc.HandleListServers},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleUpdateServer},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleDeleteServer},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}/tools", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: mcpSvc.HandleListServerTools},
		&mserve.Endpoint{Path: "/v1/mcp/grants", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleListGrants},
		&mserve.Endpoint{Path: "/v1/mcp/grants", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleGrantTool},
		&mserve.Endpoint{Path: "/v1/mcp/grants/{grantId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleRevokeGrant},
		&mserve.Endpoint{Path: "/v1/mcp/approvals", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleCreateApproval},
		&mserve.Endpoint{Path: "/v1/mcp/audit", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleListAudit},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}/tools/{toolName}/policy", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mcpSvc.HandleSetToolPolicy},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}/tools/{toolName}/call", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: mcpSvc.HandleCallTool},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}/tools/{toolName}/ui", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: mcpSvc.HandleReadToolUI},
		&mserve.Endpoint{Path: "/v1/mcp/servers/{serverId}/prompts/{promptName}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: mcpSvc.HandleGetPrompt},
		&mserve.Endpoint{Path: "/v1/integrations/oauth", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleList},
		&mserve.Endpoint{Path: "/v1/integrations/credentials", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleListStaticCredentials},
		&mserve.Endpoint{Path: "/v1/integrations/credentials", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleUpsertStaticCredential},
		&mserve.Endpoint{Path: "/v1/integrations/credentials/schema", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleCredentialSchema},
		&mserve.Endpoint{Path: "/v1/integrations/credentials/{key}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleDeleteStaticCredential},
		&mserve.Endpoint{Path: "/v1/integrations/oauth/providers", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleListPublicProviders},
		&mserve.Endpoint{Path: "/v1/integrations/oauth/start", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleStart},
		&mserve.Endpoint{Path: "/v1/integrations/oauth/callback", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleCallback},
		&mserve.Endpoint{Path: "/v1/integrations/oauth/{integrationKey}/trust", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleSetTrust},
		&mserve.Endpoint{Path: "/v1/integrations/oauth/{integrationKey}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleDelete},
		&mserve.Endpoint{Path: "/v1/admin/oauth-providers", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleAdminListProviders},
		&mserve.Endpoint{Path: "/v1/admin/oauth-providers/{providerId}", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleAdminUpsertProvider},
		&mserve.Endpoint{Path: "/v1/admin/oauth-providers/{providerId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: pluginOAuthSvc.HandleAdminDeleteProvider},
		&mserve.Endpoint{Path: "/v1/workspaces", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListWorkspaces},
		&mserve.Endpoint{Path: "/v1/workspaces", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleCreateWorkspace},
		&mserve.Endpoint{Path: "/v1/workspaces/join/preview", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: workspaceSvc.HandlePreviewInviteLink},
		&mserve.Endpoint{Path: "/v1/workspaces/join", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleJoinWorkspaceByLink},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleUpdateWorkspace},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/invitations", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleCreateInvitation},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/invitations/{invitationId}/respond", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleRespondInvitation},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/invite-links", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListInviteLinks},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/invite-links", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleCreateInviteLink},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/invite-links/{linkId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleRevokeInviteLink},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/members", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListWorkspaceMembers},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/members/{memberUserId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleUpdateWorkspaceMember},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/members/{memberUserId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleRemoveWorkspaceMember},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/projects", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListWorkspaceProjects},
		&mserve.Endpoint{Path: "/v1/workspaces/{workspaceId}/projects", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleCreateProject},
		&mserve.Endpoint{Path: "/v1/projects", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListAllProjects},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleGetProject},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleUpdateProject},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/move", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleMoveProject},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/storage/migrate", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleMigrateProjectStorage},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/instructions/effective", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleEffectiveInstructions},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/members", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleListProjectMembers},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/members/{memberUserId}", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleSetProjectMember},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/members/{memberUserId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workspaceSvc.HandleRemoveProjectMember},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/presence", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: presenceSvc.HandleListPresence},
		&mserve.Endpoint{Path: "/v1/projects/{projectId}/presence", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: presenceSvc.HandleUpdatePresence},
		&mserve.Endpoint{Path: "/v1/user/avatar", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mediaSvc.HandleUploadAvatar},
		&mserve.Endpoint{Path: "/v1/user/avatar", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mediaSvc.HandleDeleteAvatar},
		&mserve.Endpoint{Path: "/v1/users/{userId}/avatar", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: mediaSvc.HandleGetUserAvatar},
		&mserve.Endpoint{Path: "/v1/storage/mode", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: dataSvc.HandleGetStorageMode},
		&mserve.Endpoint{Path: "/v1/storage/mode", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: dataSvc.HandleSetStorageMode},
		&mserve.Endpoint{Path: "/v1/storage/export", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: dataSvc.HandleExportStorage},
		&mserve.Endpoint{Path: "/v1/chat/conversations", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleListConversations},
		&mserve.Endpoint{Path: "/v1/chat/conversations", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCreateConversation},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetConversation},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/tool-outputs/{artifactId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetToolOutput},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleUpdateConversation},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/move", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleMoveConversation},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleDeleteConversation},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/messages", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleStreamTurn},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/compact/preview", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCompactPreview},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/compact/apply", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCompactApply},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/compact/rollback", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCompactRollback},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleListFollowUpQueue},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleEnqueueFollowUp},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleDeleteFollowUp},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue/pause", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandlePauseFollowUpQueue},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue/resume", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleResumeFollowUpQueue},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue/{itemId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleUpdateFollowUp},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/queue/{itemId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleDeleteFollowUp},
		&mserve.Endpoint{Path: "/v1/chat/conversations/{conversationId}/active", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleActiveTurnStatus},
		&mserve.Endpoint{Path: "/v1/chat/stream", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleStreamTurn},
		&mserve.Endpoint{Path: "/v1/chat/tool-approvals/{callId}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleRespondToolApproval},
		&mserve.Endpoint{Path: "/v1/chat/divided", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleDividedTask},
		&mserve.Endpoint{Path: "/v1/routing/preview", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleRoutePreview},
		&mserve.Endpoint{Path: "/v1/chat/turns/{turnId}/cancel", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCancelTurn},
		&mserve.Endpoint{Path: "/v1/chat/search", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSearch},
		&mserve.Endpoint{Path: "/v1/chat/link-preview", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleLinkPreview},
		&mserve.Endpoint{Path: "/v1/chat/search/reindex", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleReindex},
		&mserve.Endpoint{Path: "/v1/chat/instructions", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetInstructions},
		&mserve.Endpoint{Path: "/v1/chat/instructions", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSaveInstructions},
		&mserve.Endpoint{Path: "/v1/files/shares", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleListFileShares},
		&mserve.Endpoint{Path: "/v1/files/shares", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleCreateFileShare},
		&mserve.Endpoint{Path: "/v1/files/shares/{shareId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: filesSvc.HandleRevokeFileShare},
		&mserve.Endpoint{Path: "/v1/chat/instructions/history", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleClearInstructionsHistory},
		&mserve.Endpoint{Path: "/v1/chat/memories", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleListMemories},
		&mserve.Endpoint{Path: "/v1/chat/memories", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleCreateMemory},
		&mserve.Endpoint{Path: "/v1/chat/memories/search", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSearchMemories},
		&mserve.Endpoint{Path: "/v1/chat/memories/deduplicate", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleDeduplicateMemories},
		&mserve.Endpoint{Path: "/v1/chat/memories/{memoryId}", Methods: []string{http.MethodPut, http.MethodPatch}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleUpdateMemory},
		&mserve.Endpoint{Path: "/v1/chat/memories/{memoryId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleForgetMemory},
		&mserve.Endpoint{Path: "/v1/chat/retention", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetRetention},
		&mserve.Endpoint{Path: "/v1/chat/retention", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSaveRetention},
		&mserve.Endpoint{Path: "/v1/chat/retention/purge", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleBulkPurge},
		&mserve.Endpoint{Path: "/v1/stats/usage", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetUsageStats},
		&mserve.Endpoint{Path: "/v1/stats/usage", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleClearUsageStats},
		&mserve.Endpoint{Path: "/v1/chat/reliability/preferences", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleGetReliabilityPreferences},
		&mserve.Endpoint{Path: "/v1/chat/reliability/preferences", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleSaveReliabilityPreferences},
		&mserve.Endpoint{Path: "/v1/chat/plugins/test-draft", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: chatSvc.HandleTestPluginDraft},
		&mserve.Endpoint{Path: tunnel.PeerForwardPath, Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Internal: true, Handler: hub.HandlePeerForward},
		&mserve.Endpoint{Path: "/v1/audit", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: auditStore.ListHandler(policy, keys)},
		&mserve.Endpoint{Path: "/v1/info/version", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: buildinfo.Handler},
		&mserve.Endpoint{Path: "/metrics", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: metrics.Handler},
	); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("register identity endpoints: %w", err)
	}
	if err := s.AddEndpoints(ctx, workEndpoints(workSvc)...); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("register work endpoints: %w", err)
	}
	go widgetSvc.runBackgroundJobs(ctx)
	go widgetSvc.runPlaybackCleanup(ctx)
	s.HealthCheck("/healthz", nil).HealthCheck("/readyz", func(ctx context.Context) error {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return db.PingContext(checkCtx)
	}).GenerateOpenAPIDocs()
	if cfg.WorkEnabled {
		workRunner.start()
	}

	return &Runtime{
		DB:          db,
		RBAC:        manager,
		Users:       store,
		SessionKeys: keys,
		Policy:      policy,
		Devices:     devices,
		Hub:         hub,
		Models:      modelSvc,
		MCP:         mcpSvc,
		Workspaces:  workspaceSvc,
		DataStore:   dataSvc,
		Files:       filesSvc,
		Shares:      shareSvc,
		ItemShares:  itemShareSvc,
		Apps:        appSvc,
		Scheduler:   schedSvc,
		Media:       mediaSvc,
		Presence:    presenceSvc,
		Chat:        chatSvc,
		Work:        workSvc,
		workRuntime: workRunner,
		Audit:       auditStore,
		Metrics:     metrics,
		Server:      s,
		Config:      cfg,
	}, nil
}

func Run(ctx context.Context, cfg Config) error {
	rt, err := Build(ctx, cfg)
	if err != nil {
		return err
	}
	defer rt.Close()
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("starting LMA API", "listen", cfg.Listen, "public_url", cfg.PublicURL.String())
	return rt.Server.Run(ctx)
}

func isNativeBearerPath(r *http.Request) bool {
	path := r.URL.Path
	if path == "/v1/auth/cli/token" || path == "/v1/auth/cli/token/rotate" || path == tunnel.PeerForwardPath {
		return true
	}
	// Local MCP gateway (lma mcp serve) invokes remote tools using a Bearer
	// token without a browser Origin header. Browser mutations still require Origin.
	if r.Method == http.MethodPost &&
		strings.HasPrefix(path, "/v1/mcp/servers/") &&
		strings.HasSuffix(path, "/call") &&
		strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") &&
		r.Header.Get("Origin") == "" {
		return true
	}
	// External app OAuth token endpoint and bearer-authenticated /v1/ext/* APIs
	// do not use browser cookies; browser requests with cross-site Origin are still blocked.
	if path == "/v1/oauth/token" && r.Header.Get("Origin") == "" {
		return true
	}
	if (path == "/v1/auth/device/authorize" || path == "/v1/auth/device/token") && r.Header.Get("Origin") == "" {
		return true
	}
	if strings.HasPrefix(path, "/v1/ext/") &&
		strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") &&
		r.Header.Get("Origin") == "" {
		return true
	}
	if r.Method == http.MethodPost &&
		strings.HasPrefix(path, "/v1/webhooks/github/") &&
		r.Header.Get("Origin") == "" {
		return true
	}
	return false
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") ||
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

type fileShareWorkspaceAdapter struct {
	store workspace.Store
}

func (a fileShareWorkspaceAdapter) GetWorkspaceNameForMember(ctx context.Context, workspaceID, userID string) (string, error) {
	list, err := a.store.ListWorkspacesForUser(ctx, userID)
	if err != nil {
		return "", err
	}
	for _, ws := range list {
		if ws.ID == workspaceID {
			return ws.Name, nil
		}
	}
	return "", errors.New("workspace not found")
}

type chatSkillAdapter struct {
	store plugins.SkillStore
}

func (a chatSkillAdapter) ListUserSkills(ctx context.Context, userID string) ([]chat.SkillSummary, error) {
	items, err := a.store.ListByUser(ctx, userID, true)
	if err != nil {
		return nil, err
	}
	out := make([]chat.SkillSummary, 0, len(items))
	for _, sk := range items {
		out = append(out, chat.SkillSummary{
			Slug:        sk.Slug,
			Name:        sk.Name,
			Description: sk.Description,
		})
	}
	return out, nil
}

func (a chatSkillAdapter) GetUserSkill(ctx context.Context, userID, slug string) (chat.SkillDetail, error) {
	sk, err := a.store.GetBySlug(ctx, userID, slug)
	if err != nil {
		return chat.SkillDetail{}, err
	}
	if !sk.Enabled {
		return chat.SkillDetail{}, plugins.ErrSkillNotFound
	}
	return chat.SkillDetail{
		Slug:         sk.Slug,
		Name:         sk.Name,
		Description:  sk.Description,
		Instructions: sk.Instructions,
	}, nil
}

type chatPluginStoreAdapter struct {
	store plugins.Store
}

func (a chatPluginStoreAdapter) SearchPlugins(ctx context.Context, query, kind, tag string, limit int) ([]chat.PluginStoreItem, error) {
	items, _, err := a.store.List(ctx, plugins.StoreListFilter{
		Query: query,
		Kind:  kind,
		Tag:   tag,
		Sort:  "popular",
		Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]chat.PluginStoreItem, 0, len(items))
	for _, it := range items {
		out = append(out, chat.PluginStoreItem{
			ID:             it.ID,
			Slug:           it.Slug,
			Name:           it.Name,
			Description:    it.Description,
			Kind:           it.Kind,
			Tags:           it.Tags,
			Capabilities:   it.Capabilities,
			YAMLManifest:   it.YAMLManifest,
			ManifestSHA256: it.ManifestSHA256,
			AuthorUsername: it.AuthorUsername,
			TrustTier:      it.TrustTier,
			InstallCount:   it.InstallCount,
		})
	}
	return out, nil
}

// isAllowedOrigin accepts either the configured browser UI origin (PublicURL)
// or a true same-origin request matching the API's own Host and scheme (e.g.
// HTML form POSTs on /v1/auth/cli/authorize when the API runs on a separate
// subdomain such as https://lma-api.example.com).
func isAllowedOrigin(origin, allowed, scheme string, r *http.Request) bool {
	if origin == "" {
		return false
	}
	if strings.EqualFold(origin, allowed) {
		return true
	}
	if r != nil && r.Host != "" && scheme != "" {
		if strings.EqualFold(origin, scheme+"://"+r.Host) {
			return true
		}
	}
	return false
}

// originGuard rejects cross-site browser mutations and cross-site WebSocket
// upgrades even when no Origin header is sent. Native clients must use bearer
// authentication on their separate API routes.
func originGuard(allowed string) func(http.Handler) http.Handler {
	allowedScheme := "https"
	if u, err := url.Parse(allowed); err == nil && u.Scheme != "" {
		allowedScheme = u.Scheme
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isWebSocketUpgrade(r) {
				// Connector WebSocket upgrades authenticate with a bearer device token;
				// browser WebSocket upgrades must present the exact allowed Origin.
				if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
					origin := r.Header.Get("Origin")
					if !isAllowedOrigin(origin, allowed, allowedScheme, r) {
						http.Error(w, "forbidden websocket origin", http.StatusForbidden)
						return
					}
				}
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && !isNativeBearerPath(r) {
				origin := r.Header.Get("Origin")
				if !isAllowedOrigin(origin, allowed, allowedScheme, r) {
					http.Error(w, "forbidden origin", http.StatusForbidden)
					return
				}
			}
			if origin := r.Header.Get("Origin"); origin != "" && !isAllowedOrigin(origin, allowed, allowedScheme, r) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
