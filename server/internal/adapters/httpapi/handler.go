package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"traced/internal/domain"
)

// DefaultMaxBodyBytes accommodates the schema's worst case (500 spans x 50 tags x 1024
// characters) with JSON overhead.
const DefaultMaxBodyBytes int64 = 32 << 20

// TraceService is the HTTP adapter's view of the trace application layer.
type TraceService interface {
	Ingest(ctx context.Context, project domain.Project, spans []domain.Span) (domain.IngestResult, error)
	ListTraces(ctx context.Context, project domain.Project, filter domain.ListFilter) ([]domain.TraceSummary, int, error)
	GetTrace(ctx context.Context, project domain.Project, traceID string, includeIncomplete bool) (domain.TraceDetail, error)
}

// Identity is the HTTP adapter's view of identity and tenancy use cases.
type Identity interface {
	Login(ctx context.Context, email, password string) (domain.User, string, error)
	Logout(ctx context.Context, rawToken string) error
	AuthenticateSession(ctx context.Context, rawToken string) (domain.User, error)
	ResolveAPIKey(ctx context.Context, rawKey string) (domain.APIKeyPrincipal, error)

	ProjectByID(ctx context.Context, projectID string) (domain.Project, error)
	ProjectAccess(ctx context.Context, userID, projectID string) (domain.Project, string, error)
	ListProjects(ctx context.Context, userID string) ([]domain.Project, error)
	ListMemberships(ctx context.Context, userID string) ([]domain.Membership, error)
	CreateProject(ctx context.Context, userID, tenantID, name, slug string, retentionSeconds *int64) (domain.Project, error)
	UpdateProject(ctx context.Context, userID, projectID string, update domain.ProjectUpdate) (domain.Project, error)
	CreateAPIKey(ctx context.Context, userID, projectID, name string, scopes []string) (domain.APIKey, string, error)
	ListAPIKeys(ctx context.Context, userID, projectID string) ([]domain.APIKey, error)
	RevokeAPIKey(ctx context.Context, userID, projectID, keyID string) error
}

// Option customises a Handler.
type Option func(*Handler)

// WithLogger sets the structured logger used for panics and internal errors.
func WithLogger(logger *slog.Logger) Option {
	return func(h *Handler) {
		if logger != nil {
			h.logger = logger
		}
	}
}

// WithMaxBodyBytes overrides the request body limit (primarily for tests).
func WithMaxBodyBytes(limit int64) Option {
	return func(h *Handler) {
		if limit > 0 {
			h.maxBodyBytes = limit
		}
	}
}

// WithDefaultProject sets the project used for the v1-compatible API when auth is disabled.
func WithDefaultProject(project domain.Project) Option {
	return func(h *Handler) {
		h.defaultProj = project
	}
}

// WithAuth enables multi-tenant auth backed by identity.
func WithAuth(enabled bool, identity Identity) Option {
	return func(h *Handler) {
		h.authEnabled = enabled
		h.identity = identity
	}
}

// WithCORSOrigins configures allowed browser origins. An empty slice or "*" means wildcard.
func WithCORSOrigins(origins []string) Option {
	return func(h *Handler) {
		h.corsOrigins = origins
	}
}

// WithCookieSecure marks the session cookie Secure (use behind HTTPS).
func WithCookieSecure(secure bool) Option {
	return func(h *Handler) {
		h.cookieSecure = secure
	}
}

// WithSessionTTL controls the session cookie Max-Age.
func WithSessionTTL(ttl time.Duration) Option {
	return func(h *Handler) {
		if ttl > 0 {
			h.sessionTTL = ttl
		}
	}
}

// WithMetrics sets the metrics registry (a default one is created otherwise).
func WithMetrics(metrics *Metrics) Option {
	return func(h *Handler) {
		if metrics != nil {
			h.metrics = metrics
		}
	}
}

// WithVersion sets the build version exposed in metrics and /api/v1/meta.
func WithVersion(version string) Option {
	return func(h *Handler) {
		if version != "" {
			h.version = version
		}
	}
}

// WithReadiness sets the readiness check (used by /ready).
func WithReadiness(check func(context.Context) error) Option {
	return func(h *Handler) {
		h.readiness = check
	}
}

// Handler is the HTTP driving adapter.
type Handler struct {
	service      TraceService
	identity     Identity
	authEnabled  bool
	defaultProj  domain.Project
	maxBodyBytes int64
	logger       *slog.Logger
	handler      http.Handler
	corsOrigins  []string
	cookieSecure bool
	sessionTTL   time.Duration
	metrics      *Metrics
	version      string
	readiness    func(context.Context) error
}

// NewHandler builds the routes and middleware chain.
func NewHandler(service TraceService, opts ...Option) *Handler {
	defaultRetention := int64(30 * 60)
	h := &Handler{
		service: service,
		defaultProj: domain.Project{
			ID:               domain.DefaultProjectID,
			TenantID:         domain.DefaultTenantID,
			TenantName:       "Default",
			Name:             "Default",
			Slug:             "default",
			RetentionSeconds: &defaultRetention,
			Role:             domain.RoleOwner,
		},
		maxBodyBytes: DefaultMaxBodyBytes,
		logger:       slog.Default(),
		corsOrigins:  []string{"*"},
		sessionTTL:   7 * 24 * time.Hour,
		version:      "dev",
	}
	for _, opt := range opts {
		opt(h)
	}
	if h.metrics == nil {
		h.metrics = NewMetrics()
	}
	h.defaultProj = h.defaultProject()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.handleHealth)
	mux.HandleFunc("GET /ready", h.handleReady)
	mux.HandleFunc("GET /metrics", h.handleMetrics)

	// v1-compatible ingestion and query API (project scoped by API key when auth is enabled).
	mux.HandleFunc("POST /spans", h.handleIngestV1)
	mux.HandleFunc("GET /traces", h.handleListTracesV1)
	mux.HandleFunc("GET /traces/{trace_id}", h.handleGetTraceV1)

	// OTLP/HTTP trace receiver.
	mux.HandleFunc("POST /v1/traces", h.handleOTLP)

	// Console/user API.
	mux.HandleFunc("GET /api/v1/meta", h.handleMeta)
	mux.HandleFunc("POST /api/v1/auth/login", h.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", h.handleLogout)
	mux.HandleFunc("GET /api/v1/auth/me", h.handleMe)
	mux.HandleFunc("GET /api/v1/tenants", h.handleListTenants)
	mux.HandleFunc("GET /api/v1/projects", h.handleListProjects)
	mux.HandleFunc("POST /api/v1/projects", h.handleCreateProject)
	mux.HandleFunc("GET /api/v1/projects/{project_id}", h.handleGetProject)
	mux.HandleFunc("PATCH /api/v1/projects/{project_id}", h.handleUpdateProject)
	mux.HandleFunc("GET /api/v1/projects/{project_id}/api-keys", h.handleListAPIKeys)
	mux.HandleFunc("POST /api/v1/projects/{project_id}/api-keys", h.handleCreateAPIKey)
	mux.HandleFunc("DELETE /api/v1/projects/{project_id}/api-keys/{key_id}", h.handleRevokeAPIKey)
	mux.HandleFunc("GET /api/v1/projects/{project_id}/traces", h.handleListTracesV2)
	mux.HandleFunc("GET /api/v1/projects/{project_id}/traces/{trace_id}", h.handleGetTraceV2)

	mux.HandleFunc("/", fallbackHandler)

	inner := recoveryMiddleware(h.logger, metricsMiddleware(h.metrics, mux))
	h.handler = withCORS(inner, h.corsOrigins)
	return h
}

func (h *Handler) defaultProject() domain.Project {
	if h.defaultProj.ID == "" {
		retention := int64(30 * 60)
		return domain.Project{
			ID:               domain.DefaultProjectID,
			TenantID:         domain.DefaultTenantID,
			TenantName:       "Default",
			Name:             "Default",
			Slug:             "default",
			RetentionSeconds: &retention,
			Role:             domain.RoleOwner,
		}
	}
	if h.defaultProj.Role == "" {
		h.defaultProj.Role = domain.RoleOwner
	}
	if h.defaultProj.TenantName == "" {
		h.defaultProj.TenantName = "Default"
	}
	if h.defaultProj.Name == "" {
		h.defaultProj.Name = "Default"
	}
	if h.defaultProj.Slug == "" {
		h.defaultProj.Slug = "default"
	}
	if h.defaultProj.TenantID == "" {
		h.defaultProj.TenantID = domain.DefaultTenantID
	}
	return h.defaultProj
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.handler.ServeHTTP(w, r)
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

func (h *Handler) handleReady(w http.ResponseWriter, r *http.Request) {
	if h.readiness == nil {
		writeJSON(w, http.StatusOK, statusResponse{Status: "ready"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := h.readiness(ctx); err != nil {
		h.logger.Warn("readiness check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "not ready"})
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "ready"})
}

func (h *Handler) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	h.metrics.WriteTo(w, h.version)
}

// fallbackHandler returns JSON 404s and 405s for unmatched requests. Without it, the
// catch-all route would make wrong-method requests look like missing routes.
func fallbackHandler(w http.ResponseWriter, r *http.Request) {
	allowed := ""
	switch {
	case r.URL.Path == "/health", r.URL.Path == "/ready", r.URL.Path == "/metrics":
		allowed = http.MethodGet
	case r.URL.Path == "/spans":
		allowed = http.MethodPost
	case r.URL.Path == "/v1/traces":
		allowed = http.MethodPost
	case r.URL.Path == "/traces":
		allowed = http.MethodGet
	case strings.HasPrefix(r.URL.Path, "/traces/"):
		rest := strings.TrimPrefix(r.URL.Path, "/traces/")
		if rest != "" && !strings.Contains(rest, "/") {
			allowed = http.MethodGet
		}
	}
	if allowed != "" {
		w.Header().Set("Allow", allowed)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

// decodeJSON reads one JSON value within the body limit and rejects empty bodies, trailing
// data, and oversized payloads.
func decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)

	if err := decoder.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return domain.NewValidationError("request body is too large")
		}
		if errors.Is(err, io.EOF) {
			return domain.NewValidationError("request body is required")
		}
		return domain.NewValidationError("malformed JSON body: " + err.Error())
	}

	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return domain.NewValidationError("request body is too large")
		}
		return domain.NewValidationError("request body must contain a single JSON value")
	}
	return nil
}

func parseListFilter(query url.Values) (domain.ListFilter, error) {
	filter := domain.ListFilter{Limit: domain.DefaultLimit}
	if err := parseRange(query, &filter); err != nil {
		return domain.ListFilter{}, err
	}
	if err := domain.ValidateListFilter(filter); err != nil {
		return domain.ListFilter{}, err
	}
	return filter, nil
}

func parseRange(query url.Values, filter *domain.ListFilter) error {
	if raw, present, err := singleQueryValue(query, "limit"); err != nil {
		return err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 1 || value > domain.MaxLimit {
			return domain.NewValidationError("limit must be an integer between 1 and 1000")
		}
		filter.Limit = int(value)
	}

	if raw, present, err := singleQueryValue(query, "after"); err != nil {
		return err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil {
			return domain.NewValidationError("after must be an integer")
		}
		filter.After = &value
	}

	if raw, present, err := singleQueryValue(query, "before"); err != nil {
		return err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil {
			return domain.NewValidationError("before must be an integer")
		}
		filter.Before = &value
	}
	return nil
}

func singleQueryValue(query url.Values, name string) (string, bool, error) {
	values, ok := query[name]
	if !ok {
		return "", false, nil
	}
	if len(values) != 1 {
		return "", false, domain.NewValidationError("query parameter " + name + " must be provided at most once")
	}
	return values[0], true, nil
}

// writeDomainError maps client validation errors to HTTP 400.
func (h *Handler) writeDomainError(w http.ResponseWriter, err error) {
	var validation *domain.ValidationError
	if errors.As(err, &validation) {
		writeError(w, http.StatusBadRequest, validation.Error())
		return
	}
	h.writeServiceError(w, err)
}

func (h *Handler) writeServiceError(w http.ResponseWriter, err error) {
	var validation *domain.ValidationError
	switch {
	case errors.As(err, &validation):
		writeError(w, http.StatusBadRequest, validation.Error())
	case errors.Is(err, domain.ErrInvalidTraceID):
		writeError(w, http.StatusBadRequest, "trace_id must be a valid UUID or 32-character hex string")
	case errors.Is(err, domain.ErrTraceNotFound):
		writeError(w, http.StatusNotFound, "trace not found")
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, domain.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, domain.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, domain.ErrConflict):
		writeError(w, http.StatusConflict, "resource already exists")
	default:
		h.logger.Error("request failed with internal error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}
