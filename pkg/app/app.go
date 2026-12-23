package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/api"
	internalauth "github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
	"github.com/roundjob/roundjob/internal/store/pg"
	"github.com/roundjob/roundjob/internal/version"
	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/auth/local"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
)

// App wires storage, Redis, plugins, auth, scheduler, and the HTTP API into a single runnable unit.
type App struct {
	cfg          Config
	logger       *slog.Logger
	repo         store.Repository
	pgStore      *pg.Store
	ownsPG       bool
	rdb          *redis.Client
	ownsRedis    bool
	metrics      *metrics.Metrics
	plugins      *plugin.Registry
	executors    *plugin.ExecutorRegistry
	authProvider pkgauth.Provider
	sched        *scheduler.Scheduler
	apiSrv       *api.Server
	started      []plugin.Lifecycle
	closeOnce    sync.Once
}

// New constructs and initializes a RoundJob App, running migrations and starting plugins.
func New(ctx context.Context, opts ...Option) (*App, error) {
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	var cfg Config
	if o.cfg != nil {
		cfg = applyDefaults(*o.cfg)
	} else {
		cfg = LoadConfig()
	}

	hasDB := o.inMemoryStore || o.pgPool != nil
	hasRedis := o.redisClient != nil
	if err := cfg.validateWithDeps(hasDB, hasRedis); err != nil {
		return nil, err
	}

	logger := o.logger
	if logger == nil {
		logger = newLogger(cfg)
	}
	secret, devSecret := cfg.EffectiveSessionSecret()
	if devSecret {
		logger.Warn("ROUNDJOB_SESSION_SECRET is empty; replicas share the built-in development secret. Set a real secret before production.")
	}
	loc, err := cfg.Location()
	if err != nil {
		return nil, err
	}

	var (
		repo    store.Repository
		pgStore *pg.Store
		pgPool  *pgxpool.Pool
		ownsPG  bool
	)
	switch {
	case o.inMemoryStore:
		repo = mem.New()
	case o.pgPool != nil:
		pgStore = pg.NewFromPool(o.pgPool)
		pgPool = o.pgPool
		repo = pgStore
	default:
		pgStore, err = pg.Open(ctx, cfg.DatabaseURL)
		if err != nil {
			return nil, err
		}
		pgPool = pgStore.Pool()
		repo = pgStore
		ownsPG = true
	}

	cleanupOnErr := func() {
		if ownsPG && pgStore != nil {
			pgStore.Close()
		}
	}

	var (
		rdb       *redis.Client
		ownsRedis bool
	)
	if o.redisClient != nil {
		rdb = o.redisClient
	} else {
		rdb, err = openRedis(cfg)
		if err != nil {
			cleanupOnErr()
			return nil, err
		}
		ownsRedis = true
	}
	cleanupAll := func() {
		if ownsRedis && rdb != nil {
			_ = rdb.Close()
		}
		cleanupOnErr()
	}

	met := metrics.NewWithRegistry(o.metricsReg)
	reg := plugin.NewRegistry()
	if !o.disableRegisteredPlugins {
		for _, p := range plugin.InstantiateRegistered() {
			if err := reg.Add(p); err != nil {
				cleanupAll()
				return nil, err
			}
		}
	}
	for _, p := range o.plugins {
		if err := reg.Set(p); err != nil {
			cleanupAll()
			return nil, err
		}
	}

	if err := repo.Migrate(ctx); err != nil {
		cleanupAll()
		return nil, fmt.Errorf("migrate core: %w", err)
	}
	var pluginMigrations []store.PluginMigration
	for _, p := range reg.All() {
		mp, ok := p.(plugin.MigrationProvider)
		if !ok {
			continue
		}
		for _, m := range mp.Migrations() {
			pluginMigrations = append(pluginMigrations, store.PluginMigration{
				PluginID: p.ID(),
				Version:  m.Version,
				SQL:      m.SQL,
			})
		}
	}
	if err := repo.MigratePlugins(ctx, pluginMigrations); err != nil {
		cleanupAll()
		return nil, fmt.Errorf("migrate plugins: %w", err)
	}

	authProvider, err := resolveAuthProvider(o.authProvider, cfg.AuthProvider)
	if err != nil {
		cleanupAll()
		return nil, err
	}
	if authProvider.ID() == local.ProviderID {
		if err := internalauth.Bootstrap(ctx, repo, cfg.toInternal(), logger); err != nil {
			cleanupAll()
			return nil, fmt.Errorf("bootstrap admin: %w", err)
		}
	}
	sessions := pkgauth.NewSessionManager(secret, cfg.SessionTTL, cfg.PublicBaseURL)
	authRT := pkgauth.AuthRuntime{
		Users:         userStoreAdapter{repo: repo},
		Redis:         rdb,
		Sessions:      sessions,
		Logger:        logger.With("authProvider", authProvider.ID()),
		PublicBaseURL: cfg.PublicBaseURL,
		Env:           cfg.Env,
		Config:        cfg.PluginConfigs,
	}
	if err := authProvider.Init(ctx, authRT); err != nil {
		cleanupAll()
		return nil, fmt.Errorf("init auth provider %q: %w", authProvider.ID(), err)
	}

	state := redisstate.New(rdb, cfg.RegistryTTL)
	execRegistry := plugin.NewExecutorRegistry()
	sched := scheduler.New(scheduler.Options{
		Repo:       repo,
		Locks:      state,
		Cursors:    state,
		Executors:  execRegistry,
		Metrics:    met,
		Logger:     logger,
		Location:   loc,
		LockTTL:    cfg.TriggerLockTTL,
		InstanceID: cfg.InstanceID,
	})

	orderedPlugins, err := reg.Ordered()
	if err != nil {
		cleanupAll()
		return nil, err
	}

	reg.ProvideService(store.ServiceKeyRepo, repo)
	coreSvc := &coreServicesAdapter{
		repo:         repo,
		sched:        sched,
		metrics:      met,
		plugins:      reg,
		executors:    execRegistry,
		authProvider: authProvider,
		authorizer:   pkgauth.NewAuthorizer(),
		instanceID:   cfg.InstanceID,
	}

	for _, p := range orderedPlugins {
		ep, ok := p.(plugin.ExecutorProvider)
		if !ok {
			continue
		}
		if err := execRegistry.Register(p.ID(), ep); err != nil {
			cleanupAll()
			return nil, fmt.Errorf("register executor for plugin %q: %w", p.ID(), err)
		}
	}

	var started []plugin.Lifecycle
	cfgView := cfg.toConfigView()
	for _, p := range orderedPlugins {
		lc, ok := p.(plugin.Lifecycle)
		if !ok {
			continue
		}
		rt := (plugin.Runtime{
			InstanceID: cfg.InstanceID,
			Env:        cfg.Env,
			Location:   loc,
			Logger:     logger.With("plugin", p.ID()),
			DB:         pgPool,
			Redis:      rdb,
			Metrics:    met.Registry,
			Config:     cfgView,
			Services:   coreSvc,
		}).AttachRegistry(reg)
		if err := lc.Start(ctx, rt); err != nil {
			for i := len(started) - 1; i >= 0; i-- {
				_ = started[i].Stop(context.Background())
			}
			cleanupAll()
			return nil, fmt.Errorf("start plugin %q: %w", p.ID(), err)
		}
		started = append(started, lc)
	}

	srv := api.New(api.Dependencies{
		Config:       cfg.toInternal(),
		Logger:       logger,
		Repo:         repo,
		Redis:        rdb,
		Sched:        sched,
		Metrics:      met,
		AuthProvider: authProvider,
		Sessions:     sessions,
		Plugins:      reg,
		Executors:    execRegistry,
		WebFS:        o.webFS,
	})

	return &App{
		cfg:          cfg,
		logger:       logger,
		repo:         repo,
		pgStore:      pgStore,
		ownsPG:       ownsPG,
		rdb:          rdb,
		ownsRedis:    ownsRedis,
		metrics:      met,
		plugins:      reg,
		executors:    execRegistry,
		authProvider: authProvider,
		sched:        sched,
		apiSrv:       srv,
		started:      started,
	}, nil
}

// Handler returns the root HTTP handler (API, plugin routes, probes, metrics, UI).
func (a *App) Handler() http.Handler {
	return a.apiSrv.Handler()
}

// Plugins returns the App's plugin Registry.
func (a *App) Plugins() *plugin.Registry {
	return a.plugins
}

// Executors returns the App's ExecutorRegistry.
func (a *App) Executors() *plugin.ExecutorRegistry {
	return a.executors
}

// Run starts the HTTP server, scheduler tick loop, and timeout sweep loop until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	runCtx, cancelLoops := context.WithCancel(ctx)
	defer cancelLoops()

	httpSrv := &http.Server{
		Addr:              a.cfg.HTTPAddr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	var loopsWG sync.WaitGroup
	loopsWG.Add(2)
	go func() {
		defer loopsWG.Done()
		a.sched.Run(runCtx)
	}()
	go func() {
		defer loopsWG.Done()
		a.sched.SweepLoop(runCtx)
	}()

	errCh := make(chan error, 1)
	go func() {
		a.logger.Info("listening",
			"addr", a.cfg.HTTPAddr,
			"version", version.Version,
			"env", a.cfg.Env,
			"xxlPrefix", a.cfg.XXLPrefix,
			"triggerPath", a.cfg.TriggerPath,
			"authProvider", a.authProvider.ID(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errCh:
	}

	cancelLoops()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		a.logger.Error("shutdown", "err", err)
	}
	loopsWG.Wait()
	if err := a.Close(shutdownCtx); err != nil {
		a.logger.Error("close", "err", err)
	}
	a.logger.Info("stopped")
	return serveErr
}

// Close stops started plugins in reverse order and releases owned connections.
func (a *App) Close(ctx context.Context) error {
	var firstErr error
	a.closeOnce.Do(func() {
		for i := len(a.started) - 1; i >= 0; i-- {
			if err := a.started[i].Stop(ctx); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if a.ownsRedis && a.rdb != nil {
			if err := a.rdb.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if a.ownsPG && a.pgStore != nil {
			a.pgStore.Close()
		}
	})
	return firstErr
}

// RunHealthcheckCLI executes the container readiness probe against ROUNDJOB_HTTP_ADDR/healthz.
func RunHealthcheckCLI() int {
	addr := os.Getenv("ROUNDJOB_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	host := addr
	if strings.HasPrefix(host, ":") {
		host = "127.0.0.1" + host
	}
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + host + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, resp.Status)
		return 1
	}
	return 0
}

func resolveAuthProvider(explicit pkgauth.Provider, configuredID string) (pkgauth.Provider, error) {
	if explicit != nil {
		return explicit, nil
	}
	id := strings.TrimSpace(configuredID)
	if id == "" {
		id = local.ProviderID
	}
	if factory, ok := pkgauth.LookupProviderFactory(id); ok {
		return factory(), nil
	}
	if id == local.ProviderID {
		return local.New(), nil
	}
	return nil, fmt.Errorf("auth provider %q is not registered", id)
}

func newLogger(cfg Config) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})).With(
		"service", "roundjob",
		"instance", cfg.InstanceID,
	)
}

func openRedis(cfg Config) (*redis.Client, error) {
	if strings.Contains(cfg.RedisAddr, "://") {
		opt, err := redis.ParseURL(cfg.RedisAddr)
		if err != nil {
			return nil, err
		}
		if cfg.RedisPassword != "" {
			opt.Password = cfg.RedisPassword
		}
		return redis.NewClient(opt), nil
	}
	return redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	}), nil
}

type userStoreAdapter struct {
	repo store.Repository
}

func (u userStoreAdapter) CountUsers(ctx context.Context) (int, error) {
	return u.repo.CountUsers(ctx)
}

func (u userStoreAdapter) CreateUser(ctx context.Context, username, passwordHash, role string) error {
	return u.repo.CreateUser(ctx, username, passwordHash, role)
}

func (u userStoreAdapter) GetUser(ctx context.Context, username string) (pkgauth.UserRecord, error) {
	rec, err := u.repo.GetUser(ctx, username)
	if err != nil {
		return pkgauth.UserRecord{}, err
	}
	return toUserRecord(rec), nil
}

func (u userStoreAdapter) UpsertExternalUser(ctx context.Context, in pkgauth.ExternalUserInput) (pkgauth.UserRecord, error) {
	rec, err := u.repo.UpsertExternalUser(ctx, in.Provider, in.ExternalSubject, in.Username, in.DisplayName, in.DefaultRole)
	if err != nil {
		return pkgauth.UserRecord{}, err
	}
	return toUserRecord(rec), nil
}

func (u userStoreAdapter) HasPermission(ctx context.Context, role, permission string) (bool, error) {
	return u.repo.HasPermission(ctx, role, permission)
}

func toUserRecord(u store.User) pkgauth.UserRecord {
	return pkgauth.UserRecord{
		ID:              u.ID,
		Username:        u.Username,
		PasswordHash:    u.PasswordHash,
		Role:            u.Role,
		Provider:        u.Provider,
		ExternalSubject: u.ExternalSubject,
		DisplayName:     u.DisplayName,
		IsActive:        u.IsActive,
		CreatedAt:       u.CreatedAt,
		UpdatedAt:       u.UpdatedAt,
	}
}

type coreServicesAdapter struct {
	repo         store.Repository
	sched        *scheduler.Scheduler
	metrics      *metrics.Metrics
	plugins      *plugin.Registry
	executors    *plugin.ExecutorRegistry
	authProvider pkgauth.Provider
	authorizer   *pkgauth.Authorizer
	instanceID   string
}

func (c *coreServicesAdapter) ReportExecutionResult(ctx context.Context, res plugin.ExecutionResult) error {
	return c.sched.ReportExecutionResult(ctx, res)
}

func (c *coreServicesAdapter) SetRegistryInstanceCount(count int) {
	if c.metrics != nil {
		c.metrics.RegistryInstances.Set(float64(count))
	}
}

func (c *coreServicesAdapter) GetApp(ctx context.Context, appName string) (plugin.AppSnapshot, error) {
	a, err := c.repo.GetApp(ctx, appName)
	if err != nil {
		return plugin.AppSnapshot{}, err
	}
	return plugin.AppSnapshot{
		ID:           a.ID,
		AppName:      a.AppName,
		Title:        a.Title,
		ExecutorType: store.EffectiveExecutorType(a.ExecutorType),
		AddressType:  a.AddressType,
		AddressList:  a.AddressList,
		SortOrder:    a.SortOrder,
	}, nil
}

func (c *coreServicesAdapter) GetJob(ctx context.Context, id int64) (plugin.JobSnapshot, error) {
	j, err := c.repo.GetJob(ctx, id)
	if err != nil {
		return plugin.JobSnapshot{}, err
	}
	return plugin.JobSnapshot{
		ID:              j.ID,
		AppName:         j.AppName,
		ExecutorType:    store.EffectiveExecutorType(j.ExecutorType),
		JobDesc:         j.JobDesc,
		Cron:            j.Cron,
		RouteStrategy:   j.RouteStrategy,
		BlockStrategy:   j.BlockStrategy,
		ExecutorHandler: j.ExecutorHandler,
		ExecutorParam:   j.ExecutorParam,
		ExecutorTimeout: j.ExecutorTimeout,
		FailRetryCount:  j.FailRetryCount,
		GlueType:        j.GlueType,
		MisfireStrategy: j.MisfireStrategy,
		PolicyJSON:      j.PolicyJSON,
		Enabled:         j.Enabled,
		UpdatedAt:       j.UpdatedAt,
	}, nil
}

func (c *coreServicesAdapter) ListActiveLogs(ctx context.Context, executorType string) ([]plugin.ActiveLogSnapshot, error) {
	rows, err := c.repo.ListActiveLogsByExecutorType(ctx, executorType)
	if err != nil {
		return nil, err
	}
	out := make([]plugin.ActiveLogSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, plugin.ActiveLogSnapshot{
			LogID:           r.ID,
			JobID:           r.JobID,
			AppName:         r.AppName,
			ExecutorType:    store.EffectiveExecutorType(r.ExecutorType),
			ExecutorAddress: r.ExecutorAddress,
			TriggerTime:     r.TriggerTime,
		})
	}
	return out, nil
}

func (c *coreServicesAdapter) TriggerJob(ctx context.Context, p *pkgauth.Principal, jobID int64, paramOverride *string) (plugin.TriggerResult, error) {
	j, err := c.repo.GetJob(ctx, jobID)
	if err != nil {
		return plugin.TriggerResult{}, err
	}
	pid := store.EffectiveExecutorType(j.ExecutorType)
	if c.executors != nil {
		pid = c.executors.PluginIDForType(pid)
	}
	var bounds *pkgauth.ParamBounds
	actor := "plugin"
	if p != nil {
		actor = p.CanonicalSubject()
		var ok bool
		ok, bounds, err = c.Authorize(ctx, p, pkgauth.ResourceScope{
			PluginID: pid, AppName: j.AppName, Handler: j.ExecutorHandler, JobID: j.ID,
		}, "job:trigger")
		if err != nil {
			return plugin.TriggerResult{}, err
		}
		if !ok {
			_ = c.AppendAudit(ctx, plugin.AuditEntry{
				ActorSubject: actor, ActorRole: p.Role, Action: "job.trigger",
				ResourceType: "job", ResourceID: strconv.FormatInt(j.ID, 10),
				PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
			})
			return plugin.TriggerResult{}, fmt.Errorf("forbidden")
		}
	}

	schemaBytes, valOpts := c.jobValidationInputs(ctx, j)
	effParam, _, err := schema.ValidateParams(schemaBytes, valOpts, j.ExecutorParam, paramOverride, bounds)
	if err != nil {
		return plugin.TriggerResult{}, err
	}
	res, err := c.sched.TriggerWithActor(ctx, jobID, &effParam, actor)
	if err != nil {
		return plugin.TriggerResult{}, err
	}
	return plugin.TriggerResult{
		Skipped:     res.Skipped,
		Reason:      res.Reason,
		LogID:       res.Log.ID,
		TriggerCode: res.Log.TriggerCode,
		TriggerMsg:  res.Log.TriggerMsg,
		Target:      res.Log.ExecutorAddress,
	}, nil
}

func (c *coreServicesAdapter) Authorize(ctx context.Context, p *pkgauth.Principal, scope pkgauth.ResourceScope, action string) (bool, *pkgauth.ParamBounds, error) {
	if p == nil {
		return false, nil, nil
	}
	isActive := true
	role := p.Role
	if u, err := c.repo.GetUserByIdentity(ctx, p.Provider, p.Subject); err == nil {
		isActive = u.IsActive
		role = u.Role
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, nil, err
	} else if sp, ok := c.authProvider.(pkgauth.StatelessPrincipalProvider); !ok || !sp.AllowStatelessPrincipals() {
		return false, nil, nil
	}
	eff := *p
	eff.Role = role

	baseAllowed, err := c.repo.HasPermission(ctx, role, action)
	if err != nil {
		return false, nil, err
	}
	rows, err := c.repo.ListActiveGrantsForPrincipal(ctx, eff.Provider, eff.Subject, time.Now().UTC())
	if err != nil {
		return false, nil, err
	}
	grants := make([]pkgauth.Grant, 0, len(rows))
	for _, g := range rows {
		var acts []string
		if len(g.Actions) > 0 {
			_ = json.Unmarshal(g.Actions, &acts)
		}
		pb, _ := pkgauth.ParseParamBounds(g.ParamBoundsJSON)
		grants = append(grants, pkgauth.Grant{
			ID: g.ID, Provider: g.Provider, Subject: g.Subject,
			PluginID: g.PluginID, AppPattern: g.AppPattern, JobPattern: g.JobPattern,
			Actions: acts, ParamBounds: pb, Enabled: g.Enabled, ExpiresAt: g.ExpiresAt,
		})
	}
	ok, bounds := c.authorizer.Can(&eff, isActive, baseAllowed, grants, scope, action, time.Now().UTC())
	return ok, bounds, nil
}

func (c *coreServicesAdapter) AppendAudit(ctx context.Context, entry plugin.AuditEntry) error {
	_, err := c.repo.InsertAuditLog(ctx, store.AuditLog{
		OccurredAt:   time.Now().UTC(),
		ActorSubject: entry.ActorSubject,
		ActorRole:    entry.ActorRole,
		Action:       entry.Action,
		ResourceType: entry.ResourceType,
		ResourceID:   entry.ResourceID,
		PluginID:     entry.PluginID,
		AppName:      entry.AppName,
		Outcome:      entry.Outcome,
		BeforeJSON:   entry.BeforeJSON,
		AfterJSON:    entry.AfterJSON,
		Detail:       entry.Detail,
		ClientIP:     entry.ClientIP,
		RequestID:    entry.RequestID,
		InstanceID:   c.instanceID,
	})
	return err
}

func (c *coreServicesAdapter) jobValidationInputs(ctx context.Context, j store.Job) ([]byte, schema.ValidationOptions) {
	opts := schema.ValidationOptions{SupportsParams: true, SupportsDryRun: true}
	et := store.EffectiveExecutorType(j.ExecutorType)
	var catalogSchema *schema.ParamSchema
	if c.plugins != nil {
		for _, p := range c.plugins.All() {
			cp, ok := p.(plugin.TaskCatalogProvider)
			if !ok {
				continue
			}
			items, err := cp.TaskCatalog(ctx)
			if err != nil {
				continue
			}
			for _, it := range items {
				if store.EffectiveExecutorType(it.ExecutorType) == et && it.Handler == j.ExecutorHandler {
					opts = schema.ValidationOptions{
						SupportsParams:    it.Capabilities.SupportsParams,
						SupportsDryRun:    it.Capabilities.SupportsDryRun,
						ScopeParamKey:     it.Capabilities.ScopeParamKey,
						ScopeParamAliases: it.Capabilities.ScopeParamAliases,
						ScopeSingleValue:  it.Capabilities.ScopeSingleValue,
					}
					catalogSchema = it.ParamsSchema
					break
				}
			}
		}
	}
	rawSchema := bytes.TrimSpace(j.ParamsSchema)
	if len(rawSchema) > 2 && !bytes.Equal(rawSchema, []byte("null")) {
		return rawSchema, opts
	}
	if catalogSchema != nil {
		if b, err := json.Marshal(catalogSchema); err == nil {
			return b, opts
		}
	}
	return nil, opts
}
