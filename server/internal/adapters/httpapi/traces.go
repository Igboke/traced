package httpapi

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"traced/internal/domain"
)

func (h *Handler) handleIngestV1(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireIngestProject(w, r)
	if !ok {
		return
	}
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
	result, err := h.service.Ingest(r.Context(), project, spans)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	h.metrics.ObserveIngest(result.Accepted, result.Dropped, false)
	writeJSON(w, http.StatusAccepted, statusResponse{Status: "ok"})
}

func (h *Handler) handleListTracesV1(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireReadProjectV1(w, r)
	if !ok {
		return
	}
	filter, err := parseListFilter(r.URL.Query())
	if err != nil {
		h.writeDomainError(w, err)
		return
	}
	traces, total, err := h.service.ListTraces(r.Context(), project, filter)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTraceListResponse(traces, total))
}

func (h *Handler) handleGetTraceV1(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireReadProjectV1(w, r)
	if !ok {
		return
	}
	detail, err := h.service.GetTrace(r.Context(), project, r.PathValue("trace_id"), false)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTraceDetailResponse(detail))
}

func (h *Handler) handleListTracesV2(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireProjectReadV2(w, r, r.PathValue("project_id"))
	if !ok {
		return
	}
	filter, err := parseListFilterV2(r.URL.Query())
	if err != nil {
		h.writeDomainError(w, err)
		return
	}
	traces, total, err := h.service.ListTraces(r.Context(), project, filter)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	nextCursor := ""
	if len(traces) == filter.Limit && len(traces) > 0 {
		last := traces[len(traces)-1]
		nextCursor = encodeCursor(last.StartTime, last.TraceID)
	}
	writeJSON(w, http.StatusOK, toTraceListV2Response(traces, total, nextCursor))
}

func (h *Handler) handleGetTraceV2(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireProjectReadV2(w, r, r.PathValue("project_id"))
	if !ok {
		return
	}
	detail, err := h.service.GetTrace(r.Context(), project, r.PathValue("trace_id"), true)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTraceDetailV2Response(detail))
}

func parseListFilterV2(query url.Values) (domain.ListFilter, error) {
	filter := domain.ListFilter{Limit: domain.DefaultLimit}
	if err := parseRange(query, &filter); err != nil {
		return domain.ListFilter{}, err
	}
	if raw, present, err := singleQueryValue(query, "service"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		filter.Service = raw
	}
	if raw, present, err := singleQueryValue(query, "status"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		filter.Status = raw
	}
	if raw, present, err := singleQueryValue(query, "min_duration_ms"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		value, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || value < 0 {
			return domain.ListFilter{}, domain.NewValidationError("min_duration_ms must be a non-negative integer")
		}
		filter.MinDurationMs = &value
	}
	if raw, present, err := singleQueryValue(query, "include_incomplete"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		value, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return domain.ListFilter{}, domain.NewValidationError("include_incomplete must be true or false")
		}
		filter.IncludeIncomplete = value
	}
	if raw, present, err := singleQueryValue(query, "cursor"); err != nil {
		return domain.ListFilter{}, err
	} else if present {
		start, traceID, decodeErr := decodeCursor(raw)
		if decodeErr != nil {
			return domain.ListFilter{}, decodeErr
		}
		filter.CursorStart = &start
		filter.CursorID = traceID
	}
	if err := domain.ValidateListFilter(filter); err != nil {
		return domain.ListFilter{}, err
	}
	return filter, nil
}

func encodeCursor(startTime int64, traceID string) string {
	raw := strconv.FormatInt(startTime, 10) + ":" + traceID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(encoded string) (int64, string, error) {
	if encoded == "" {
		return 0, "", domain.NewValidationError("cursor is malformed")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return 0, "", domain.NewValidationError("cursor is malformed")
	}
	startText, traceID, ok := strings.Cut(string(raw), ":")
	if !ok {
		return 0, "", domain.NewValidationError("cursor is malformed")
	}
	start, err := strconv.ParseInt(startText, 10, 64)
	if err != nil {
		return 0, "", domain.NewValidationError("cursor is malformed")
	}
	normalized, err := domain.NormalizeTraceID(traceID)
	if err != nil {
		return 0, "", domain.NewValidationError("cursor is malformed")
	}
	return start, normalized, nil
}
