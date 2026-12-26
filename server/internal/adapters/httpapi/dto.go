package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"traced/internal/domain"
)

// ingestRequestDTO is the wire shape for POST /spans. Pointer fields distinguish a missing
// required value from a legitimate zero value.
type ingestRequestDTO struct {
	Spans *[]spanDTO `json:"spans"`
}

type spanDTO struct {
	TraceID      *string           `json:"trace_id"`
	SpanID       *string           `json:"span_id"`
	ParentSpanID *string           `json:"parent_span_id"`
	Service      *string           `json:"service"`
	Operation    *string           `json:"operation"`
	StartTime    *int64            `json:"start_time"`
	EndTime      *int64            `json:"end_time"`
	Status       *string           `json:"status"`
	Tags         map[string]string `json:"tags"`
}

type spanResponse struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	Service      string            `json:"service"`
	Operation    string            `json:"operation"`
	StartTime    int64             `json:"start_time"`
	EndTime      int64             `json:"end_time"`
	Status       string            `json:"status"`
	Tags         map[string]string `json:"tags,omitempty"`
}

type traceSummaryResponse struct {
	TraceID       string `json:"trace_id"`
	RootService   string `json:"root_service"`
	RootOperation string `json:"root_operation"`
	SpanCount     int    `json:"span_count"`
	DurationMs    int64  `json:"duration_ms"`
	StartTime     int64  `json:"start_time"`
	Status        string `json:"status"`
}

type traceListResponse struct {
	Traces []traceSummaryResponse `json:"traces"`
	Total  int                    `json:"total"`
}

type traceDetailResponse struct {
	TraceID string         `json:"trace_id"`
	Spans   []spanResponse `json:"spans"`
}

type traceSummaryV2Response struct {
	TraceID       string `json:"trace_id"`
	RootService   string `json:"root_service"`
	RootOperation string `json:"root_operation"`
	SpanCount     int    `json:"span_count"`
	DurationMs    int64  `json:"duration_ms"`
	StartTime     int64  `json:"start_time"`
	Status        string `json:"status"`
	Incomplete    bool   `json:"incomplete"`
}

type traceListV2Response struct {
	Traces     []traceSummaryV2Response `json:"traces"`
	Total      int                      `json:"total"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

type traceDetailV2Response struct {
	TraceID    string         `json:"trace_id"`
	Spans      []spanResponse `json:"spans"`
	Incomplete bool           `json:"incomplete"`
}

type statusResponse struct {
	Status string `json:"status"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type metaResponse struct {
	AuthEnabled bool   `json:"auth_enabled"`
	Version     string `json:"version"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type membershipResponse struct {
	TenantID   string `json:"tenant_id"`
	TenantName string `json:"tenant_name"`
	TenantSlug string `json:"tenant_slug"`
	Role       string `json:"role"`
}

type meResponse struct {
	AuthEnabled bool                 `json:"auth_enabled"`
	User        *userResponse        `json:"user"`
	Memberships []membershipResponse `json:"memberships"`
}

type projectResponse struct {
	ID               string    `json:"id"`
	TenantID         string    `json:"tenant_id"`
	TenantName       string    `json:"tenant_name"`
	Name             string    `json:"name"`
	Slug             string    `json:"slug"`
	RetentionSeconds *int64    `json:"retention_seconds"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	Role             string    `json:"role,omitempty"`
}

type createProjectRequest struct {
	TenantID         string `json:"tenant_id"`
	Name             string `json:"name"`
	Slug             string `json:"slug"`
	RetentionSeconds *int64 `json:"retention_seconds"`
}

// updateProjectRequest keeps raw retention JSON so an omitted field is distinct from an
// explicit null (which clears retention and keeps traces forever).
type updateProjectRequest struct {
	Name             *string         `json:"name"`
	Slug             *string         `json:"slug"`
	RetentionSeconds json.RawMessage `json:"retention_seconds"`
}

type tenantListResponse struct {
	Tenants []membershipResponse `json:"tenants"`
}

type projectListResponse struct {
	Projects []projectResponse `json:"projects"`
}

type apiKeyListResponse struct {
	Keys []apiKeyResponse `json:"keys"`
}

type createAPIKeyRequest struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

type apiKeyResponse struct {
	ID         string     `json:"id"`
	ProjectID  string     `json:"project_id"`
	Name       string     `json:"name"`
	KeyPrefix  string     `json:"key_prefix"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

type apiKeyCreatedResponse struct {
	apiKeyResponse
	Key string `json:"key"`
}

func (r ingestRequestDTO) toDomain() ([]domain.Span, error) {
	if r.Spans == nil {
		return nil, domain.NewValidationError("spans: required field is missing")
	}
	items := *r.Spans
	if len(items) == 0 {
		return nil, domain.NewValidationError("spans: at least one span is required")
	}
	if len(items) > domain.MaxBatchSize {
		return nil, domain.NewValidationError(fmt.Sprintf("spans: at most %d spans are allowed", domain.MaxBatchSize))
	}

	raw := make([]domain.Span, len(items))
	for i, item := range items {
		missing := func(field string) error {
			return domain.NewValidationError(fmt.Sprintf("spans[%d].%s: required field is missing", i, field))
		}
		if item.TraceID == nil {
			return nil, missing("trace_id")
		}
		if item.SpanID == nil {
			return nil, missing("span_id")
		}
		if item.Service == nil {
			return nil, missing("service")
		}
		if item.Operation == nil {
			return nil, missing("operation")
		}
		if item.StartTime == nil {
			return nil, missing("start_time")
		}
		if item.EndTime == nil {
			return nil, missing("end_time")
		}
		if item.Status == nil {
			return nil, missing("status")
		}

		parent := ""
		if item.ParentSpanID != nil {
			parent = *item.ParentSpanID
		}
		raw[i] = domain.Span{
			TraceID:      *item.TraceID,
			SpanID:       *item.SpanID,
			ParentSpanID: parent,
			Service:      *item.Service,
			Operation:    *item.Operation,
			StartTime:    *item.StartTime,
			EndTime:      *item.EndTime,
			Status:       *item.Status,
			Tags:         item.Tags,
		}
	}

	spans, err := domain.NormalizeAndValidateBatch(raw)
	if err != nil {
		return nil, err
	}
	return spans, nil
}

func (r updateProjectRequest) toDomain() (domain.ProjectUpdate, error) {
	var update domain.ProjectUpdate
	if r.Name != nil {
		update.Name = r.Name
	}
	if r.Slug != nil {
		update.Slug = r.Slug
	}
	if r.RetentionSeconds != nil {
		update.RetentionSet = true
		trimmed := strings.TrimSpace(string(r.RetentionSeconds))
		if trimmed == "null" {
			update.RetentionSeconds = nil
		} else {
			var seconds int64
			if err := json.Unmarshal(r.RetentionSeconds, &seconds); err != nil {
				return domain.ProjectUpdate{}, domain.NewValidationError("retention_seconds must be null or an integer")
			}
			update.RetentionSeconds = &seconds
		}
	}
	if update.Name == nil && update.Slug == nil && !update.RetentionSet {
		return domain.ProjectUpdate{}, domain.NewValidationError("at least one of name, slug, or retention_seconds is required")
	}
	return update, nil
}

func toSpanResponse(span domain.Span) spanResponse {
	return spanResponse{
		TraceID:      span.TraceID,
		SpanID:       span.SpanID,
		ParentSpanID: span.ParentSpanID,
		Service:      span.Service,
		Operation:    span.Operation,
		StartTime:    span.StartTime,
		EndTime:      span.EndTime,
		Status:       span.Status,
		Tags:         span.Tags,
	}
}

func toTraceListResponse(traces []domain.TraceSummary, total int) traceListResponse {
	resp := traceListResponse{
		Traces: make([]traceSummaryResponse, len(traces)),
		Total:  total,
	}
	for i, trace := range traces {
		resp.Traces[i] = traceSummaryResponse{
			TraceID:       trace.TraceID,
			RootService:   trace.RootService,
			RootOperation: trace.RootOperation,
			SpanCount:     trace.SpanCount,
			DurationMs:    trace.DurationMs,
			StartTime:     trace.StartTime,
			Status:        trace.Status,
		}
	}
	return resp
}

func toTraceDetailResponse(detail domain.TraceDetail) traceDetailResponse {
	resp := traceDetailResponse{
		TraceID: detail.TraceID,
		Spans:   make([]spanResponse, len(detail.Spans)),
	}
	for i, span := range detail.Spans {
		resp.Spans[i] = toSpanResponse(span)
	}
	return resp
}

func toTraceListV2Response(traces []domain.TraceSummary, total int, nextCursor string) traceListV2Response {
	resp := traceListV2Response{
		Traces:     make([]traceSummaryV2Response, len(traces)),
		Total:      total,
		NextCursor: nextCursor,
	}
	for i, trace := range traces {
		resp.Traces[i] = traceSummaryV2Response{
			TraceID:       trace.TraceID,
			RootService:   trace.RootService,
			RootOperation: trace.RootOperation,
			SpanCount:     trace.SpanCount,
			DurationMs:    trace.DurationMs,
			StartTime:     trace.StartTime,
			Status:        trace.Status,
			Incomplete:    trace.Incomplete,
		}
	}
	return resp
}

func toTraceDetailV2Response(detail domain.TraceDetail) traceDetailV2Response {
	resp := traceDetailV2Response{
		TraceID:    detail.TraceID,
		Spans:      make([]spanResponse, len(detail.Spans)),
		Incomplete: detail.Incomplete,
	}
	for i, span := range detail.Spans {
		resp.Spans[i] = toSpanResponse(span)
	}
	return resp
}

func toUserResponse(user domain.User) userResponse {
	return userResponse{ID: user.ID, Email: user.Email, Name: user.Name, CreatedAt: user.CreatedAt.UTC()}
}

func toMembershipResponses(memberships []domain.Membership) []membershipResponse {
	resp := make([]membershipResponse, len(memberships))
	for i, m := range memberships {
		resp[i] = membershipResponse{TenantID: m.TenantID, TenantName: m.TenantName, TenantSlug: m.TenantSlug, Role: m.Role}
	}
	return resp
}

func toProjectResponse(project domain.Project) projectResponse {
	return projectResponse{
		ID:               project.ID,
		TenantID:         project.TenantID,
		TenantName:       project.TenantName,
		Name:             project.Name,
		Slug:             project.Slug,
		RetentionSeconds: project.RetentionSeconds,
		CreatedAt:        project.CreatedAt.UTC(),
		UpdatedAt:        project.UpdatedAt.UTC(),
		Role:             project.Role,
	}
}

func toProjectResponses(projects []domain.Project) []projectResponse {
	resp := make([]projectResponse, len(projects))
	for i, project := range projects {
		resp[i] = toProjectResponse(project)
	}
	return resp
}

func toAPIKeyResponse(key domain.APIKey) apiKeyResponse {
	resp := apiKeyResponse{
		ID:         key.ID,
		ProjectID:  key.ProjectID,
		Name:       key.Name,
		KeyPrefix:  "trc_" + key.KeyPrefix,
		Scopes:     key.Scopes,
		CreatedAt:  key.CreatedAt.UTC(),
		LastUsedAt: utcPtr(key.LastUsedAt),
		RevokedAt:  utcPtr(key.RevokedAt),
	}
	return resp
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC()
	return &v
}

func ptr[T any](v T) *T { return &v }
