package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"traced/internal/adapters/httpapi"
	"traced/internal/adapters/memory"
	"traced/internal/app"
	"traced/internal/domain"
)

type fakeIdentity struct {
	mu         sync.Mutex
	user       domain.User
	tenant     domain.Tenant
	projects   map[string]domain.Project
	principals map[string]domain.APIKeyPrincipal
	rawKeys    map[string]string // key id -> raw
	sessions   map[string]bool
	keys       map[string][]domain.APIKey
}

func newFakeIdentity() *fakeIdentity {
	tenant := domain.Tenant{ID: "99999999-9999-9999-9999-999999999991", Name: "Acme", Slug: "acme", Role: domain.RoleOwner}
	user := domain.User{ID: "99999999-9999-9999-9999-999999999992", Email: "owner@example.com", Name: "Owner", CreatedAt: time.Unix(1_700_000_000, 0).UTC()}
	p1 := domain.Project{ID: "99999999-9999-9999-9999-999999999993", TenantID: tenant.ID, TenantName: tenant.Name, Name: "One", Slug: "one", Role: domain.RoleOwner, CreatedAt: time.Unix(1_700_000_000, 0).UTC(), UpdatedAt: time.Unix(1_700_000_000, 0).UTC()}
	p2 := domain.Project{ID: "99999999-9999-9999-9999-999999999994", TenantID: tenant.ID, TenantName: tenant.Name, Name: "Two", Slug: "two", Role: domain.RoleOwner, CreatedAt: time.Unix(1_700_000_000, 0).UTC(), UpdatedAt: time.Unix(1_700_000_000, 0).UTC()}
	return &fakeIdentity{
		user:   user,
		tenant: tenant,
		projects: map[string]domain.Project{
			p1.ID: p1,
			p2.ID: p2,
		},
		principals: map[string]domain.APIKeyPrincipal{
			"p1-ingest-read": {KeyID: "key-1", ProjectID: p1.ID, Scopes: []string{domain.ScopeIngest, domain.ScopeRead}},
			"p1-read":        {KeyID: "key-2", ProjectID: p1.ID, Scopes: []string{domain.ScopeRead}},
			"p2-read":        {KeyID: "key-3", ProjectID: p2.ID, Scopes: []string{domain.ScopeRead}},
		},
		rawKeys:  map[string]string{},
		sessions: map[string]bool{"valid-session": true},
		keys:     map[string][]domain.APIKey{},
	}
}

func (f *fakeIdentity) Login(_ context.Context, email, password string) (domain.User, string, error) {
	if email == f.user.Email && password == "password123" {
		return f.user, "valid-session", nil
	}
	return domain.User{}, "", domain.ErrUnauthorized
}

func (f *fakeIdentity) Logout(_ context.Context, rawToken string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rawToken == "valid-session" {
		return nil
	}
	delete(f.sessions, rawToken)
	return nil
}

func (f *fakeIdentity) AuthenticateSession(_ context.Context, rawToken string) (domain.User, error) {
	if rawToken == "valid-session" {
		return f.user, nil
	}
	return domain.User{}, domain.ErrUnauthorized
}

func (f *fakeIdentity) ResolveAPIKey(_ context.Context, rawKey string) (domain.APIKeyPrincipal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if principal, ok := f.principals[rawKey]; ok {
		return principal, nil
	}
	return domain.APIKeyPrincipal{}, domain.ErrUnauthorized
}

func (f *fakeIdentity) ProjectByID(_ context.Context, projectID string) (domain.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	project, ok := f.projects[projectID]
	if !ok {
		return domain.Project{}, domain.ErrNotFound
	}
	return project, nil
}

func (f *fakeIdentity) ProjectAccess(_ context.Context, _ string, projectID string) (domain.Project, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	project, ok := f.projects[projectID]
	if !ok {
		return domain.Project{}, "", domain.ErrNotFound
	}
	return project, project.Role, nil
}

func (f *fakeIdentity) ListProjects(_ context.Context, _ string) ([]domain.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Project, 0, len(f.projects))
	for _, p := range f.projects {
		out = append(out, p)
	}
	return out, nil
}

func (f *fakeIdentity) ListMemberships(_ context.Context, _ string) ([]domain.Membership, error) {
	return []domain.Membership{{TenantID: f.tenant.ID, TenantName: f.tenant.Name, TenantSlug: f.tenant.Slug, Role: domain.RoleOwner}}, nil
}

func (f *fakeIdentity) CreateProject(_ context.Context, _ string, tenantID, name, slug string, retention *int64) (domain.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if slug == "" {
		slug = strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	}
	project := domain.Project{
		ID:       "99999999-9999-9999-9999-99999999999" + string(rune('5'+len(f.projects))),
		TenantID: tenantID, TenantName: f.tenant.Name, Name: name, Slug: slug,
		RetentionSeconds: retention, Role: domain.RoleOwner, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	f.projects[project.ID] = project
	return project, nil
}

func (f *fakeIdentity) UpdateProject(_ context.Context, _ string, projectID string, update domain.ProjectUpdate) (domain.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	project, ok := f.projects[projectID]
	if !ok {
		return domain.Project{}, domain.ErrNotFound
	}
	if update.Name != nil {
		project.Name = *update.Name
	}
	if update.Slug != nil {
		project.Slug = *update.Slug
	}
	if update.RetentionSet {
		project.RetentionSeconds = update.RetentionSeconds
	}
	f.projects[projectID] = project
	return project, nil
}

func (f *fakeIdentity) CreateAPIKey(_ context.Context, _ string, projectID, name string, scopes []string) (domain.APIKey, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.projects[projectID]; !ok {
		return domain.APIKey{}, "", domain.ErrNotFound
	}
	normalized, err := domain.NormalizeScopes(scopes)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	key := domain.APIKey{
		ID: "key-" + name, ProjectID: projectID, Name: name, KeyPrefix: "abcdef0123456789",
		Scopes: normalized, CreatedAt: time.Now().UTC(),
	}
	f.keys[projectID] = append(f.keys[projectID], key)
	raw := "trc_abcdef0123456789_" + strings.Repeat("s", 43)
	f.rawKeys[key.ID] = raw
	return key, raw, nil
}

func (f *fakeIdentity) ListAPIKeys(_ context.Context, _ string, projectID string) ([]domain.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.projects[projectID]; !ok {
		return nil, domain.ErrNotFound
	}
	return f.keys[projectID], nil
}

func (f *fakeIdentity) RevokeAPIKey(_ context.Context, _ string, projectID, keyID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := f.keys[projectID]
	for i := range keys {
		if keys[i].ID == keyID {
			now := time.Now().UTC()
			keys[i].RevokedAt = &now
			f.keys[projectID] = keys
			return nil
		}
	}
	return domain.ErrNotFound
}

func newV2Server(t *testing.T, identity httpapi.Identity, authEnabled bool, opts ...httpapi.Option) (*harness, *memory.Store, time.Time) {
	t.Helper()
	base := time.Unix(1_700_000_000, 0).UTC()
	clock := &fakeClock{now: base}
	store := memory.NewStore(4)
	service := app.NewService(store, clock)
	retention := int64(3600)
	project := domain.Project{
		ID: domain.DefaultProjectID, TenantID: domain.DefaultTenantID, Name: "Default", Slug: "default",
		RetentionSeconds: &retention, Role: domain.RoleOwner,
	}
	baseOpts := []httpapi.Option{
		httpapi.WithLogger(discardLogger),
		httpapi.WithDefaultProject(project),
		httpapi.WithAuth(authEnabled, identity),
		httpapi.WithMetrics(httpapi.NewMetrics()),
		httpapi.WithVersion("test-version"),
	}
	handler := httpapi.NewHandler(service, append(baseOpts, opts...)...)
	return &harness{handler: handler, store: store, clock: clock, service: service, base: base, window: time.Hour}, store, base
}

func (h *harness) doReq(method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, target, reader)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func TestAuthScopesProjectIsolationAndPlatformEndpoints(t *testing.T) {
	identity := newFakeIdentity()
	h, _, base := newV2Server(t, identity, true)

	spanBody := batchBody(spanPayload(traceID(1), spanID(1), "", "checkout", "place_order", base.UnixNano(), base.Add(time.Second).UnixNano(), domain.StatusOK))

	// Missing or insufficient credentials are rejected.
	if rec := h.doReq(http.MethodPost, "/spans", spanBody, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ingest = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doReq(http.MethodPost, "/spans", spanBody, map[string]string{"X-API-Key": "p1-read"}); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only ingest = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doReq(http.MethodPost, "/spans", spanBody, map[string]string{"Authorization": "Bearer p1-ingest-read"}); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest with bearer key = %d %s", rec.Code, rec.Body.String())
	}

	// Read keys are scoped to their own project.
	rec := h.doReq(http.MethodGet, "/traces", "", map[string]string{"X-API-Key": "p1-read"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), traceID(1)) {
		t.Fatalf("p1 list = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.doReq(http.MethodGet, "/traces", "", map[string]string{"X-API-Key": "p2-read"})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), traceID(1)) {
		t.Fatalf("p2 list leaked p1 trace = %d %s", rec.Code, rec.Body.String())
	}
	// A key for p1 cannot read the p2 path.
	rec = h.doReq(http.MethodGet, "/api/v1/projects/"+identity.projects["99999999-9999-9999-9999-999999999994"].ID+"/traces", "", map[string]string{"X-API-Key": "p1-read"})
	assertErrorResponse(t, rec, http.StatusForbidden)
	// Ingest-only keys cannot read.
	rec = h.doReq(http.MethodGet, "/api/v1/projects/"+identity.projects["99999999-9999-9999-9999-999999999993"].ID+"/traces", "", map[string]string{"X-API-Key": "nope"})
	assertErrorResponse(t, rec, http.StatusUnauthorized)

	// Login/session flow.
	loginBody, _ := json.Marshal(map[string]string{"email": "owner@example.com", "password": "password123"})
	rec = h.doReq(http.MethodPost, "/api/v1/auth/login", string(loginBody), map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]
	if cookie.Name != "traced_session" || cookie.Value != "valid-session" || !cookie.HttpOnly {
		t.Fatalf("session cookie = %+v", cookie)
	}
	wrongLogin, _ := json.Marshal(map[string]string{"email": "owner@example.com", "password": "wrong"})
	if rec := h.doReq(http.MethodPost, "/api/v1/auth/login", string(wrongLogin), map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong login = %d", rec.Code)
	}

	authHeaders := map[string]string{"Cookie": "traced_session=valid-session"}
	rec = h.doReq(http.MethodGet, "/api/v1/auth/me", "", authHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth_enabled":true`) || !strings.Contains(rec.Body.String(), "owner@example.com") {
		t.Fatalf("me = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.doReq(http.MethodGet, "/api/v1/projects", "", authHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"slug":"one"`) {
		t.Fatalf("projects = %d %s", rec.Code, rec.Body.String())
	}
	// Session can call the v1 list using the project header.
	rec = h.doReq(http.MethodGet, "/traces", "", map[string]string{
		"Cookie": "traced_session=valid-session", "X-Traced-Project": "99999999-9999-9999-9999-999999999993",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), traceID(1)) {
		t.Fatalf("session v1 list = %d %s", rec.Code, rec.Body.String())
	}
	// Session without project header sees multiple projects, so v1 requires the header.
	if rec := h.doReq(http.MethodGet, "/traces", "", authHeaders); rec.Code != http.StatusBadRequest {
		t.Fatalf("ambiguous v1 list = %d %s", rec.Code, rec.Body.String())
	}

	// Create/update project and key lifecycle.
	createProjectBody := `{"tenant_id":"99999999-9999-9999-9999-999999999991","name":"New Service","retention_seconds":60}`
	rec = h.doReq(http.MethodPost, "/api/v1/projects", createProjectBody, mergeHeaders(authHeaders, map[string]string{"Content-Type": "application/json"}))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"slug":"new-service"`) || !strings.Contains(rec.Body.String(), `"retention_seconds":60`) {
		t.Fatalf("create project = %d %s", rec.Code, rec.Body.String())
	}
	var createdProject struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdProject); err != nil || createdProject.ID == "" {
		t.Fatalf("decode created project: %v %s", err, rec.Body.String())
	}
	rec = h.doReq(http.MethodPatch, "/api/v1/projects/"+createdProject.ID, `{"retention_seconds":null}`, mergeHeaders(authHeaders, map[string]string{"Content-Type": "application/json"}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"retention_seconds":null`) {
		t.Fatalf("update project = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.doReq(http.MethodPatch, "/api/v1/projects/"+createdProject.ID, `{}`, mergeHeaders(authHeaders, map[string]string{"Content-Type": "application/json"})); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty project patch = %d", rec.Code)
	}
	rec = h.doReq(http.MethodPost, "/api/v1/projects/"+createdProject.ID+"/api-keys", `{"name":"ci","scopes":["ingest","read"]}`, mergeHeaders(authHeaders, map[string]string{"Content-Type": "application/json"}))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"key":"trc_`) {
		t.Fatalf("create key = %d %s", rec.Code, rec.Body.String())
	}
	var keyResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keyResp); err != nil || keyResp.ID == "" {
		t.Fatalf("decode key: %v %s", err, rec.Body.String())
	}
	rec = h.doReq(http.MethodGet, "/api/v1/projects/"+createdProject.ID+"/api-keys", "", authHeaders)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"ci"`) || strings.Contains(rec.Body.String(), `"key":"trc_`) {
		t.Fatalf("list keys = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.doReq(http.MethodDelete, "/api/v1/projects/"+createdProject.ID+"/api-keys/"+keyResp.ID, "", authHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke key = %d %s", rec.Code, rec.Body.String())
	}

	// Meta and logout.
	rec = h.doReq(http.MethodGet, "/api/v1/meta", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth_enabled":true`) || !strings.Contains(rec.Body.String(), `"version":"test-version"`) {
		t.Fatalf("meta = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.doReq(http.MethodPost, "/api/v1/auth/logout", "", authHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d", rec.Code)
	}
}

func mergeHeaders(a, b map[string]string) map[string]string {
	out := make(map[string]string, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func TestAuthDisabledCompatibilityMode(t *testing.T) {
	h, _, base := newV2Server(t, nil, false)

	spanBody := batchBody(spanPayload(traceID(1), spanID(1), "", "checkout", "place_order", base.UnixNano(), base.Add(time.Second).UnixNano(), domain.StatusOK))
	if rec := h.do(http.MethodPost, "/spans", spanBody); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest = %d %s", rec.Code, rec.Body.String())
	}
	rec := h.do(http.MethodGet, "/api/v1/meta", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth_enabled":false`) {
		t.Fatalf("meta = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodGet, "/api/v1/projects", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), domain.DefaultProjectID) {
		t.Fatalf("projects = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodPost, "/api/v1/projects", `{"tenant_id":"x","name":"Nope"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create project in compat mode = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/api/v1/auth/login", `{"email":"a@b.co","password":"password123"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("login in compat mode = %d", rec.Code)
	}
	rec = h.do(http.MethodGet, "/api/v1/projects/"+domain.DefaultProjectID+"/traces", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), traceID(1)) {
		t.Fatalf("v2 list compat = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/api/v1/projects/00000000-0000-0000-0000-000000000099/traces", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown project compat = %d", rec.Code)
	}
	rec = h.do(http.MethodGet, "/api/v1/projects/"+domain.DefaultProjectID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Default"`) {
		t.Fatalf("get default project = %d %s", rec.Code, rec.Body.String())
	}
}

func otlpRequest(serviceName, traceHex string, spans ...*tracepb.Span) *collectortrace.ExportTraceServiceRequest {
	return &collectortrace.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{
				Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: serviceName}},
			}}},
			ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
		}},
	}
}

func TestOTLPIngestJSONGzipAndProtobuf(t *testing.T) {
	h, _, base := newV2Server(t, nil, false)
	start := base.UnixNano()
	end := base.Add(250 * time.Millisecond).UnixNano()
	traceHex := "4bf92f3577b34da6a3ce929d0e0e4736"
	rootHex := "00f067aa0ba902b7"

	// OTLP JSON with hex IDs, gzip, attribute conversion and error status.
	jsonPayload := map[string]any{
		"resourceSpans": []any{map[string]any{
			"resource": map[string]any{"attributes": []any{
				map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "checkout-json"}},
			}},
			"scopeSpans": []any{map[string]any{
				"spans": []any{map[string]any{
					"traceId":           traceHex,
					"spanId":            rootHex,
					"name":              "POST /orders",
					"kind":              2,
					"startTimeUnixNano": json.Number(strings.TrimSpace(formatInt(start))),
					"endTimeUnixNano":   json.Number(strings.TrimSpace(formatInt(end))),
					"status":            map[string]any{"code": 2},
					"attributes": []any{
						map[string]any{"key": "http.method", "value": map[string]any{"stringValue": "POST"}},
						map[string]any{"key": "http.status_code", "value": map[string]any{"intValue": "201"}},
						map[string]any{"key": "retry", "value": map[string]any{"boolValue": true}},
						map[string]any{"key": "items", "value": map[string]any{"arrayValue": map[string]any{"values": []any{
							map[string]any{"stringValue": "a"}, map[string]any{"intValue": "2"},
						}}}},
					},
				}},
			}},
		}},
	}
	rawJSON, err := json.Marshal(jsonPayload)
	if err != nil {
		t.Fatalf("marshal OTLP JSON: %v", err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(rawJSON)
	_ = zw.Close()

	req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(gz.Bytes()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("OTLP JSON ingest = %d %q", rec.Code, rec.Body.String())
	}

	rec = h.do(http.MethodGet, "/api/v1/projects/"+domain.DefaultProjectID+"/traces/"+traceHex, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail after OTLP JSON = %d %s", rec.Code, rec.Body.String())
	}
	var detail traceDetailV2Body
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Spans) != 1 || detail.Spans[0].Service != "checkout-json" || detail.Spans[0].Operation != "POST /orders" || detail.Spans[0].Status != domain.StatusError {
		t.Fatalf("OTLP JSON span = %+v", detail)
	}
	if detail.Spans[0].Tags["http.method"] != "POST" || detail.Spans[0].Tags["http.status_code"] != "201" || detail.Spans[0].Tags["retry"] != "true" || detail.Spans[0].Tags["items"] != `["a","2"]` {
		t.Fatalf("OTLP JSON tags = %+v", detail.Spans[0].Tags)
	}
	list := getListV2(t, h, "/api/v1/projects/"+domain.DefaultProjectID+"/traces")
	if list.Total != 1 || list.Traces[0].RootService != "checkout-json" || list.Traces[0].DurationMs != 250 || list.Traces[0].Status != domain.StatusError {
		t.Fatalf("OTLP JSON summary = %+v", list)
	}

	// OTLP protobuf ingestion with child span and parent ID.
	traceHex2 := "5bf92f3577b34da6a3ce929d0e0e4737"
	parentHex2 := "11f067aa0ba902b7"
	childHex2 := "22f067aa0ba902b7"
	rootByteID := mustHexBytes(t, traceHex2)
	rootSpanID := mustHexBytes(t, parentHex2)
	childSpanID := mustHexBytes(t, childHex2)
	pbReq := otlpRequest("billing-proto", traceHex2,
		&tracepb.Span{
			TraceId: rootByteID, SpanId: rootSpanID, Name: "Charge", StartTimeUnixNano: uint64(start), EndTimeUnixNano: uint64(end),
			Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
			Attributes: []*commonpb.KeyValue{{
				Key: "amount", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 12.5}},
			}},
		},
		&tracepb.Span{
			TraceId: rootByteID, SpanId: childSpanID, ParentSpanId: rootSpanID, Name: "Call bank",
			StartTimeUnixNano: uint64(start + int64(10*time.Millisecond)), EndTimeUnixNano: uint64(end),
			Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
		},
	)
	encoded, err := proto.Marshal(pbReq)
	if err != nil {
		t.Fatalf("marshal OTLP protobuf: %v", err)
	}
	rec = h.doReq(http.MethodPost, "/v1/traces", string(encoded), map[string]string{"Content-Type": "application/x-protobuf"})
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("OTLP protobuf ingest = %d body=%d %s", rec.Code, rec.Body.Len(), rec.Body.String())
	}
	detailList := getListV2(t, h, "/api/v1/projects/"+domain.DefaultProjectID+"/traces")
	if detailList.Total != 2 || len(detailList.Traces) != 2 {
		t.Fatalf("OTLP protobuf list = %+v", detailList)
	}
	foundProto := false
	for _, summary := range detailList.Traces {
		if summary.TraceID == traceHex2 {
			foundProto = summary.RootService == "billing-proto" && summary.SpanCount == 2 && summary.RootOperation == "Charge"
		}
	}
	if !foundProto {
		t.Fatalf("OTLP protobuf trace summary missing: %+v", detailList)
	}
	rec = h.do(http.MethodGet, "/api/v1/projects/"+domain.DefaultProjectID+"/traces/"+traceHex2, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"amount":"12.5"`) || !strings.Contains(rec.Body.String(), `"parent_span_id":"`+parentHex2+`"`) {
		t.Fatalf("OTLP protobuf detail = %d %s", rec.Code, rec.Body.String())
	}

	// Content negotiation and malformed payloads.
	if rec := h.doReq(http.MethodPost, "/v1/traces", `{}`, map[string]string{"Content-Type": "text/plain"}); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported OTLP content type = %d", rec.Code)
	}
	if rec := h.doReq(http.MethodPost, "/v1/traces", "not-protobuf", map[string]string{"Content-Type": "application/x-protobuf"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed protobuf = %d", rec.Code)
	}
	badJSON := `{"resourceSpans":[{"scopeSpans":[{"spans":[{"traceId":"deadbeef","spanId":"00f067aa0ba902b7","startTimeUnixNano":"1","endTimeUnixNano":"2"}]}]}]}`
	if rec := h.doReq(http.MethodPost, "/v1/traces", badJSON, map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("short trace id = %d %s", rec.Code, rec.Body.String())
	}
	// All-or-nothing: one valid and one invalid span rejects the whole request.
	mixedJSON := `{"resourceSpans":[{"scopeSpans":[{"spans":[` +
		`{"traceId":"` + traceHex + `","spanId":"33f067aa0ba902b7","startTimeUnixNano":"` + formatInt(start) + `","endTimeUnixNano":"` + formatInt(end) + `"},` +
		`{"traceId":"bad","spanId":"44f067aa0ba902b7","startTimeUnixNano":"` + formatInt(start) + `","endTimeUnixNano":"` + formatInt(end) + `"}]}]}]}`
	if rec := h.doReq(http.MethodPost, "/v1/traces", mixedJSON, map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("mixed invalid OTLP = %d %s", rec.Code, rec.Body.String())
	}
	if _, total := getListV2Total(t, h, "/api/v1/projects/"+domain.DefaultProjectID+"/traces"); total != 2 {
		t.Fatalf("rejected OTLP request partially persisted: total=%d", total)
	}
}

func TestV2TracesFiltersCursorAndIncomplete(t *testing.T) {
	h, _, base := newV2Server(t, nil, false)

	root1 := spanPayload(traceID(1), spanID(1), "", "checkout", "place_order", base.UnixNano(), base.Add(100*time.Millisecond).UnixNano(), domain.StatusOK)
	root2 := spanPayload(traceID(2), spanID(2), "", "checkout", "cancel_order", base.Add(200*time.Millisecond).UnixNano(), base.Add(700*time.Millisecond).UnixNano(), domain.StatusError)
	root3 := spanPayload(traceID(3), spanID(3), "", "billing", "invoice", base.Add(300*time.Millisecond).UnixNano(), base.Add(350*time.Millisecond).UnixNano(), domain.StatusOK)
	orphan := spanPayload(traceID(4), spanID(4), spanID(3), "inventory", "orphan_child", base.Add(400*time.Millisecond).UnixNano(), base.Add(450*time.Millisecond).UnixNano(), domain.StatusOK)
	if rec := h.do(http.MethodPost, "/spans", batchBody(root1, root2, root3, orphan)); rec.Code != http.StatusAccepted {
		t.Fatalf("seed spans = %d %s", rec.Code, rec.Body.String())
	}
	path := "/api/v1/projects/" + domain.DefaultProjectID + "/traces"

	list := getListV2(t, h, path)
	if list.Total != 3 || len(list.Traces) != 3 {
		t.Fatalf("default v2 list = %+v", list)
	}
	if list.Traces[0].TraceID != traceID(3) || list.Traces[1].TraceID != traceID(2) || list.Traces[2].TraceID != traceID(1) {
		t.Fatalf("v2 order = %+v", list.Traces)
	}

	filtered := getListV2(t, h, path+"?service=checkout&status=error")
	if filtered.Total != 1 || filtered.Traces[0].TraceID != traceID(2) {
		t.Fatalf("service/status filter = %+v", filtered)
	}
	filtered = getListV2(t, h, path+"?min_duration_ms=500")
	if filtered.Total != 1 || filtered.Traces[0].TraceID != traceID(2) {
		t.Fatalf("min duration filter = %+v", filtered)
	}
	filtered = getListV2(t, h, path+"?include_incomplete=true")
	if filtered.Total != 4 || len(filtered.Traces) != 4 || !filtered.Traces[0].Incomplete || filtered.Traces[0].TraceID != traceID(4) {
		t.Fatalf("include incomplete = %+v", filtered)
	}
	if rec := h.do(http.MethodGet, path+"/"+traceID(4), ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"incomplete":true`) {
		t.Fatalf("v2 detail incomplete = %d %s", rec.Code, rec.Body.String())
	}
	// v1 endpoint hides incomplete traces and rejects 32-hex? It accepts 32-hex but not found if orphan.
	if rec := h.do(http.MethodGet, "/traces/"+traceID(4), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("v1 orphan detail = %d", rec.Code)
	}

	// Cursor pagination walks newest to oldest without duplicates.
	page1 := getListV2(t, h, path+"?limit=2")
	if page1.Total != 3 || len(page1.Traces) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 = %+v", page1)
	}
	page2 := getListV2(t, h, path+"?limit=2&cursor="+page1.NextCursor)
	if page2.Total != 3 || len(page2.Traces) != 1 || page2.Traces[0].TraceID != traceID(1) || page2.NextCursor != "" {
		t.Fatalf("page2 = %+v", page2)
	}
	if rec := h.do(http.MethodGet, path+"?cursor=bm90LWEtY3Vyc29y", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed cursor = %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, path+"?status=bogus", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d", rec.Code)
	}
}

func TestReadinessMetricsAndOTelIDLookup(t *testing.T) {
	readyErr := errors.New("db down")
	h, _, base := newV2Server(t, nil, false, httpapi.WithReadiness(func(context.Context) error { return readyErr }))

	if rec := h.do(http.MethodGet, "/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("health = %d", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/ready", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ready failing = %d %s", rec.Code, rec.Body.String())
	}
	readyErr = nil
	if rec := h.do(http.MethodGet, "/ready", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ready"`) {
		t.Fatalf("ready passing = %d %s", rec.Code, rec.Body.String())
	}

	// Native v1 endpoint accepts uppercase OTel hex IDs and returns lowercase detail.
	otelTrace := "4BF92F3577B34DA6A3CE929D0E0E4736"
	otelSpan := "00F067AA0BA902B7"
	rec := h.do(http.MethodPost, "/spans", batchBody(spanPayload(otelTrace, otelSpan, "", "svc", "op", base.UnixNano(), base.Add(time.Second).UnixNano(), domain.StatusOK)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("hex ingest = %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodGet, "/traces/"+otelTrace, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"trace_id":"`+strings.ToLower(otelTrace)+`"`) {
		t.Fatalf("hex detail = %d %s", rec.Code, rec.Body.String())
	}

	metrics := h.do(http.MethodGet, "/metrics", "")
	if metrics.Code != http.StatusOK || !strings.Contains(metrics.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics = %d %s", metrics.Code, metrics.Header().Get("Content-Type"))
	}
	body := metrics.Body.String()
	for _, want := range []string{
		"traced_http_requests_total",
		"traced_ingest_spans_total{result=\"accepted\"} 1",
		`traced_build_info{version="test-version"} 1`,
		`traced_http_requests_total{method="POST",status="202"}`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
}

type traceDetailV2Body struct {
	TraceID    string `json:"trace_id"`
	Incomplete bool   `json:"incomplete"`
	Spans      []struct {
		TraceID      string            `json:"trace_id"`
		SpanID       string            `json:"span_id"`
		ParentSpanID string            `json:"parent_span_id"`
		Service      string            `json:"service"`
		Operation    string            `json:"operation"`
		StartTime    int64             `json:"start_time"`
		EndTime      int64             `json:"end_time"`
		Status       string            `json:"status"`
		Tags         map[string]string `json:"tags"`
	} `json:"spans"`
}

type traceListV2Body struct {
	Traces []struct {
		TraceID       string `json:"trace_id"`
		RootService   string `json:"root_service"`
		RootOperation string `json:"root_operation"`
		SpanCount     int    `json:"span_count"`
		DurationMs    int64  `json:"duration_ms"`
		StartTime     int64  `json:"start_time"`
		Status        string `json:"status"`
		Incomplete    bool   `json:"incomplete"`
	} `json:"traces"`
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor"`
}

func getListV2(t *testing.T, h *harness, target string) traceListV2Body {
	t.Helper()
	rec := h.do(http.MethodGet, target, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", target, rec.Code, rec.Body.String())
	}
	var body traceListV2Body
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list body %s: %v", rec.Body.String(), err)
	}
	return body
}

func getListV2Total(t *testing.T, h *harness, target string) (traceListV2Body, int) {
	t.Helper()
	body := getListV2(t, h, target)
	return body, body.Total
}

func formatInt(v int64) string {
	return json.Number(strings.TrimSpace(jsonNumber(v))).String()
}

func jsonNumber(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func mustHexBytes(t *testing.T, hexText string) []byte {
	t.Helper()
	out := make([]byte, len(hexText)/2)
	for i := 0; i < len(out); i++ {
		hi := hexDigit(hexText[2*i])
		lo := hexDigit(hexText[2*i+1])
		out[i] = byte(hi<<4 | lo)
	}
	return out
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return 0
}
