package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"traced/internal/adapters/httpapi"
	"traced/internal/adapters/memory"
	"traced/internal/app"
	"traced/internal/domain"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

type harness struct {
	handler http.Handler
	store   *memory.Store
	clock   *fakeClock
	service *app.Service
	base    time.Time
	window  time.Duration
}

var discardLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

func newHarness(t *testing.T, window time.Duration) *harness {
	t.Helper()
	base := time.Unix(1_700_000_000, 0).UTC()
	clock := &fakeClock{now: base}
	store := memory.NewStore(4)
	service := app.NewService(store, clock)
	retention := int64(window / time.Second)
	project := domain.Project{
		ID:               domain.DefaultProjectID,
		TenantID:         domain.DefaultTenantID,
		Name:             "Default",
		Slug:             "default",
		RetentionSeconds: &retention,
		Role:             domain.RoleOwner,
	}
	handler := httpapi.NewHandler(service, httpapi.WithLogger(discardLogger), httpapi.WithDefaultProject(project))
	return &harness{handler: handler, store: store, clock: clock, service: service, base: base, window: window}
}

func (h *harness) do(method, target, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func traceID(n int) string {
	return fmt.Sprintf("11111111-1111-1111-1111-%012x", n)
}

func spanID(n int) string {
	return fmt.Sprintf("22222222-2222-2222-2222-%012x", n)
}

func msOffset(base time.Time, ms int64) int64 {
	return base.Add(time.Duration(ms) * time.Millisecond).UnixNano()
}

func spanPayload(trace, span, parent, service, operation string, start, end int64, status string) map[string]any {
	payload := map[string]any{
		"trace_id":   trace,
		"span_id":    span,
		"service":    service,
		"operation":  operation,
		"start_time": start,
		"end_time":   end,
		"status":     status,
	}
	if parent != "" {
		payload["parent_span_id"] = parent
	}
	return payload
}

func batchBody(spans ...map[string]any) string {
	items := make([]any, len(spans))
	for i := range spans {
		items[i] = spans[i]
	}
	data, err := json.Marshal(map[string]any{"spans": items})
	if err != nil {
		panic(err)
	}
	return string(data)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(data)
}

type summaryJSON struct {
	TraceID       string `json:"trace_id"`
	RootService   string `json:"root_service"`
	RootOperation string `json:"root_operation"`
	SpanCount     int    `json:"span_count"`
	DurationMs    int64  `json:"duration_ms"`
	StartTime     int64  `json:"start_time"`
	Status        string `json:"status"`
}

type listJSON struct {
	Traces []summaryJSON `json:"traces"`
	Total  int           `json:"total"`
}

type spanJSON struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id"`
	Service      string            `json:"service"`
	Operation    string            `json:"operation"`
	StartTime    int64             `json:"start_time"`
	EndTime      int64             `json:"end_time"`
	Status       string            `json:"status"`
	Tags         map[string]string `json:"tags"`
}

type detailJSON struct {
	TraceID string     `json:"trace_id"`
	Spans   []spanJSON `json:"spans"`
}

type errorJSON struct {
	Error string `json:"error"`
}

func assertErrorResponse(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d; want %d; body=%s", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q; want application/json", ct)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("CORS header = %q; want *", got)
	}
	var body errorJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body is not JSON: %v; body=%q", err, rec.Body.String())
	}
	if strings.TrimSpace(body.Error) == "" {
		t.Fatalf("empty error message; body=%q", rec.Body.String())
	}
}

func getList(t *testing.T, h *harness, target string) (listJSON, *httptest.ResponseRecorder) {
	t.Helper()
	rec := h.do(http.MethodGet, target, "")
	var list listJSON
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("decode list: %v; body=%s", err, rec.Body.String())
		}
	}
	return list, rec
}

func TestHealthAndCORS(t *testing.T) {
	h := newHarness(t, time.Minute)

	rec := h.do(http.MethodGet, "/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("health Content-Type = %q", ct)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("health missing CORS origin header")
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Status != "ok" {
		t.Fatalf("health body = %q, err=%v", rec.Body.String(), err)
	}

	preflight := httptest.NewRequest(http.MethodOptions, "/spans", nil)
	preflight.Header.Set("Origin", "http://localhost:8081")
	preflight.Header.Set("Access-Control-Request-Method", "POST")
	preflight.Header.Set("Access-Control-Request-Headers", "content-type")
	rec = httptest.NewRecorder()
	h.handler.ServeHTTP(rec, preflight)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d; want 204", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("preflight body should be empty, got %q", rec.Body.String())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Methods"), "POST") ||
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
		t.Fatalf("preflight headers = %v", rec.Header())
	}

	rec = h.do(http.MethodGet, "/no-such-route", "")
	assertErrorResponse(t, rec, http.StatusNotFound)

	rec = h.do(http.MethodPost, "/health", "{}")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method status = %d; want 405", rec.Code)
	}
}

func TestIngestOutOfOrderAndReadContract(t *testing.T) {
	h := newHarness(t, time.Minute)
	trace := traceID(1)
	rootID, childID := spanID(1), spanID(2)
	rootStart := msOffset(h.base, 0)
	rootEnd := msOffset(h.base, 150)
	childStart := msOffset(h.base, 20)
	childEnd := msOffset(h.base, 80)

	child := spanPayload(trace, childID, rootID, "payment", "authorise", childStart, childEnd, domain.StatusError)
	child["tags"] = map[string]string{"attempt": "1"}
	rec := h.do(http.MethodPost, "/spans", batchBody(child))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("child ingest status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.Status != "ok" {
		t.Fatalf("ingest body = %q err=%v", rec.Body.String(), err)
	}

	list, rec := getList(t, h, "/traces")
	if rec.Code != http.StatusOK || list.Total != 0 || list.Traces == nil || len(list.Traces) != 0 {
		t.Fatalf("rootless list: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodGet, "/traces/"+trace, "")
	assertErrorResponse(t, rec, http.StatusNotFound)

	root := spanPayload(trace, rootID, "", "checkout", "place_order", rootStart, rootEnd, domain.StatusOK)
	root["unknown_extra_field"] = "ignored"
	rec = h.do(http.MethodPost, "/spans", batchBody(root))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("root ingest status = %d; body=%s", rec.Code, rec.Body.String())
	}

	list, rec = getList(t, h, "/traces")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if list.Total != 1 || len(list.Traces) != 1 {
		t.Fatalf("list = %+v", list)
	}
	got := list.Traces[0]
	want := summaryJSON{
		TraceID:       trace,
		RootService:   "checkout",
		RootOperation: "place_order",
		SpanCount:     2,
		DurationMs:    150,
		StartTime:     rootStart,
		Status:        domain.StatusError,
	}
	if got != want {
		t.Fatalf("summary mismatch:\n got %+v\nwant %+v", got, want)
	}

	// Uppercase trace id is accepted and normalised.
	rec = h.do(http.MethodGet, "/traces/"+strings.ToUpper(trace), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("detail Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	var detailRaw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &detailRaw); err != nil {
		t.Fatalf("decode detail raw: %v", err)
	}
	var detail detailJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.TraceID != trace || len(detail.Spans) != 2 {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.Spans[0].SpanID != rootID || detail.Spans[0].Service != "checkout" || detail.Spans[0].ParentSpanID != "" {
		t.Fatalf("root detail = %+v", detail.Spans[0])
	}
	if detail.Spans[0].Tags != nil {
		t.Fatalf("root should have no tags, got %#v", detail.Spans[0].Tags)
	}
	// Root has no parent field at all (omitempty), not an empty string.
	rawSpans := detailRaw["spans"].([]any)
	rawRoot := rawSpans[0].(map[string]any)
	if _, exists := rawRoot["parent_span_id"]; exists {
		t.Fatalf("root span should omit parent_span_id: %v", rawRoot)
	}
	if detail.Spans[1].SpanID != childID || detail.Spans[1].ParentSpanID != rootID || detail.Spans[1].Status != domain.StatusError {
		t.Fatalf("child detail = %+v", detail.Spans[1])
	}
	if detail.Spans[1].Tags["attempt"] != "1" {
		t.Fatalf("child tags = %+v", detail.Spans[1].Tags)
	}
}

func TestValidSpanEdgeCasesAccepted(t *testing.T) {
	h := newHarness(t, time.Minute)

	// Root with empty-string parent, uppercase ids, child pointing at it, and unknown fields.
	traceA := traceID(1)
	rootA, childA := spanID(1), spanID(2)
	root := spanPayload(strings.ToUpper(traceA), strings.ToUpper(rootA), "", "checkout", "place_order", msOffset(h.base, 0), msOffset(h.base, 10), domain.StatusOK)
	request := map[string]any{"spans": []any{root}, "extra_top_level": true}
	rec := h.do(http.MethodPost, "/spans", mustJSON(t, request))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("empty parent root ingest = %d: %s", rec.Code, rec.Body.String())
	}
	child := spanPayload(strings.ToUpper(traceA), strings.ToUpper(childA), strings.ToUpper(rootA), "shipping", "create_label", msOffset(h.base, 1), msOffset(h.base, 5), domain.StatusOK)
	if rec := h.do(http.MethodPost, "/spans", batchBody(child)); rec.Code != http.StatusAccepted {
		t.Fatalf("uppercase child ingest = %d: %s", rec.Code, rec.Body.String())
	}

	// Null parent and null tags are treated as absent.
	traceB := traceID(2)
	rootB := spanPayload(traceB, spanID(3), "", "checkout", "place_order", msOffset(h.base, 0), msOffset(h.base, 10), domain.StatusOK)
	delete(rootB, "parent_span_id")
	rootB["parent_span_id"] = nil
	rootB["tags"] = nil
	if rec := h.do(http.MethodPost, "/spans", batchBody(rootB)); rec.Code != http.StatusAccepted {
		t.Fatalf("null parent ingest = %d: %s", rec.Code, rec.Body.String())
	}

	list, rec := getList(t, h, "/traces")
	if rec.Code != http.StatusOK || list.Total != 2 || len(list.Traces) != 2 {
		t.Fatalf("list after edge cases = %s", rec.Body.String())
	}
	detailRec := h.do(http.MethodGet, "/traces/"+traceA, "")
	if detailRec.Code != http.StatusOK {
		t.Fatalf("detail A = %d: %s", detailRec.Code, detailRec.Body.String())
	}
	var detail detailJSON
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Spans) != 2 || detail.Spans[0].ParentSpanID != "" || detail.Spans[1].ParentSpanID != rootA {
		t.Fatalf("edge detail = %+v", detail)
	}
	if detailRec := h.do(http.MethodGet, "/traces/"+traceB, ""); detailRec.Code != http.StatusOK {
		t.Fatalf("detail B = %d: %s", detailRec.Code, detailRec.Body.String())
	}
}

func TestStaleIngestBoundaryAndReadCutoff(t *testing.T) {
	h := newHarness(t, time.Minute)
	cutoff := h.base.Add(-time.Minute)
	staleTrace := traceID(1)
	freshTrace := traceID(2)
	stale := spanPayload(staleTrace, spanID(1), "", "checkout", "place_order", cutoff.Add(-time.Nanosecond).UnixNano(), cutoff.UnixNano(), domain.StatusOK)
	fresh := spanPayload(freshTrace, spanID(2), "", "checkout", "place_order", cutoff.UnixNano(), cutoff.Add(time.Second).UnixNano(), domain.StatusOK)

	rec := h.do(http.MethodPost, "/spans", batchBody(stale, fresh))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stale/fresh ingest status = %d; body=%s", rec.Code, rec.Body.String())
	}
	list, _ := getList(t, h, "/traces")
	if list.Total != 1 || len(list.Traces) != 1 || list.Traces[0].TraceID != freshTrace {
		t.Fatalf("fresh boundary list = %+v", list)
	}
	if rec := h.do(http.MethodGet, "/traces/"+staleTrace, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stale detail status = %d; want 404", rec.Code)
	}

	// Move past the fresh trace's root start + window. Query-time cutoff hides it even though
	// the background evictor has not run in this unit test.
	h.clock.Set(cutoff.Add(time.Second + time.Minute + time.Nanosecond))
	list, rec = getList(t, h, "/traces")
	if rec.Code != http.StatusOK || list.Total != 0 || len(list.Traces) != 0 {
		t.Fatalf("post-expiry list = %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"traces":[]`) {
		t.Fatalf("empty traces must encode as [], got %s", rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/traces/"+freshTrace, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expired detail status = %d; want 404", rec.Code)
	}
}

func TestValidationErrorsLeaveStoreUnchanged(t *testing.T) {
	h := newHarness(t, time.Minute)

	validSpan := func() map[string]any {
		return spanPayload(traceID(99), spanID(99), "", "checkout", "place_order", msOffset(h.base, 0), msOffset(h.base, 100), domain.StatusOK)
	}
	wrap := func(spans ...map[string]any) string { return batchBody(spans...) }
	validRequest := func() map[string]any { return map[string]any{"spans": []any{validSpan()}} }

	requiredFields := []string{"trace_id", "span_id", "service", "operation", "start_time", "end_time", "status"}
	cases := []struct {
		name string
		body string
	}{
		{"empty body", ""},
		{"malformed json", "{"},
		{"null body", "null"},
		{"missing spans", "{}"},
		{"null spans", `{"spans":null}`},
		{"empty spans", `{"spans":[]}`},
		{"spans wrong type", `{"spans":{}}`},
		{"top-level array", `[]`},
		{"trailing json", wrap(validSpan()) + `{}`},
	}
	for _, field := range requiredFields {
		span := validSpan()
		delete(span, field)
		cases = append(cases, struct {
			name string
			body string
		}{"missing " + field, wrap(span)})
	}
	for _, field := range []string{"trace_id", "span_id", "service", "operation", "start_time", "end_time", "status"} {
		span := validSpan()
		span[field] = nil
		cases = append(cases, struct {
			name string
			body string
		}{"null " + field, wrap(span)})
	}

	mutations := []struct {
		name  string
		apply func(map[string]any)
	}{
		{"bad trace uuid", func(s map[string]any) { s["trace_id"] = "not-a-uuid" }},
		{"bad span uuid", func(s map[string]any) { s["span_id"] = "123" }},
		{"bad parent uuid", func(s map[string]any) { s["parent_span_id"] = "nope" }},
		{"end before start", func(s map[string]any) { s["end_time"] = msOffset(h.base, -1) }},
		{"bad status", func(s map[string]any) { s["status"] = "ERROR" }},
		{"service too long", func(s map[string]any) { s["service"] = strings.Repeat("a", domain.MaxStringLength+1) }},
		{"operation too long", func(s map[string]any) { s["operation"] = strings.Repeat("a", domain.MaxStringLength+1) }},
		{"start time wrong type", func(s map[string]any) { s["start_time"] = "123" }},
		{"tags wrong value type", func(s map[string]any) { s["tags"] = map[string]any{"k": 1} }},
		{"too many tags", func(s map[string]any) {
			tags := make(map[string]string, domain.MaxTags+1)
			for i := 0; i < domain.MaxTags+1; i++ {
				tags[fmt.Sprintf("k%d", i)] = "v"
			}
			s["tags"] = tags
		}},
		{"tag value too long", func(s map[string]any) {
			s["tags"] = map[string]string{"k": strings.Repeat("a", domain.MaxTagValueLen+1)}
		}},
	}
	for _, mutation := range mutations {
		span := validSpan()
		mutation.apply(span)
		cases = append(cases, struct {
			name string
			body string
		}{mutation.name, wrap(span)})
	}

	// Mixed batch: a valid span before the invalid one must not be stored.
	badSpan := validSpan()
	badSpan["status"] = "bad"
	badSpan["span_id"] = spanID(100)
	cases = append(cases, struct {
		name string
		body string
	}{"mixed valid then invalid", wrap(validSpan(), badSpan)}, struct {
		name string
		body string
	}{"too many spans", func() string {
		items := make([]any, domain.MaxBatchSize+1)
		for i := range items {
			items[i] = validSpan()
		}
		return mustJSON(t, map[string]any{"spans": items})
	}()})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.do(http.MethodPost, "/spans", tc.body)
			assertErrorResponse(t, rec, http.StatusBadRequest)
		})
	}

	list, rec := getList(t, h, "/traces")
	if rec.Code != http.StatusOK || list.Total != 0 {
		t.Fatalf("invalid requests mutated storage: %s", rec.Body.String())
	}

	// Sanity: the same valid span is accepted once the bad field is fixed.
	if rec := h.do(http.MethodPost, "/spans", mustJSON(t, validRequest())); rec.Code != http.StatusAccepted {
		t.Fatalf("valid request after failures: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBatchSizeLimits(t *testing.T) {
	h := newHarness(t, time.Hour)
	trace := traceID(1)
	rootID := spanID(1)
	rootStart, rootEnd := msOffset(h.base, 0), msOffset(h.base, 100)

	items := make([]any, 0, domain.MaxBatchSize)
	items = append(items, spanPayload(trace, rootID, "", "checkout", "place_order", rootStart, rootEnd, domain.StatusOK))
	for i := 1; i < domain.MaxBatchSize; i++ {
		items = append(items, spanPayload(trace, spanID(1000+i), rootID, "inventory", "reserve_stock", msOffset(h.base, 1), msOffset(h.base, 10), domain.StatusOK))
	}
	rec := h.do(http.MethodPost, "/spans", mustJSON(t, map[string]any{"spans": items}))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("500-span batch status = %d; body=%s", rec.Code, rec.Body.String())
	}

	// One more span exceeds the limit and must not change the stored trace.
	over := make([]any, 0, domain.MaxBatchSize+1)
	over = append(over, items...)
	over = append(over, spanPayload(trace, spanID(9999), rootID, "shipping", "create_label", msOffset(h.base, 2), msOffset(h.base, 5), domain.StatusOK))
	rec = h.do(http.MethodPost, "/spans", mustJSON(t, map[string]any{"spans": over}))
	assertErrorResponse(t, rec, http.StatusBadRequest)

	rec = h.do(http.MethodGet, "/traces/"+trace, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var detail detailJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Spans) != domain.MaxBatchSize {
		t.Fatalf("span count = %d; want %d", len(detail.Spans), domain.MaxBatchSize)
	}
}

func TestQueryValidationAndFiltering(t *testing.T) {
	h := newHarness(t, time.Hour)
	// Three rooted traces at 0ms, 100ms, 200ms.
	starts := []int64{0, 100, 200}
	for i, offset := range starts {
		trace := traceID(i + 1)
		root := spanPayload(trace, spanID(i+1), "", "svc", "op", msOffset(h.base, offset), msOffset(h.base, offset+10), domain.StatusOK)
		if rec := h.do(http.MethodPost, "/spans", batchBody(root)); rec.Code != http.StatusAccepted {
			t.Fatalf("seed %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}

	invalid := []string{
		"/traces?limit=0",
		"/traces?limit=-1",
		"/traces?limit=1001",
		"/traces?limit=abc",
		"/traces?limit=",
		"/traces?limit=1&limit=2",
		"/traces?after=-1",
		"/traces?after=abc",
		"/traces?after=",
		"/traces?before=-1",
		"/traces?before=abc",
		"/traces?before=",
		"/traces?after=100&before=100",
		"/traces?after=200&before=100",
		"/traces?after=1&after=2",
	}
	for _, target := range invalid {
		t.Run("invalid "+target, func(t *testing.T) {
			rec := h.do(http.MethodGet, target, "")
			assertErrorResponse(t, rec, http.StatusBadRequest)
		})
	}

	list, rec := getList(t, h, "/traces?limit=20")
	if rec.Code != http.StatusOK || list.Total != 3 || len(list.Traces) != 3 {
		t.Fatalf("all: %s", rec.Body.String())
	}
	for i, wantTrace := range []string{traceID(3), traceID(2), traceID(1)} {
		if list.Traces[i].TraceID != wantTrace {
			t.Fatalf("order[%d]=%s; want %s", i, list.Traces[i].TraceID, wantTrace)
		}
	}

	list, _ = getList(t, h, "/traces?limit=1")
	if list.Total != 3 || len(list.Traces) != 1 || list.Traces[0].TraceID != traceID(3) {
		t.Fatalf("limit=1: %+v", list)
	}
	list, _ = getList(t, h, "/traces?limit=1000&unknown=ignored")
	if list.Total != 3 || len(list.Traces) != 3 {
		t.Fatalf("limit=1000 with unknown param: %+v", list)
	}

	afterInclusive := msOffset(h.base, 100)
	list, _ = getList(t, h, fmt.Sprintf("/traces?after=%d", afterInclusive))
	if list.Total != 2 || len(list.Traces) != 2 || list.Traces[1].TraceID != traceID(2) {
		t.Fatalf("after inclusive: %+v", list)
	}
	beforeExclusive := msOffset(h.base, 200)
	list, _ = getList(t, h, fmt.Sprintf("/traces?before=%d", beforeExclusive))
	if list.Total != 2 || len(list.Traces) != 2 || list.Traces[1].TraceID != traceID(1) {
		t.Fatalf("before exclusive: %+v", list)
	}
	list, _ = getList(t, h, fmt.Sprintf("/traces?after=%d&before=%d", msOffset(h.base, 100), msOffset(h.base, 200)))
	if list.Total != 1 || len(list.Traces) != 1 || list.Traces[0].TraceID != traceID(2) {
		t.Fatalf("after+before range: %+v", list)
	}
	list, rec = getList(t, h, fmt.Sprintf("/traces?after=%d", msOffset(h.base, 1000)))
	if rec.Code != http.StatusOK || list.Total != 0 || len(list.Traces) != 0 {
		t.Fatalf("empty range: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"traces":[]`) {
		t.Fatalf("empty range should encode traces as [], got %s", rec.Body.String())
	}
}

func TestDetailValidationAndVisibility(t *testing.T) {
	h := newHarness(t, time.Minute)
	trace := traceID(1)
	root := spanPayload(trace, spanID(1), "", "checkout", "place_order", msOffset(h.base, 0), msOffset(h.base, 100), domain.StatusOK)
	if rec := h.do(http.MethodPost, "/spans", batchBody(root)); rec.Code != http.StatusAccepted {
		t.Fatalf("seed root: %d %s", rec.Code, rec.Body.String())
	}
	orphanTrace := traceID(2)
	orphan := spanPayload(orphanTrace, spanID(2), spanID(1), "inventory", "reserve_stock", msOffset(h.base, 10), msOffset(h.base, 20), domain.StatusOK)
	if rec := h.do(http.MethodPost, "/spans", batchBody(orphan)); rec.Code != http.StatusAccepted {
		t.Fatalf("seed orphan: %d %s", rec.Code, rec.Body.String())
	}

	for _, bad := range []string{"not-a-uuid", "123", "11111111-1111-1111-1111-00000000000z"} {
		rec := h.do(http.MethodGet, "/traces/"+bad, "")
		assertErrorResponse(t, rec, http.StatusBadRequest)
	}
	for _, missing := range []string{traceID(999), orphanTrace, trace + "/extra"} {
		rec := h.do(http.MethodGet, "/traces/"+missing, "")
		assertErrorResponse(t, rec, http.StatusNotFound)
	}

	rec := h.do(http.MethodGet, "/traces/"+strings.ToUpper(trace), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("uppercase detail status = %d; body=%s", rec.Code, rec.Body.String())
	}

	// After advancing beyond the window, detail disappears without explicit eviction.
	h.clock.Set(h.base.Add(time.Minute + time.Nanosecond))
	rec = h.do(http.MethodGet, "/traces/"+trace, "")
	assertErrorResponse(t, rec, http.StatusNotFound)
}

func TestBodyLimit(t *testing.T) {
	base := time.Unix(1_700_000_000, 0).UTC()
	clock := &fakeClock{now: base}
	store := memory.NewStore(2)
	service := app.NewService(store, clock)
	retention := int64(time.Minute / time.Second)
	project := domain.Project{ID: domain.DefaultProjectID, TenantID: domain.DefaultTenantID, Name: "Default", Slug: "default", RetentionSeconds: &retention, Role: domain.RoleOwner}
	handler := httpapi.NewHandler(service, httpapi.WithLogger(discardLogger), httpapi.WithMaxBodyBytes(256), httpapi.WithDefaultProject(project))
	h := &harness{handler: handler, store: store, clock: clock, service: service, base: base, window: time.Minute}

	span := spanPayload(traceID(1), spanID(1), "", "checkout", "place_order", base.UnixNano(), base.Add(time.Second).UnixNano(), domain.StatusOK)
	span["tags"] = map[string]string{"padding": strings.Repeat("x", 400)}
	rec := h.do(http.MethodPost, "/spans", batchBody(span))
	assertErrorResponse(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "too large") {
		t.Fatalf("expected too-large message, got %s", rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("health after oversized body = %d", rec.Code)
	}
	list, _ := getList(t, h, "/traces")
	if list.Total != 0 {
		t.Fatalf("oversized request was stored: %+v", list)
	}
}

type errorService struct {
	ingestErr error
	listErr   error
	getErr    error
	panicList bool
}

func (s errorService) Ingest(context.Context, domain.Project, []domain.Span) (domain.IngestResult, error) {
	return domain.IngestResult{}, s.ingestErr
}

func (s errorService) ListTraces(context.Context, domain.Project, domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if s.panicList {
		panic("boom")
	}
	return nil, 0, s.listErr
}

func (s errorService) GetTrace(context.Context, domain.Project, string, bool) (domain.TraceDetail, error) {
	return domain.TraceDetail{}, s.getErr
}

func TestInternalErrorsAndPanicRecovery(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	span := spanPayload(traceID(1), spanID(1), "", "checkout", "place_order", base.UnixNano(), base.Add(time.Second).UnixNano(), domain.StatusOK)
	validBody := batchBody(span)

	t.Run("service errors become 500 JSON", func(t *testing.T) {
		handler := httpapi.NewHandler(errorService{
			ingestErr: errors.New("disk on fire"),
			listErr:   errors.New("disk on fire"),
			getErr:    errors.New("disk on fire"),
		}, httpapi.WithLogger(discardLogger))
		h := &harness{handler: handler}
		for _, tc := range []struct{ method, target, body string }{
			{http.MethodPost, "/spans", validBody},
			{http.MethodGet, "/traces", ""},
			{http.MethodGet, "/traces/" + traceID(1), ""},
		} {
			rec := h.do(tc.method, tc.target, tc.body)
			assertErrorResponse(t, rec, http.StatusInternalServerError)
			if strings.Contains(rec.Body.String(), "disk on fire") {
				t.Fatalf("internal error leaked to client: %s", rec.Body.String())
			}
		}
	})

	t.Run("panic becomes 500 and server keeps serving", func(t *testing.T) {
		handler := httpapi.NewHandler(errorService{panicList: true, ingestErr: errors.New("x")}, httpapi.WithLogger(discardLogger))
		h := &harness{handler: handler}
		rec := h.do(http.MethodGet, "/traces", "")
		assertErrorResponse(t, rec, http.StatusInternalServerError)
		if strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("panic value leaked to client: %s", rec.Body.String())
		}
		if rec := h.do(http.MethodGet, "/health", ""); rec.Code != http.StatusOK {
			t.Fatalf("health after panic = %d", rec.Code)
		}
	})
}
