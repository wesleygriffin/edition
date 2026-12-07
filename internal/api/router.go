package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/obra/edition/internal/service"
)

// maxJSONBodyBytes bounds every JSON request body.
const maxJSONBodyBytes = 2 << 20

// RouterDeps holds the collaborators the JSON API serves from. Auth may be
// nil, which means authentication is disabled.
type RouterDeps struct {
	Auth                 *AuthManager
	AuthService          *service.AuthService
	Passkeys             *service.PasskeyService
	DeviceAuth           *service.DeviceAuthService
	LoginLimiter         *RateLimiter
	PasskeyBeginLimiter  *RateLimiter
	DeviceStartLimiter   *RateLimiter
	DeviceTokenLimiter   *RateLimiter
	DeviceApproveLimiter *RateLimiter
	Stream               *service.StreamService
	Mutations            *service.MutationService
	Feeds                *service.FeedService
	Topics               *service.TopicService
	Editions             *service.EditionService
	Coverage             *service.CoverageService
	Prompts              *service.PromptService
	Saved                *service.SavedService
	Tokens               *service.TokenService
	SPAFS                fs.FS
}

// handlers serves the protectable JSON API routes.
type handlers struct {
	auth                 *AuthManager
	authService          *service.AuthService
	passkeys             *service.PasskeyService
	deviceAuth           *service.DeviceAuthService
	loginLimiter         *RateLimiter
	passkeyBeginLimiter  *RateLimiter
	deviceStartLimiter   *RateLimiter
	deviceTokenLimiter   *RateLimiter
	deviceApproveLimiter *RateLimiter
	stream               *service.StreamService
	mutations            *service.MutationService
	feeds                *service.FeedService
	topics               *service.TopicService
	editions             *service.EditionService
	coverage             *service.CoverageService
	prompts              *service.PromptService
	saved                *service.SavedService
	tokens               *service.TokenService
}

// NewRouter mounts Edition's JSON API and the SPA fallback on a ServeMux.
// Each protected route is wrapped with RequireAuth individually so public
// endpoints and future protocol adapters stay independently mountable.
func NewRouter(deps RouterDeps) http.Handler {
	auth := deps.Auth
	if auth == nil {
		auth, _ = NewAuthManager("", "", "")
	}

	h := &handlers{
		auth:                 auth,
		authService:          deps.AuthService,
		passkeys:             deps.Passkeys,
		deviceAuth:           deps.DeviceAuth,
		loginLimiter:         deps.LoginLimiter,
		passkeyBeginLimiter:  deps.PasskeyBeginLimiter,
		deviceStartLimiter:   deps.DeviceStartLimiter,
		deviceTokenLimiter:   deps.DeviceTokenLimiter,
		deviceApproveLimiter: deps.DeviceApproveLimiter,
		stream:               deps.Stream,
		mutations:            deps.Mutations,
		feeds:                deps.Feeds,
		topics:               deps.Topics,
		editions:             deps.Editions,
		coverage:             deps.Coverage,
		prompts:              deps.Prompts,
		saved:                deps.Saved,
		tokens:               deps.Tokens,
	}
	mux := http.NewServeMux()

	// Public routes.
	mux.HandleFunc("GET /api/health", h.health)
	mux.HandleFunc("GET /api/auth/status", auth.StatusHandler())
	mux.HandleFunc("POST /api/auth/login", auth.LoginHandler())
	mux.HandleFunc("POST /api/auth/logout", auth.LogoutHandler())
	mux.HandleFunc("POST /api/auth/setup", h.setup)
	mux.HandleFunc("POST /api/auth/passkey/login/begin", h.beginPasskeyLogin)
	mux.HandleFunc("POST /api/auth/passkey/login/finish", h.finishPasskeyLogin)
	mux.HandleFunc("POST /api/auth/device/start", h.deviceAuthStart)
	mux.HandleFunc("POST /api/auth/device/token", h.deviceAuthToken)

	// Protected routes. RequireAuth wraps each handler rather than the whole
	// mux so public paths keep working and protocol adapters can mount on
	// their own subtrees later.
	mux.Handle("GET /api/sidebar", auth.RequireAuth(http.HandlerFunc(h.sidebar)))
	mux.Handle("GET /api/sync", auth.RequireAuth(http.HandlerFunc(h.syncSnapshot)))
	mux.Handle("GET /api/stream", auth.RequireAuth(http.HandlerFunc(h.streamPage)))
	mux.Handle("GET /api/articles/{id}", auth.RequireAuth(http.HandlerFunc(h.article)))
	mux.Handle("POST /api/articles/{id}/read", auth.RequireAuth(http.HandlerFunc(h.articleRead)))
	mux.Handle("POST /api/articles/{id}/save", auth.RequireAuth(http.HandlerFunc(h.articleSave)))
	mux.Handle("POST /api/articles/read-bulk", auth.RequireAuth(http.HandlerFunc(h.articlesReadBulk)))
	mux.Handle("POST /api/clusters/{id}/read", auth.RequireAuth(http.HandlerFunc(h.clusterRead)))
	mux.Handle("POST /api/stream/mark-all-read", auth.RequireAuth(http.HandlerFunc(h.markAllRead)))
	mux.Handle("POST /api/feedback", auth.RequireAuth(http.HandlerFunc(h.feedback)))
	mux.Handle("GET /api/feeds", auth.RequireAuth(http.HandlerFunc(h.listFeeds)))
	mux.Handle("POST /api/feeds", auth.RequireAuth(http.HandlerFunc(h.createFeed)))
	mux.Handle("POST /api/feeds/discover", auth.RequireAuth(http.HandlerFunc(h.discoverFeeds)))
	mux.Handle("POST /api/feeds/opml", auth.RequireAuth(http.HandlerFunc(h.importOPML)))
	mux.Handle("GET /api/feeds/opml", auth.RequireAuth(http.HandlerFunc(h.exportOPML)))
	mux.Handle("PATCH /api/feeds/{id}", auth.RequireAuth(http.HandlerFunc(h.updateFeed)))
	mux.Handle("DELETE /api/feeds/{id}", auth.RequireAuth(http.HandlerFunc(h.deleteFeed)))
	mux.Handle("GET /api/topics", auth.RequireAuth(http.HandlerFunc(h.listTopics)))
	mux.Handle("POST /api/topics", auth.RequireAuth(http.HandlerFunc(h.createTopic)))
	mux.Handle("POST /api/topics/preview", auth.RequireAuth(http.HandlerFunc(h.previewTopic)))
	mux.Handle("PATCH /api/topics/{id}", auth.RequireAuth(http.HandlerFunc(h.updateTopic)))
	mux.Handle("DELETE /api/topics/{id}", auth.RequireAuth(http.HandlerFunc(h.deleteTopic)))
	mux.Handle("GET /api/editions", auth.RequireAuth(http.HandlerFunc(h.listEditions)))
	mux.Handle("GET /api/editions/latest", auth.RequireAuth(http.HandlerFunc(h.latestEdition)))
	mux.Handle("GET /api/editions/{id}", auth.RequireAuth(http.HandlerFunc(h.editionByID)))
	mux.Handle("POST /api/editions/refresh", auth.RequireAuth(http.HandlerFunc(h.refreshEdition)))
	mux.Handle("GET /api/clusters/{id}/previous-coverage", auth.RequireAuth(http.HandlerFunc(h.clusterPreviousCoverage)))
	mux.Handle("GET /api/articles/{id}/previous-coverage", auth.RequireAuth(http.HandlerFunc(h.articlePreviousCoverage)))
	for _, pattern := range []string{"GET /api/settings/ignore", "POST /api/settings/ignore", "DELETE /api/settings/ignore/{id}"} {
		mux.Handle(pattern, auth.RequireAuth(http.HandlerFunc(h.ignoreRules)))
	}
	mux.Handle("GET /api/settings/prompts", auth.RequireAuth(http.HandlerFunc(h.listPrompts)))
	mux.Handle("PUT /api/settings/prompts/{key}", auth.RequireAuth(http.HandlerFunc(h.updatePrompt)))
	mux.Handle("DELETE /api/settings/prompts/{key}", auth.RequireAuth(http.HandlerFunc(h.resetPrompt)))
	mux.Handle("POST /api/saved", auth.RequireAuth(http.HandlerFunc(h.saveURL)))
	mux.Handle("PATCH /api/saved/{id}", auth.RequireAuth(http.HandlerFunc(h.updateSaved)))
	mux.Handle("POST /api/saved/{id}/refetch", auth.RequireAuth(http.HandlerFunc(h.refetchSaved)))
	mux.Handle("DELETE /api/saved/{id}", auth.RequireAuth(http.HandlerFunc(h.deleteSaved)))
	mux.Handle("POST /api/auth/password", auth.RequireSession(http.HandlerFunc(h.changePassword)))
	mux.Handle("POST /api/auth/logout-all", auth.RequireSession(http.HandlerFunc(h.logoutAll)))
	mux.Handle("POST /api/auth/passkey/register/begin", auth.RequireSession(http.HandlerFunc(h.beginPasskeyRegistration)))
	mux.Handle("POST /api/auth/passkey/register/finish", auth.RequireSession(http.HandlerFunc(h.finishPasskeyRegistration)))
	mux.Handle("GET /api/settings/passkeys", auth.RequireSession(http.HandlerFunc(h.listPasskeys)))
	mux.Handle("DELETE /api/settings/passkeys/{id}", auth.RequireSession(http.HandlerFunc(h.deletePasskey)))
	mux.Handle("GET /api/auth/device/lookup", auth.RequireSession(http.HandlerFunc(h.deviceAuthLookup)))
	mux.Handle("POST /api/auth/device/approve", auth.RequireSession(http.HandlerFunc(h.deviceAuthApprove)))
	mux.Handle("GET /api/settings/tokens", auth.RequireSession(http.HandlerFunc(h.listTokens)))
	mux.Handle("POST /api/settings/tokens", auth.RequireSession(http.HandlerFunc(h.createToken)))
	mux.Handle("DELETE /api/settings/tokens/{id}", auth.RequireSession(http.HandlerFunc(h.deleteToken)))

	// Unknown API paths always answer with a JSON 404; every other path is
	// the SPA's to resolve.
	mux.HandleFunc("/api", handleUnknownAPI)
	mux.HandleFunc("/api/", handleUnknownAPI)
	mux.Handle("/", SPAHandler(deps.SPAFS))

	return mux
}

// health reports server, database, and pipeline health without auth.
func (h *handlers) health(w http.ResponseWriter, r *http.Request) {
	status, err := h.feeds.GetHealth(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, status)
}

// handleUnknownAPI answers unrouted API requests with a JSON 404.
func handleUnknownAPI(w http.ResponseWriter, r *http.Request) {
	WriteError(w, http.StatusNotFound, "not found")
}

// decodeJSONBody decodes exactly one JSON value into dst, bounded in size and
// rejecting trailing JSON values. It writes a 400 response and reports false
// on failure.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// writeServiceError maps domain sentinel errors onto the API's error
// envelope without leaking internal error text.
func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrUnauthorized):
		WriteError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, service.ErrNotFound):
		WriteError(w, http.StatusNotFound, "not found")
	case errors.Is(err, service.ErrConflict):
		WriteError(w, http.StatusConflict, "conflict")
	case errors.Is(err, service.ErrInvalidInput):
		WriteError(w, http.StatusBadRequest, "invalid input")
	case errors.Is(err, service.ErrUnavailable):
		WriteError(w, http.StatusServiceUnavailable, "service unavailable")
	default:
		slog.Error("api internal error", "error", err)
		WriteError(w, http.StatusInternalServerError, "internal server error")
	}
}

// pathID parses and validates the {id} path wildcard. It writes a 400
// response and reports false when the value is not a positive integer.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}
