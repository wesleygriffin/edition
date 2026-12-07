// Package app wires Edition's feeds, clustering, ranking, service, and HTTP
// layers into one runnable application.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/obra/edition/internal/api"
	"github.com/obra/edition/internal/clustering"
	"github.com/obra/edition/internal/config"
	"github.com/obra/edition/internal/db"
	"github.com/obra/edition/internal/feeds"
	"github.com/obra/edition/internal/jobs"
	"github.com/obra/edition/internal/model"
	"github.com/obra/edition/internal/openai"
	"github.com/obra/edition/internal/ranking"
	"github.com/obra/edition/internal/service"
	"github.com/obra/edition/web"
)

const (
	// queueWorkers is how many background job workers RunServer starts.
	queueWorkers = 4
	// topicDiscoveryInterval is how often the server rediscovers topics.
	topicDiscoveryInterval = 24 * time.Hour
	// editionSchedulerInterval is how often the server checks for fresh
	// edition material.
	editionSchedulerInterval = 6 * time.Hour
	// editionDedupeWindow buckets scheduled edition generation jobs.
	editionDedupeWindow = 6 * time.Hour
	// embedBackfillBatchSize is how many archive articles one backfill pass
	// embeds.
	embedBackfillBatchSize = 64
	// embedBackfillJobYield is how long backfill waits while live pipeline
	// jobs are pending or running.
	embedBackfillJobYield = 5 * time.Second
	// embedBackfillBatchPause spaces archive batches so live embedding keeps
	// priority on OpenAI.
	embedBackfillBatchPause = 500 * time.Millisecond
	// embedBackfillIdleInterval is how long backfill sleeps once every article
	// has an embedding.
	embedBackfillIdleInterval = 30 * time.Minute
	// embedBackfillInitialBackoff is the first retry delay after an error.
	embedBackfillInitialBackoff = 5 * time.Second
	// embedBackfillMaxBackoff caps error retry delays.
	embedBackfillMaxBackoff = 5 * time.Minute
	// initialTopicDiscoveryArticles is the minimum number of embedded articles
	// before startup topic discovery runs.
	initialTopicDiscoveryArticles = 20
	// defaultTopicLookbackDays matches the pipeline's default discovery window.
	defaultTopicLookbackDays = 30
	// shutdownTimeout bounds graceful HTTP shutdown.
	shutdownTimeout = 10 * time.Second
	// feedHTTPTimeout bounds each outbound feed or article request.
	feedHTTPTimeout = 30 * time.Second
)

// App holds every wired subsystem of an Edition server.
type App struct {
	Cfg              config.Config
	DB               *db.DB
	Queue            *jobs.Queue
	Poller           *feeds.Poller
	Hydrator         *feeds.Hydrator
	Discoverer       *feeds.Discoverer
	OPML             *feeds.OPMLService
	OpenAI           *openai.Client
	Embedder         *clustering.ArticleEmbedder
	Clusterer        *clustering.StoryClusterer
	Overviewer       *clustering.OverviewGenerator
	Topics           *clustering.TopicManager
	EditionGenerator *clustering.EditionGenerator
	Ranker           *ranking.Ranker
	Stream           *service.StreamService
	Mutations        *service.MutationService
	Feeds            *service.FeedService
	TopicService     *service.TopicService
	Editions         *service.EditionService
	Coverage         *service.CoverageService
	PromptService    *service.PromptService
	Auth             *api.AuthManager
	AuthService      *service.AuthService
	Passkeys         *service.PasskeyService
	DeviceAuth       *service.DeviceAuthService
	Handler          http.Handler

	ownsDB  bool
	aiReady bool
}

// options collects the overrides New accepts.
type options struct {
	db         *db.DB
	httpClient *http.Client
	embedder   model.Embedder
	decider    model.Decider
	llm        model.TextGenerator
	baseURL    string
}

// Option overrides one dependency of New, primarily for tests.
type Option func(*options)

// WithDB makes the app use d instead of opening one from the configuration.
// The caller keeps ownership of the database.
func WithDB(d *db.DB) Option {
	return func(o *options) { o.db = d }
}

// WithHTTPClient makes the app use client for feed fetching and OpenAI.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) { o.httpClient = client }
}

// WithOpenAIClients replaces the OpenAI-backed AI clients. Any nil
// client falls back to the OpenAI client.
func WithOpenAIClients(embedder model.Embedder, decider model.Decider, llm model.TextGenerator) Option {
	return func(o *options) {
		o.embedder = embedder
		o.decider = decider
		o.llm = llm
	}
}

// WithOpenAIBaseURL overrides the configured OpenAI base URL.
func WithOpenAIBaseURL(baseURL string) Option {
	return func(o *options) { o.baseURL = baseURL }
}

// New opens the database unless one is supplied, applies migrations, wires
// every subsystem, and registers the background job handlers.
func New(ctx context.Context, cfg config.Config, opts ...Option) (*App, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	d := o.db
	ownsDB := false
	if d == nil {
		var err error
		d, err = db.Open(ctx, cfg.DatabasePath)
		if err != nil {
			return nil, fmt.Errorf("app: open database: %w", err)
		}
		ownsDB = true
	}
	if err := db.Migrate(ctx, d); err != nil {
		if ownsDB {
			d.Close()
		}
		return nil, fmt.Errorf("app: migrate database: %w", err)
	}

	httpClient := o.httpClient
	if httpClient == nil {
		httpClient = feeds.NewSafeHTTPClient(feedHTTPTimeout, cfg.AllowPrivateFeeds)
	}

	baseURL := o.baseURL
	if baseURL == "" {
		baseURL = cfg.OpenAIBaseURL
	}
	openaiClient := openai.NewClient(baseURL, cfg.OpenAIAPIKey, o.httpClient)

	embedder := o.embedder
	if embedder == nil {
		embedder = openaiClient
	}
	decider := o.decider
	if decider == nil {
		decider = openaiClient
	}
	llm := o.llm
	if llm == nil {
		llm = openaiClient
	}

	queue := jobs.NewQueue(d)
	poller := feeds.NewPoller(d, httpClient, queue, cfg.PollerWorkers)
	hydrator := feeds.NewHydrator(d, httpClient)
	discoverer := feeds.NewDiscoverer(httpClient)
	opml := feeds.NewOPMLService(d)
	promptService := service.NewPromptService(d)

	articleEmbedder := clustering.NewArticleEmbedder(d, embedder, queue, cfg.EmbedModel)
	clusterer := clustering.NewStoryClusterer(d, decider, queue, clustering.StoryConfig{
		EmbedModel:      cfg.EmbedModel,
		DeciderModel:    cfg.DeciderModel,
		SimThreshold:    cfg.StorySimThreshold,
		DecideThreshold: cfg.StoryDecideThreshold,
	})
	sanitizeHTML := func(raw string) string {
		clean, _ := feeds.SanitizeHTML(raw)
		return clean
	}
	overviewer := clustering.NewOverviewGenerator(d, llm, cfg.LLMModel, sanitizeHTML).
		WithPromptResolver(promptService)
	editionGenerator := clustering.NewEditionGenerator(d, llm, cfg.LLMModel, cfg.Timezone, sanitizeHTML).
		WithPromptResolver(promptService)
	topics := clustering.NewTopicManager(d, decider, llm, clustering.TopicConfig{
		EmbedModel:      cfg.EmbedModel,
		DeciderModel:    cfg.DeciderModel,
		LLMModel:        cfg.LLMModel,
		DecideThreshold: cfg.TopicDecideThreshold,
	}).WithEmbedder(embedder).WithPromptResolver(promptService)
	ranker := ranking.NewRanker(d, cfg.EmbedModel, cfg.DimThreshold)

	aiReady := cfg.OpenAIAPIKey != "" || (o.embedder != nil && o.decider != nil && o.llm != nil)
	// Coverage only talks to the embedding and decider models when AI is
	// configured; otherwise interactive lookups fall back to stored vectors.
	var coverageEmbedder model.Embedder
	var coverageDecider model.Decider
	if aiReady {
		coverageEmbedder = embedder
		coverageDecider = decider
	}
	editionService := service.NewEditionService(d, queue, aiReady)
	coverageService := service.NewCoverageService(d, coverageEmbedder, coverageDecider,
		cfg.EmbedModel, cfg.DeciderModel)
	stream := service.NewStreamService(d).WithEditions(editionService)
	mutations := service.NewMutationService(d, ranker)
	feedService := service.NewFeedService(d, discoverer, poller, opml).
		WithEmbedModel(cfg.EmbedModel)
	topicService := service.NewTopicService(d, queue)
	if aiReady {
		topicService = topicService.WithPreviewer(topics)
	}
	tokenService := service.NewTokenService(d)
	savedService := service.NewSavedService(d, httpClient, queue, stream, aiReady)

	authService := service.NewAuthService(d)
	sessionSecret := cfg.SessionSecret
	var err error
	if sessionSecret == "" {
		sessionSecret, err = authService.EnsureSessionSecret(ctx)
		if err != nil {
			if ownsDB {
				d.Close()
			}
			return nil, fmt.Errorf("app: resolve session secret: %w", err)
		}
	}
	passkeyService := service.NewPasskeyService(d, authService, cfg.PublicURL, cfg.RPID, cfg.RPOrigins)
	deviceAuthService := service.NewDeviceAuthService(d, tokenService, cfg.PublicURL)
	loginLimiter := api.NewRateLimiter(10, 5*time.Minute)
	passkeyBeginLimiter := api.NewRateLimiter(20, 5*time.Minute)
	deviceStartLimiter := api.NewRateLimiter(10, 5*time.Minute)
	deviceTokenLimiter := api.NewRateLimiter(60, 5*time.Minute)
	deviceApproveLimiter := api.NewRateLimiter(15, 5*time.Minute)

	auth, err := api.NewAuthManager(cfg.Password, cfg.PasswordHash, sessionSecret)
	if err != nil {
		if ownsDB {
			d.Close()
		}
		return nil, fmt.Errorf("app: configure auth: %w", err)
	}
	auth = auth.WithAPIToken(cfg.APIToken).
		WithTokenVerifier(tokenService).
		WithAuthStore(authStoreAdapter{auth: authService}).
		WithAuthDisabled(cfg.AuthDisabled).
		WithLoginRateLimiter(loginLimiter).
		WithSecureCookies(strings.HasPrefix(strings.ToLower(cfg.PublicURL), "https://")).
		WithPasskeysEnabled(func(r *http.Request) bool {
			return passkeyService.PasskeysEnabledForOrigin(api.RequestOrigin(r))
		})

	spaFS, err := web.DistFS()
	if err != nil {
		if ownsDB {
			d.Close()
		}
		return nil, fmt.Errorf("app: load web assets: %w", err)
	}

	handler := api.NewRouter(api.RouterDeps{
		Auth:                 auth,
		AuthService:          authService,
		Passkeys:             passkeyService,
		DeviceAuth:           deviceAuthService,
		LoginLimiter:         loginLimiter,
		PasskeyBeginLimiter:  passkeyBeginLimiter,
		DeviceStartLimiter:   deviceStartLimiter,
		DeviceTokenLimiter:   deviceTokenLimiter,
		DeviceApproveLimiter: deviceApproveLimiter,
		Stream:               stream,
		Mutations:            mutations,
		Feeds:                feedService,
		Topics:               topicService,
		Editions:             editionService,
		Coverage:             coverageService,
		Prompts:              promptService,
		Saved:                savedService,
		Tokens:               tokenService,
		SPAFS:                spaFS,
	})

	application := &App{
		Cfg:              cfg,
		DB:               d,
		Queue:            queue,
		Poller:           poller,
		Hydrator:         hydrator,
		Discoverer:       discoverer,
		OPML:             opml,
		OpenAI:           openaiClient,
		Embedder:         articleEmbedder,
		Clusterer:        clusterer,
		Overviewer:       overviewer,
		Topics:           topics,
		EditionGenerator: editionGenerator,
		Ranker:           ranker,
		Stream:           stream,
		Mutations:        mutations,
		Feeds:            feedService,
		TopicService:     topicService,
		Editions:         editionService,
		Coverage:         coverageService,
		PromptService:    promptService,
		Auth:             auth,
		AuthService:      authService,
		Passkeys:         passkeyService,
		DeviceAuth:       deviceAuthService,
		Handler:          handler,
		ownsDB:           ownsDB,
		aiReady:          aiReady,
	}
	application.registerHandlers()

	if !auth.Enabled() {
		slog.Info("authentication disabled: set EDITION_PASSWORD or EDITION_PASSWORD_HASH to require login")
	} else if required, err := auth.SetupRequired(ctx); err == nil && required {
		slog.Info("authentication onboarding pending: complete first-run setup in the web UI")
	} else {
		slog.Info("authentication enabled")
	}
	return application, nil
}

// authStoreAdapter adapts the SQLite-backed AuthService to the API's AuthStore.
type authStoreAdapter struct {
	auth *service.AuthService
}

// UserCount reports how many owner accounts exist.
func (a authStoreAdapter) UserCount(ctx context.Context) (int, error) {
	return a.auth.UserCount(ctx)
}

// PasskeyCount reports how many passkeys are enrolled across all users.
func (a authStoreAdapter) PasskeyCount(ctx context.Context) (int, error) {
	return a.auth.PasskeyCount(ctx)
}

// GetUserByID loads one user for session status; a missing user is not an
// error so a stale cookie just reports unauthenticated.
func (a authStoreAdapter) GetUserByID(ctx context.Context, id int64) (*api.AuthUser, error) {
	user, err := a.auth.GetUserByID(ctx, id)
	if errors.Is(err, service.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toAPIAuthUser(user), nil
}

// AuthenticatePassword verifies a username/password pair.
func (a authStoreAdapter) AuthenticatePassword(ctx context.Context, username, password string) (*api.AuthUser, error) {
	user, err := a.auth.AuthenticatePassword(ctx, username, password)
	if err != nil {
		return nil, err
	}
	return toAPIAuthUser(user), nil
}

func toAPIAuthUser(user *model.User) *api.AuthUser {
	if user == nil {
		return nil
	}
	return &api.AuthUser{
		ID:             user.ID,
		Username:       user.Username,
		SessionVersion: user.SessionVersion,
		PasskeyCount:   user.PasskeyCount,
	}
}

// articlePayload is the job payload shared by article-scoped handlers.
type articlePayload struct {
	ArticleID int64 `json:"article_id"`
}

// clusterPayload is the job payload for cluster-scoped handlers.
type clusterPayload struct {
	ClusterID int64 `json:"cluster_id"`
}

// topicDiscoverPayload is the job payload for topic discovery.
type topicDiscoverPayload struct {
	LookbackDays int `json:"lookback_days"`
}

// topicBackfillPayload is the job payload for custom topic backfill.
type topicBackfillPayload struct {
	TopicID      int64 `json:"topic_id"`
	LookbackDays int   `json:"lookback_days"`
}

// A rule may have been added after the poller queued this article.
func (a *App) visibleArticleJob(run func(context.Context, articlePayload) error) func(context.Context, []byte) error {
	return func(ctx context.Context, payload []byte) error {
		var p articlePayload
		if err := decodeJobPayload(payload, &p); err != nil {
			return err
		}
		var ignored bool
		if err := a.DB.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM ignored_articles WHERE id=?)", p.ArticleID).Scan(&ignored); err != nil {
			return err
		}
		if ignored {
			return nil
		}
		return run(ctx, p)
	}
}

// registerHandlers installs every background pipeline handler on the queue.
func (a *App) registerHandlers() {
	a.Queue.Register(jobs.KindHydrate, a.visibleArticleJob(func(ctx context.Context, p articlePayload) error {
		if err := a.Hydrator.HydrateArticle(ctx, p.ArticleID); err != nil {
			return fmt.Errorf("hydrate article %d: %w", p.ArticleID, err)
		}
		if !a.aiReady {
			return nil
		}
		// Use an empty dedupe key so re-hydrating a previously embedded article
		// still enqueues a fresh embedding pass over the new extracted text.
		if err := a.Queue.Enqueue(ctx, jobs.KindEmbed, "", p); err != nil {
			return fmt.Errorf("enqueue embed for article %d: %w", p.ArticleID, err)
		}
		return nil
	}))

	a.registerAIHandler(jobs.KindEmbed, a.visibleArticleJob(func(ctx context.Context, p articlePayload) error {
		if err := a.Embedder.EmbedArticle(ctx, p.ArticleID); err != nil {
			return fmt.Errorf("embed article %d: %w", p.ArticleID, err)
		}
		return nil
	}))

	a.registerAIHandler(jobs.KindStoryCluster, a.visibleArticleJob(func(ctx context.Context, p articlePayload) error {
		if _, err := a.Clusterer.ClusterArticle(ctx, p.ArticleID); err != nil {
			return fmt.Errorf("cluster article %d: %w", p.ArticleID, err)
		}
		if err := a.Queue.Enqueue(ctx, jobs.KindRankRefresh, rankRefreshDedupeKey(time.Now()), struct{}{}); err != nil {
			return fmt.Errorf("enqueue rank refresh after article %d: %w", p.ArticleID, err)
		}
		return nil
	}))

	a.registerAIHandler(jobs.KindClusterOverview, func(ctx context.Context, payload []byte) error {
		var p clusterPayload
		if err := decodeJobPayload(payload, &p); err != nil {
			return err
		}
		var ignored bool
		if err := a.DB.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM hidden_clusters WHERE id=?)", p.ClusterID).Scan(&ignored); err != nil {
			return err
		}
		if ignored {
			return nil
		}
		if err := a.Overviewer.GenerateOverview(ctx, p.ClusterID); err != nil {
			return fmt.Errorf("generate overview for cluster %d: %w", p.ClusterID, err)
		}
		return nil
	})

	a.registerAIHandler(jobs.KindTopicAssign, a.visibleArticleJob(func(ctx context.Context, p articlePayload) error {
		if err := a.Topics.AssignArticleTopics(ctx, p.ArticleID); err != nil {
			return fmt.Errorf("assign topics to article %d: %w", p.ArticleID, err)
		}
		if err := a.Queue.Enqueue(ctx, jobs.KindRankRefresh, rankRefreshDedupeKey(time.Now()), struct{}{}); err != nil {
			return fmt.Errorf("enqueue rank refresh after article %d: %w", p.ArticleID, err)
		}
		return nil
	}))

	a.registerAIHandler(jobs.KindTopicDiscover, func(ctx context.Context, payload []byte) error {
		var p topicDiscoverPayload
		if err := decodeJobPayload(payload, &p); err != nil {
			return err
		}
		lookbackDays := p.LookbackDays
		if lookbackDays <= 0 {
			lookbackDays = defaultTopicLookbackDays
		}
		if err := a.Topics.DiscoverTopics(ctx, lookbackDays); err != nil {
			return fmt.Errorf("discover topics: %w", err)
		}
		if err := a.Queue.Enqueue(ctx, jobs.KindRankRefresh, rankRefreshDedupeKey(time.Now()), struct{}{}); err != nil {
			return fmt.Errorf("enqueue rank refresh after topic discovery: %w", err)
		}
		return nil
	})

	a.registerAIHandler(jobs.KindTopicBackfill, func(ctx context.Context, payload []byte) error {
		var p topicBackfillPayload
		if err := decodeJobPayload(payload, &p); err != nil {
			return err
		}
		if p.TopicID <= 0 {
			return fmt.Errorf("topic backfill: missing topic_id")
		}
		if _, err := a.Topics.BackfillTopic(ctx, p.TopicID, p.LookbackDays); err != nil {
			return fmt.Errorf("backfill topic %d: %w", p.TopicID, err)
		}
		if err := a.Queue.Enqueue(ctx, jobs.KindRankRefresh, rankRefreshDedupeKey(time.Now()), struct{}{}); err != nil {
			return fmt.Errorf("enqueue rank refresh after topic %d backfill: %w", p.TopicID, err)
		}
		return nil
	})

	a.Queue.Register(jobs.KindRankRefresh, func(ctx context.Context, _ []byte) error {
		if err := a.Ranker.RecomputeRecent(ctx); err != nil {
			return fmt.Errorf("recompute ranking: %w", err)
		}
		return nil
	})

	a.registerAIHandler(jobs.KindEditionGenerate, func(ctx context.Context, _ []byte) error {
		edition, err := a.EditionGenerator.GenerateEdition(ctx, time.Now().UTC())
		if err != nil {
			if editionEmptyContent(err) {
				slog.Info("edition generation skipped: no fresh stories", "reason", err)
				return nil
			}
			return fmt.Errorf("generate edition: %w", err)
		}
		slog.Info("edition generated", "edition_id", edition.ID, "title", edition.Title)
		return nil
	})
}

// editionEmptyContent reports whether the generator found nothing to publish.
func editionEmptyContent(err error) bool {
	return errors.Is(err, clustering.ErrEditionEmpty)
}

// registerAIHandler installs an AI-backed handler that no-ops when the app has
// no OpenAI credentials. Jobs left over from an import or from a server
// that previously had a key then finish cleanly instead of dead-lettering.
func (a *App) registerAIHandler(kind string, fn func(ctx context.Context, payload []byte) error) {
	a.Queue.Register(kind, func(ctx context.Context, payload []byte) error {
		if !a.aiReady {
			return nil
		}
		return fn(ctx, payload)
	})
}

// rankRefreshDedupeKey buckets background rank_refresh jobs into 30-second
// windows so bursty clustering/topic batches do not queue hundreds of duplicate
// full-window recomputations.
func rankRefreshDedupeKey(now time.Time) string {
	return fmt.Sprintf("rank_refresh:%d", now.UTC().Unix()/30)
}

// decodeJobPayload decodes one JSON job payload into dst.
func decodeJobPayload(payload []byte, dst any) error {
	if err := json.Unmarshal(payload, dst); err != nil {
		return fmt.Errorf("decode job payload: %w", err)
	}
	return nil
}

// RunServer starts the feed poller, job workers, and, when AI is configured,
// periodic topic discovery, the edition scheduler, and the low-priority
// embedding backfill, plus the HTTP server. It returns when ctx is canceled or
// the server stops with an error, after a graceful shutdown.
func (a *App) RunServer(ctx context.Context) error {
	if a.ownsDB {
		defer a.DB.Close()
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup

	// Load the int8 vector slab in the background so /api/health answers
	// immediately on boot instead of waiting for a large archive to warm.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if a.Cfg.EmbedModel == "" {
			return
		}
		if err := a.DB.Vectors().Warm(ctx, a.Cfg.EmbedModel); err != nil && ctx.Err() == nil {
			slog.Warn("warm vector index", "model", a.Cfg.EmbedModel, "error", err)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.Poller.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("feed poller stopped", "error", err)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.Queue.Run(ctx, queueWorkers); err != nil {
			slog.Error("job queue stopped", "error", err)
		}
	}()

	if !a.aiReady {
		slog.Warn("AI jobs are disabled: set OPENAI_API_KEY to run embedding, clustering, and topic jobs")
	}

	if a.aiReady {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.runTopicDiscovery(ctx)
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			a.runEditionScheduler(ctx)
		}()

		if a.Cfg.EmbedBackfill {
			wg.Add(1)
			go func() {
				defer wg.Done()
				a.runEmbedBackfill(ctx)
			}()
		}
	}

	server := &http.Server{
		Addr:              a.Cfg.Addr,
		Handler:           a.Handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			cancel()
			wg.Wait()
			return fmt.Errorf("app: serve HTTP: %w", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()
	shutdownErr := server.Shutdown(shutdownCtx)

	cancel()
	wg.Wait()

	if shutdownErr != nil {
		return fmt.Errorf("app: shut down HTTP server: %w", shutdownErr)
	}
	return nil
}

// runTopicDiscovery performs the startup discovery gate and then asks for a
// fresh discovery every topicDiscoveryInterval.
func (a *App) runTopicDiscovery(ctx context.Context) {
	a.maybeDiscoverInitialTopics(ctx)

	ticker := time.NewTicker(topicDiscoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.enqueueTopicDiscovery(ctx, ""); err != nil && ctx.Err() == nil {
				slog.Error("enqueue periodic topic discovery", "error", err)
			}
		}
	}
}

// maybeDiscoverInitialTopics enqueues discovery at startup when no topic is
// active yet and enough articles are embedded to make clustering meaningful.
func (a *App) maybeDiscoverInitialTopics(ctx context.Context) {
	var activeTopics, embeddedArticles int
	err := a.DB.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM topics WHERE status = 'active'),
			(SELECT count(*) FROM article_embeddings)`).Scan(&activeTopics, &embeddedArticles)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("check initial topic discovery", "error", err)
		}
		return
	}
	if activeTopics != 0 || embeddedArticles < initialTopicDiscoveryArticles {
		return
	}
	if err := a.enqueueTopicDiscovery(ctx, ""); err != nil && ctx.Err() == nil {
		slog.Error("enqueue initial topic discovery", "error", err)
	}
}

// enqueueTopicDiscovery queues one topic discovery job for the configured
// window.
func (a *App) enqueueTopicDiscovery(ctx context.Context, dedupeKey string) error {
	lookbackDays := a.Cfg.ClusterWindowDays
	if lookbackDays <= 0 {
		lookbackDays = defaultTopicLookbackDays
	}
	return a.Queue.Enqueue(ctx, jobs.KindTopicDiscover, dedupeKey,
		topicDiscoverPayload{LookbackDays: lookbackDays})
}

// runEditionScheduler enqueues the first edition at startup when the archive
// has material, then checks every six hours for articles newer than the latest
// edition.
func (a *App) runEditionScheduler(ctx context.Context) {
	a.maybeGenerateInitialEdition(ctx)

	ticker := time.NewTicker(editionSchedulerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			hasNew, err := a.EditionGenerator.HasNewArticlesSinceLatest(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("check for new edition material", "error", err)
				}
				continue
			}
			if !hasNew {
				continue
			}
			if err := a.enqueueEditionGeneration(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("enqueue periodic edition generation", "error", err)
			}
		}
	}
}

// maybeGenerateInitialEdition enqueues the first edition when none exists and
// the archive has at least one active topic plus recent articles.
func (a *App) maybeGenerateInitialEdition(ctx context.Context) {
	var editions int
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM editions`).Scan(&editions); err != nil {
		if ctx.Err() == nil {
			slog.Error("check initial edition", "error", err)
		}
		return
	}
	if editions > 0 {
		return
	}
	hasNew, err := a.EditionGenerator.HasNewArticlesSinceLatest(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("check initial edition material", "error", err)
		}
		return
	}
	if !hasNew {
		return
	}
	if err := a.enqueueEditionGeneration(ctx, time.Now()); err != nil && ctx.Err() == nil {
		slog.Error("enqueue initial edition generation", "error", err)
	}
}

// enqueueEditionGeneration queues one generation job deduped by a six-hour
// bucket so scheduled checks cannot stack up.
func (a *App) enqueueEditionGeneration(ctx context.Context, now time.Time) error {
	bucket := now.UTC().Unix() / int64(editionDedupeWindow/time.Second)
	return a.Queue.Enqueue(ctx, jobs.KindEditionGenerate,
		fmt.Sprintf("edition_generate:%d", bucket), struct{}{})
}

// runEmbedBackfill embeds the historical archive in the background while
// yielding to live pipeline jobs.
func (a *App) runEmbedBackfill(ctx context.Context) {
	backoff := embedBackfillInitialBackoff
	for {
		if ctx.Err() != nil {
			return
		}

		live, err := a.liveJobCount(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("embed backfill: count live jobs", "error", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextEmbedBackfillBackoff(backoff)
			continue
		}
		if live > 0 {
			if !sleepCtx(ctx, embedBackfillJobYield) {
				return
			}
			continue
		}

		embedded, err := a.Embedder.EmbedArchiveBatch(ctx, embedBackfillBatchSize)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("embed backfill: embed archive batch", "error", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextEmbedBackfillBackoff(backoff)
			continue
		}
		backoff = embedBackfillInitialBackoff
		if embedded == 0 {
			if !sleepCtx(ctx, embedBackfillIdleInterval) {
				return
			}
			continue
		}
		if !sleepCtx(ctx, embedBackfillBatchPause) {
			return
		}
	}
}

// liveJobCount counts every pending or running pipeline job, including the
// live embed/cluster chain the backfill must not compete with.
func (a *App) liveJobCount(ctx context.Context) (int64, error) {
	var count int64
	if err := a.DB.QueryRow(ctx, `
		SELECT count(*) FROM jobs WHERE status IN ('pending', 'running')`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count live jobs: %w", err)
	}
	return count, nil
}

// nextEmbedBackfillBackoff doubles the retry delay up to the cap.
func nextEmbedBackfillBackoff(current time.Duration) time.Duration {
	next := current * 2
	if next > embedBackfillMaxBackoff {
		return embedBackfillMaxBackoff
	}
	return next
}

// sleepCtx waits for d or until ctx is canceled, reporting whether the wait
// completed.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
