package ports

import (
	"context"
	"time"

	"traced/internal/domain"
)

// TraceRepository is the project-scoped storage port used by the application layer.
//
// Contract:
//   - Upsert stores validated spans for projectID. Re-inserting the same
//     (trace_id, span_id) replaces the previous span. Implementations must be safe for
//     concurrent callers and atomic per call.
//   - List returns summaries for traces in projectID whose start_time >= cutoff (unless
//     cutoff is domain.NoCutoff) and that satisfy filter, ordered by start_time descending
//     (ties by trace_id ascending), limited to filter.Limit. total is the number of matches
//     before the limit. Rootless traces are only included when filter.IncludeIncomplete.
//   - Get returns a trace in projectID matching cutoff with spans ordered by start_time
//     ascending (ties by span_id ascending). found is false when missing, outside the
//     window, or (unless includeIncomplete) rootless.
//   - Evict removes data for projectID whose start-time anchor is older than cutoff and
//     returns the number of traces removed. Eviction is a reclamation operation; callers
//     also pass cutoff to List and Get, so eviction must never change query correctness.
type TraceRepository interface {
	Upsert(ctx context.Context, projectID string, spans []domain.Span) error
	List(ctx context.Context, projectID string, cutoff int64, filter domain.ListFilter) (traces []domain.TraceSummary, total int, err error)
	Get(ctx context.Context, projectID, traceID string, cutoff int64, includeIncomplete bool) (detail domain.TraceDetail, found bool, err error)
	Evict(ctx context.Context, projectID string, cutoff int64) (removed int, err error)
}

// RetentionSweeper removes expired traces across every project that has a finite retention
// policy. nowUnixNano is the current wall clock in Unix nanoseconds; each project's cutoff is
// now - retention_seconds. Implementations may be called by multiple replicas and must be
// safe to run concurrently.
type RetentionSweeper interface {
	DeleteExpired(ctx context.Context, nowUnixNano int64) (removed int, err error)
}

// IdentityRepository persists tenants, users, memberships, projects, API keys, and sessions.
// All methods are safe for concurrent callers.
type IdentityRepository interface {
	Ping(ctx context.Context) error

	CreateTenant(ctx context.Context, tenant domain.Tenant) error
	GetTenant(ctx context.Context, id string) (domain.Tenant, bool, error)
	ListTenants(ctx context.Context) ([]domain.Tenant, error)
	ListMemberships(ctx context.Context, userID string) ([]domain.Membership, error)
	AddMembership(ctx context.Context, tenantID, userID, role string) error
	GetMembership(ctx context.Context, tenantID, userID string) (role string, found bool, err error)

	CreateUser(ctx context.Context, user domain.User) error
	GetUserByEmail(ctx context.Context, email string) (domain.User, bool, error)
	GetUserByID(ctx context.Context, id string) (domain.User, bool, error)

	CreateProject(ctx context.Context, project domain.Project) error
	GetProject(ctx context.Context, id string) (domain.Project, bool, error)
	ListProjectsForTenant(ctx context.Context, tenantID string) ([]domain.Project, error)
	ListProjectsForUser(ctx context.Context, userID string) ([]domain.Project, error)
	UpdateProject(ctx context.Context, id string, update domain.ProjectUpdate) (domain.Project, error)
	EnsureDefaultProject(ctx context.Context, project domain.Project) (domain.Project, error)

	CreateAPIKey(ctx context.Context, key domain.APIKey) error
	GetAPIKeyByPrefix(ctx context.Context, prefix string) (domain.APIKey, bool, error)
	ListAPIKeys(ctx context.Context, projectID string) ([]domain.APIKey, error)
	RevokeAPIKey(ctx context.Context, projectID, keyID string, revokedAt time.Time) (bool, error)
	TouchAPIKey(ctx context.Context, keyID string, at time.Time) error

	CreateSession(ctx context.Context, session domain.Session) error
	GetSessionUser(ctx context.Context, tokenHash []byte, now time.Time) (domain.User, bool, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error)
}
