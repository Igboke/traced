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

	"traced/internal/domain"
)

// DefaultMaxBodyBytes accommodates the schema's worst case (500 spans x 50 tags x 1024
// characters) with JSON overhead.
const DefaultMaxBodyBytes int64 = 32 << 20

// TraceService is the HTTP adapter's view of the application layer.
type TraceService interface {
	Ingest(ctx context.Context, spans []domain.Span) (domain.IngestResult, error)
	ListTraces(ctx context.Context, filter domain.ListFilter) ([]domain.TraceSummary, int, error)
	GetTrace(ctx context.Context, traceID string) (domain.TraceDetail, error)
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

// Handler is the HTTP driving adapter.
type Handler struct {
	service      TraceService
	maxBodyBytes int64
	logger       *slog.Logger
	handler      http.Handler
}

// NewHandler builds the routes and middleware chain.
func NewHandler(service TraceService, opts ...Option) *Handler {
	h := &Handler{
		service:      service,
		maxBodyBytes: DefaultMaxBodyBytes,
		logger:       slog.Default(),
	}
	for _, opt := range opts {
		opt(h)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.handleHealth)
	mux.HandleFunc("POST /spans", h.handleIngest)
	mux.HandleFunc("GET /traces", h.handleListTraces)
	mux.HandleFunc("GET /traces/{trace_id}", h.handleGetTrace)
	mux.HandleFunc("/", fallbackHandler)

	h.handler = withCORS(recoveryMiddleware(h.logger, mux))
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.handler.ServeHTTP(w, r)
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

// fallbackHandler returns JSON 404s and 405s for unmatched requests. Without it, the
// catch-all route would make wrong-method requests look like missing routes.
func fallbackHandler(w http.ResponseWriter, r *http.Request) {
	allowed := ""
	switch {
	case r.URL.Path == "/health":
		allowed = http.MethodGet
	case r.URL.Path == "/spans":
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

func (h *Handler) handleIngest(w http.ResponseWriter, r *http.Request) {
	var request ingestRequestDTO
	if err := decodeJSON(w, r, h.maxBodyBytes, &request); err != nil {
		h.writeDomainError(w, err)
		return
	}
	spans, err := request.toDomain()
	if err != nil {
		h.writeDomainError(w, err)
		return
	}
	if _, err := h.service.Ingest(r.Context(), spans); err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, statusResponse{Status: "ok"})
}

func (h *Handler) handleListTraces(w http.ResponseWriter, r *http.Request) {
	filter, err := parseListFilter(r.URL.Query())
	if err != nil {
		h.writeDomainError(w, err)
		return
	}
	traces, total, err := h.service.ListTraces(r.Context(), filter)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTraceListResponse(traces, total))
}

func (h *Handler) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	detail, err := h.service.GetTrace(r.Context(), r.PathValue("trace_id"))
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTraceDetailResponse(detail))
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

	if raw, present, err := singleQueryValue(query, "limit"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 1 || value > domain.MaxLimit {
			return domain.ListFilter{}, domain.NewValidationError("limit must be an integer between 1 and 1000")
		}
		filter.Limit = int(value)
	}

	if raw, present, err := singleQueryValue(query, "after"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil {
			return domain.ListFilter{}, domain.NewValidationError("after must be an integer")
		}
		filter.After = &value
	}

	if raw, present, err := singleQueryValue(query, "before"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil {
			return domain.ListFilter{}, domain.NewValidationError("before must be an integer")
		}
		filter.Before = &value
	}

	if err := domain.ValidateListFilter(filter); err != nil {
		return domain.ListFilter{}, err
	}
	return filter, nil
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
		writeError(w, http.StatusBadRequest, "trace_id must be a valid UUID")
	case errors.Is(err, domain.ErrTraceNotFound):
		writeError(w, http.StatusNotFound, "trace not found")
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
