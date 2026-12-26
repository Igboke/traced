package postgres_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	postgresadapter "traced/internal/adapters/postgres"
	"traced/internal/adapters/system"
	"traced/internal/app"
	"traced/internal/domain"
)

func openTestStore(t *testing.T) (*postgresadapter.Store, context.Context) {
	t.Helper()
	url := strings.TrimSpace(os.Getenv("TRACED_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("TRACED_TEST_DATABASE_URL is not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	pool, err := postgresadapter.ParsePool(ctx, url, 4, 1)
	if err != nil {
		t.Fatalf("ParsePool: %v", err)
	}
	store := postgresadapter.New(pool)
	t.Cleanup(store.Close)
	if _, err := postgresadapter.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE tenants, users, tenant_memberships, projects, api_keys, sessions, traces, spans CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return store, ctx
}

func span(traceID, spanID, parentID, service, operation string, start time.Time, duration time.Duration, status string) domain.Span {
	return domain.Span{
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentID,
		Service:      service,
		Operation:    operation,
		StartTime:    start.UnixNano(),
		EndTime:      start.Add(duration).UnixNano(),
		Status:       status,
	}
}

func ms(value int64) int64 { return value * int64(time.Millisecond) }

func TestPostgresTraceRepository(t *testing.T) {
	store, ctx := openTestStore(t)
	pool := store.Pool()

	if _, err := postgresadapter.Migrate(ctx, pool); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	version, err := postgresadapter.CurrentVersion(ctx, pool)
	if err != nil || version < 1 {
		t.Fatalf("CurrentVersion = %d, %v", version, err)
	}

	// Seed projects via the identity repository (retention tested separately below).
	now := time.Now().UTC()
	tenant := domain.Tenant{ID: "11111111-1111-1111-1111-111111111111", Name: "Acme", Slug: "acme", CreatedAt: now}
	if err := store.CreateTenant(ctx, tenant); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	p1 := domain.Project{ID: "22222222-2222-2222-2222-222222222221", TenantID: tenant.ID, Name: "One", Slug: "one", CreatedAt: now, UpdatedAt: now}
	p2 := domain.Project{ID: "22222222-2222-2222-2222-222222222222", TenantID: tenant.ID, Name: "Two", Slug: "two", CreatedAt: now, UpdatedAt: now}
	if err := store.CreateProject(ctx, p1); err != nil {
		t.Fatalf("CreateProject p1: %v", err)
	}
	if err := store.CreateProject(ctx, p2); err != nil {
		t.Fatalf("CreateProject p2: %v", err)
	}

	base := time.Unix(1_700_000_000, 0).UTC()
	traceA := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa1"
	traceB := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa2"
	traceOrphan := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa3"
	rootA := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb1"
	childA := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb2"
	rootB := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb3"
	orphanChild := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb4"

	// Upsert out of order: children before roots, with tags and an error child.
	child := span(traceA, childA, rootA, "payment", "authorise", base.Add(20*time.Millisecond), 30*time.Millisecond, domain.StatusError)
	child.Tags = map[string]string{"region": "eu", "retry": "1"}
	if err := store.Upsert(ctx, p1.ID, []domain.Span{child}); err != nil {
		t.Fatalf("Upsert child: %v", err)
	}
	orphan := span(traceOrphan, orphanChild, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb9", "inventory", "reserve", base.Add(5*time.Millisecond), 5*time.Millisecond, domain.StatusOK)
	if err := store.Upsert(ctx, p1.ID, []domain.Span{orphan}); err != nil {
		t.Fatalf("Upsert orphan: %v", err)
	}

	// Rootless trace is hidden by default but visible with include_incomplete.
	traces, total, err := store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20})
	if err != nil || total != 0 || len(traces) != 0 {
		t.Fatalf("rootless hidden: total=%d traces=%+v err=%v", total, traces, err)
	}
	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20, IncludeIncomplete: true})
	if err != nil || total != 2 || len(traces) != 2 {
		t.Fatalf("incomplete list: total=%d traces=%+v err=%v", total, traces, err)
	}
	orphanSummary := traces[1]
	if traces[1].TraceID == traceA {
		orphanSummary = traces[0]
	}
	if traces[0].TraceID == traceA && (!traces[0].Incomplete || traces[0].StartTime != base.Add(20*time.Millisecond).UnixNano()) {
		t.Fatalf("rootless child summary = %+v", traces[0])
	}
	if orphanSummary.TraceID != traceOrphan || !orphanSummary.Incomplete || orphanSummary.StartTime != base.Add(5*time.Millisecond).UnixNano() {
		t.Fatalf("orphan summary = %+v", orphanSummary)
	}
	if _, found, err := store.Get(ctx, p1.ID, traceOrphan, domain.NoCutoff, false); err != nil || found {
		t.Fatalf("rootless Get default: found=%v err=%v", found, err)
	}
	if detail, found, err := store.Get(ctx, p1.ID, traceOrphan, domain.NoCutoff, true); err != nil || !found || !detail.Incomplete || len(detail.Spans) != 1 {
		t.Fatalf("rootless Get include: found=%v detail=%+v err=%v", found, detail, err)
	}

	root := span(traceA, rootA, "", "checkout", "place_order", base, 150*time.Millisecond, domain.StatusOK)
	root.Tags = map[string]string{"order": "42"}
	if err := store.Upsert(ctx, p1.ID, []domain.Span{root}); err != nil {
		t.Fatalf("Upsert root: %v", err)
	}
	rootBspan := span(traceB, rootB, "", "checkout", "cancel", base.Add(200*time.Millisecond), 50*time.Millisecond, domain.StatusOK)
	if err := store.Upsert(ctx, p1.ID, []domain.Span{rootBspan}); err != nil {
		t.Fatalf("Upsert rootB: %v", err)
	}
	// Same trace id in another project must remain isolated.
	other := span(traceA, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbb7", "", "other", "isolated", base.Add(time.Second), time.Second, domain.StatusOK)
	if err := store.Upsert(ctx, p2.ID, []domain.Span{other}); err != nil {
		t.Fatalf("Upsert p2: %v", err)
	}

	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20})
	if err != nil || total != 2 || len(traces) != 2 {
		t.Fatalf("list p1: total=%d traces=%+v err=%v", total, traces, err)
	}
	if traces[0].TraceID != traceB || traces[1].TraceID != traceA {
		t.Fatalf("order wrong: %+v", traces)
	}
	got := traces[1]
	if got.RootService != "checkout" || got.RootOperation != "place_order" || got.SpanCount != 2 || got.DurationMs != 150 || got.Status != domain.StatusError || got.StartTime != base.UnixNano() {
		t.Fatalf("summary A = %+v", got)
	}

	// Filters.
	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20, Status: domain.StatusError})
	if err != nil || total != 1 || traces[0].TraceID != traceA {
		t.Fatalf("status filter: total=%d traces=%+v err=%v", total, traces, err)
	}
	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20, Service: "nothing"})
	if err != nil || total != 0 || len(traces) != 0 {
		t.Fatalf("service filter: total=%d traces=%+v err=%v", total, traces, err)
	}
	minDur := int64(100)
	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20, MinDurationMs: &minDur})
	if err != nil || total != 1 || traces[0].TraceID != traceA {
		t.Fatalf("min duration filter: total=%d traces=%+v err=%v", total, traces, err)
	}

	// Cursor pagination (start desc, trace id asc).
	page1, total, err := store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 1})
	if err != nil || total != 2 || len(page1) != 1 || page1[0].TraceID != traceB {
		t.Fatalf("page1: total=%d traces=%+v err=%v", total, page1, err)
	}
	cursorStart := page1[0].StartTime
	page2, total, err := store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 1, CursorStart: &cursorStart, CursorID: page1[0].TraceID})
	if err != nil || total != 2 || len(page2) != 1 || page2[0].TraceID != traceA {
		t.Fatalf("page2: total=%d traces=%+v err=%v", total, page2, err)
	}

	// Time range + cutoff.
	after := base.Add(100 * time.Millisecond).UnixNano()
	traces, total, err = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20, After: &after})
	if err != nil || total != 1 || traces[0].TraceID != traceB {
		t.Fatalf("after filter: total=%d traces=%+v err=%v", total, traces, err)
	}
	traces, total, err = store.List(ctx, p1.ID, base.Add(time.Second).UnixNano(), domain.ListFilter{Limit: 20})
	if err != nil || total != 0 || len(traces) != 0 {
		t.Fatalf("cutoff list: total=%d traces=%+v err=%v", total, traces, err)
	}
	if _, found, err := store.Get(ctx, p1.ID, traceA, base.Add(time.Second).UnixNano(), false); err != nil || found {
		t.Fatalf("cutoff get: found=%v err=%v", found, err)
	}

	// Detail includes tags and deterministic ordering.
	detail, found, err := store.Get(ctx, p1.ID, traceA, domain.NoCutoff, false)
	if err != nil || !found || detail.Incomplete || len(detail.Spans) != 2 {
		t.Fatalf("detail: found=%v detail=%+v err=%v", found, detail, err)
	}
	if detail.Spans[0].SpanID != rootA || detail.Spans[0].Tags["order"] != "42" {
		t.Fatalf("root detail mismatch: %+v", detail.Spans[0])
	}
	if detail.Spans[1].SpanID != childA || detail.Spans[1].ParentSpanID != rootA || detail.Spans[1].Tags["region"] != "eu" {
		t.Fatalf("child detail mismatch: %+v", detail.Spans[1])
	}

	// Replacing the error child with ok clears the aggregate error.
	childOk := child
	childOk.Status = domain.StatusOK
	if err := store.Upsert(ctx, p1.ID, []domain.Span{childOk}); err != nil {
		t.Fatalf("replace child: %v", err)
	}
	traces, _, _ = store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20})
	if traces[1].Status != domain.StatusOK || traces[1].SpanCount != 2 {
		t.Fatalf("after replacement summary=%+v", traces[1])
	}

	// Project isolation for Get/List.
	otherList, otherTotal, err := store.List(ctx, p2.ID, domain.NoCutoff, domain.ListFilter{Limit: 20})
	if err != nil || otherTotal != 1 || len(otherList) != 1 || otherList[0].RootService != "other" {
		t.Fatalf("p2 list: total=%d traces=%+v err=%v", otherTotal, otherList, err)
	}
	if p2Detail, found, _ := store.Get(ctx, p2.ID, traceA, domain.NoCutoff, false); !found || len(p2Detail.Spans) != 1 || p2Detail.Spans[0].Service != "other" {
		t.Fatalf("p2 detail isolation: found=%v detail=%+v", found, p2Detail)
	}

	// Evicting p1 does not affect p2.
	removed, err := store.Evict(ctx, p1.ID, base.Add(100*time.Millisecond).UnixNano())
	if err != nil || removed != 2 {
		t.Fatalf("Evict p1: removed=%d err=%v; want 2,nil", removed, err)
	}
	if _, total, _ := store.List(ctx, p1.ID, domain.NoCutoff, domain.ListFilter{Limit: 20}); total != 1 {
		t.Fatalf("p1 after evict total=%d; want 1", total)
	}
	if _, total, _ := store.List(ctx, p2.ID, domain.NoCutoff, domain.ListFilter{Limit: 20}); total != 1 {
		t.Fatalf("p2 after p1 evict total=%d; want 1", total)
	}
}

func TestPostgresRetentionSweeper(t *testing.T) {
	store, ctx := openTestStore(t)
	now := time.Now().UTC()
	tenant := domain.Tenant{ID: "33333333-3333-3333-3333-333333333333", Name: "Ret", Slug: "ret", CreatedAt: now}
	if err := store.CreateTenant(ctx, tenant); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	retention := int64(60)
	short := domain.Project{ID: "44444444-4444-4444-4444-444444444441", TenantID: tenant.ID, Name: "Short", Slug: "short", RetentionSeconds: &retention, CreatedAt: now, UpdatedAt: now}
	forever := domain.Project{ID: "44444444-4444-4444-4444-444444444442", TenantID: tenant.ID, Name: "Forever", Slug: "forever", CreatedAt: now, UpdatedAt: now}
	if err := store.CreateProject(ctx, short); err != nil {
		t.Fatalf("CreateProject short: %v", err)
	}
	if err := store.CreateProject(ctx, forever); err != nil {
		t.Fatalf("CreateProject forever: %v", err)
	}

	nowNano := time.Now().UnixNano()
	old := time.Unix(0, nowNano-int64(2*time.Minute)).UTC()
	fresh := time.Unix(0, nowNano-int64(10*time.Second)).UTC()
	oldSpan := span("55555555-5555-5555-5555-555555555551", "66666666-6666-6666-6666-666666666661", "", "svc", "old", old, time.Second, domain.StatusOK)
	freshSpan := span("55555555-5555-5555-5555-555555555552", "66666666-6666-6666-6666-666666666662", "", "svc", "fresh", fresh, time.Second, domain.StatusOK)
	foreverSpan := span("55555555-5555-5555-5555-555555555553", "66666666-6666-6666-6666-666666666663", "", "svc", "forever", old, time.Second, domain.StatusOK)
	if err := store.Upsert(ctx, short.ID, []domain.Span{oldSpan, freshSpan}); err != nil {
		t.Fatalf("Upsert short: %v", err)
	}
	if err := store.Upsert(ctx, forever.ID, []domain.Span{foreverSpan}); err != nil {
		t.Fatalf("Upsert forever: %v", err)
	}

	removed, err := store.DeleteExpired(ctx, nowNano)
	if err != nil || removed != 1 {
		t.Fatalf("DeleteExpired: removed=%d err=%v; want 1,nil", removed, err)
	}
	if traces, total, err := store.List(ctx, short.ID, domain.NoCutoff, domain.ListFilter{Limit: 20}); err != nil || total != 1 || traces[0].TraceID != freshSpan.TraceID {
		t.Fatalf("short after sweep: total=%d traces=%+v err=%v", total, traces, err)
	}
	if _, total, err := store.List(ctx, forever.ID, domain.NoCutoff, domain.ListFilter{Limit: 20}); err != nil || total != 1 {
		t.Fatalf("forever after sweep: total=%d err=%v; want 1,nil", total, err)
	}

	// Default project upsert/retention behavior is idempotent.
	retentionDefault := int64(1800)
	defaultProject, err := store.EnsureDefaultProject(ctx, domain.Project{
		ID: domain.DefaultProjectID, TenantID: domain.DefaultTenantID, Name: "Default", Slug: "default",
		RetentionSeconds: &retentionDefault, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || defaultProject.ID != domain.DefaultProjectID || defaultProject.RetentionSeconds == nil || *defaultProject.RetentionSeconds != 1800 {
		t.Fatalf("EnsureDefaultProject = %+v, %v", defaultProject, err)
	}
	if _, err := store.EnsureDefaultProject(ctx, domain.Project{
		ID: domain.DefaultProjectID, TenantID: domain.DefaultTenantID, Name: "Default", Slug: "default",
		RetentionSeconds: &retentionDefault, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("second EnsureDefaultProject: %v", err)
	}
}

func TestPostgresIdentityAndAuthFlows(t *testing.T) {
	store, ctx := openTestStore(t)
	identity := app.NewIdentityService(store, system.Clock{}, app.IdentityOptions{
		SessionTTL: time.Hour,
		BcryptCost: 4,
	})

	result, err := identity.BootstrapAdmin(ctx, domain.BootstrapAdmin{
		Email: "Owner@Example.com", Password: "password123", Name: "Owner",
	})
	if err != nil || !result.Created || result.Tenant.ID == "" || result.Project.ID == "" {
		t.Fatalf("BootstrapAdmin = %+v, %v", result, err)
	}
	again, err := identity.BootstrapAdmin(ctx, domain.BootstrapAdmin{
		Email: "owner@example.com", Password: "password456", Name: "Other",
	})
	if err != nil || again.Created || again.User.ID != result.User.ID {
		t.Fatalf("second BootstrapAdmin = %+v, %v", again, err)
	}

	if _, _, err := identity.Login(ctx, "owner@example.com", "wrong-password"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("wrong password error = %v; want ErrUnauthorized", err)
	}
	user, token, err := identity.Login(ctx, "owner@example.com", "password123")
	if err != nil || user.Email != "owner@example.com" || token == "" {
		t.Fatalf("Login = %+v %q %v", user, token, err)
	}
	sessionUser, err := identity.AuthenticateSession(ctx, token)
	if err != nil || sessionUser.ID != user.ID {
		t.Fatalf("AuthenticateSession = %+v, %v", sessionUser, err)
	}
	if err := identity.Logout(ctx, token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := identity.AuthenticateSession(ctx, token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("session after logout error = %v; want ErrUnauthorized", err)
	}

	// Project management and retention update.
	retention := int64(3600)
	project, err := identity.CreateProject(ctx, user.ID, result.Tenant.ID, "Checkout Service", "", &retention)
	if err != nil || project.Slug != "checkout-service" || project.Role != domain.RoleOwner {
		t.Fatalf("CreateProject = %+v, %v", project, err)
	}
	if _, err := identity.CreateProject(ctx, user.ID, result.Tenant.ID, "Checkout Service", "", nil); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate project error = %v; want ErrConflict", err)
	}
	newName := "Checkout Prod"
	updated, err := identity.UpdateProject(ctx, user.ID, project.ID, domain.ProjectUpdate{Name: &newName, RetentionSet: true, RetentionSeconds: nil})
	if err != nil || updated.Name != "Checkout Prod" || updated.RetentionSeconds != nil {
		t.Fatalf("UpdateProject = %+v, %v", updated, err)
	}
	projects, err := identity.ListProjects(ctx, user.ID)
	if err != nil || len(projects) != 2 {
		t.Fatalf("ListProjects = %+v, %v", projects, err)
	}

	// API key lifecycle and scope checks.
	key, raw, err := identity.CreateAPIKey(ctx, user.ID, project.ID, "ingest key", []string{"ingest"})
	if err != nil || key.KeyPrefix == "" || raw == "" {
		t.Fatalf("CreateAPIKey = %+v %q %v", key, raw, err)
	}
	if _, ok := app.ParseAPIKeyPrefix(raw); !ok {
		t.Fatalf("generated key has unexpected format: %q", raw)
	}
	principal, err := identity.ResolveAPIKey(ctx, raw)
	if err != nil || principal.ProjectID != project.ID || !principal.HasScope(domain.ScopeIngest) || principal.HasScope(domain.ScopeRead) {
		t.Fatalf("ResolveAPIKey = %+v, %v", principal, err)
	}
	if _, err := identity.ResolveAPIKey(ctx, raw+"x"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("tampered key error = %v; want ErrUnauthorized", err)
	}
	keys, err := identity.ListAPIKeys(ctx, user.ID, project.ID)
	if err != nil || len(keys) != 1 || keys[0].KeyPrefix != key.KeyPrefix {
		t.Fatalf("ListAPIKeys = %+v, %v", keys, err)
	}
	if err := identity.RevokeAPIKey(ctx, user.ID, project.ID, key.ID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	if _, err := identity.ResolveAPIKey(ctx, raw); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("revoked key error = %v; want ErrUnauthorized", err)
	}

	// Viewer role cannot manage API keys.
	viewer, err := identity.AddUserToTenant(ctx, result.Tenant.ID, "viewer@example.com", "password123", "Viewer", domain.RoleViewer)
	if err != nil {
		t.Fatalf("AddUserToTenant: %v", err)
	}
	if _, _, err := identity.CreateAPIKey(ctx, viewer.ID, project.ID, "nope", []string{"read"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer create key error = %v; want ErrForbidden", err)
	}
	if _, _, err := identity.ProjectAccess(ctx, viewer.ID, result.Project.ID); err != nil {
		t.Fatalf("viewer project access: %v", err)
	}
}
