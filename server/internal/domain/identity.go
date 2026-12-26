package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Fixed identifiers for the compatibility ("default") tenant and project used when
// authentication is disabled. They are valid UUIDs so Postgres uuid columns accept them.
const (
	DefaultTenantID  = "00000000-0000-0000-0000-000000000001"
	DefaultProjectID = "00000000-0000-0000-0000-000000000002"
)

// DefaultProjectRetentionSeconds is the default retention for newly created platform
// projects (30 days). Zero-day/forever is requested explicitly with nil retention.
const DefaultProjectRetentionSeconds int64 = 30 * 24 * 60 * 60

const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleViewer = "viewer"
)

const (
	ScopeIngest = "ingest"
	ScopeRead   = "read"
)

// ErrUnauthorized means credentials are missing or invalid.
var ErrUnauthorized = errors.New("unauthorized")

// ErrForbidden means the caller is authenticated but lacks permission.
var ErrForbidden = errors.New("forbidden")

// ErrNotFound means a tenant, project, user, or key does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict means a unique value (email, slug, prefix) already exists.
var ErrConflict = errors.New("conflict")

// Tenant is an organisation/workspace that owns projects and users.
type Tenant struct {
	ID        string
	Name      string
	Slug      string
	CreatedAt time.Time
	Role      string // membership role, populated for user-scoped reads
}

// Membership describes a user's role inside a tenant.
type Membership struct {
	TenantID   string
	TenantName string
	TenantSlug string
	Role       string
}

// User is a dashboard/API account. PasswordHash is never serialised.
type User struct {
	ID           string
	Email        string
	Name         string
	PasswordHash string
	CreatedAt    time.Time
}

// Project is an isolated trace namespace inside a tenant.
// RetentionSeconds is nil when traces are kept forever.
type Project struct {
	ID               string
	TenantID         string
	TenantName       string
	Name             string
	Slug             string
	RetentionSeconds *int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Role             string // caller's role, populated for user-scoped reads
}

// ProjectUpdate describes a partial project update. RetentionSet distinguishes an omitted
// field from an explicit null (keep forever).
type ProjectUpdate struct {
	Name             *string
	Slug             *string
	RetentionSet     bool
	RetentionSeconds *int64
}

// APIKey is the stored metadata for a project key. KeyHash is never serialised.
type APIKey struct {
	ID         string
	ProjectID  string
	Name       string
	KeyPrefix  string
	KeyHash    []byte
	Scopes     []string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// APIKeyPrincipal is the authenticated project identity resolved from an API key.
type APIKeyPrincipal struct {
	KeyID     string
	ProjectID string
	Scopes    []string
}

// HasScope reports whether the principal may perform an action requiring scope.
func (p APIKeyPrincipal) HasScope(scope string) bool {
	for _, candidate := range p.Scopes {
		if candidate == scope {
			return true
		}
	}
	return false
}

// Session is a dashboard login session. Only the SHA-256 hash of the cookie token is stored.
type Session struct {
	TokenHash []byte
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// BootstrapAdmin describes the optional first-run account created from environment vars.
type BootstrapAdmin struct {
	Email    string
	Password string
	Name     string
}

var (
	emailPattern = regexp.MustCompile(`^[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}$`)
	slugPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?$`)
)

// NormalizeEmail lowercases and validates an email address.
func NormalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if len(email) < 3 || len(email) > 254 || !emailPattern.MatchString(email) {
		return "", NewValidationError("email must be a valid email address")
	}
	return email, nil
}

// ValidatePassword enforces bcrypt's 72-byte limit and a minimum length.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < 8 {
		return NewValidationError("password must be at least 8 characters")
	}
	if len(password) > 72 {
		return NewValidationError("password must be at most 72 bytes")
	}
	return nil
}

// NormalizeName trims and validates a display name.
func NormalizeName(raw, field string, maxRunes int) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", NewValidationError(field + " is required")
	}
	if utf8.RuneCountInString(name) > maxRunes {
		return "", NewValidationError(fmt.Sprintf("%s must be at most %d characters", field, maxRunes))
	}
	return name, nil
}

// NormalizeSlug trims, lowercases and validates a URL-safe slug.
func NormalizeSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if slug == "" || !slugPattern.MatchString(slug) {
		return "", NewValidationError("slug must be lowercase letters, digits, or hyphens and at most 63 characters")
	}
	return slug, nil
}

// ValidateRetentionSeconds accepts nil (keep forever) or a positive duration in seconds.
func ValidateRetentionSeconds(seconds *int64) error {
	if seconds == nil {
		return nil
	}
	if *seconds < 1 {
		return NewValidationError("retention_seconds must be null or a positive integer")
	}
	// Keep event-time cutoff arithmetic inside int64 nanoseconds (~292 years).
	if *seconds > 9_000_000_000 {
		return NewValidationError("retention_seconds is too large")
	}
	return nil
}

// ValidRole reports whether role is a known membership role.
func ValidRole(role string) bool {
	switch role {
	case RoleOwner, RoleAdmin, RoleMember, RoleViewer:
		return true
	}
	return false
}

// ValidScope reports whether scope is a supported API key scope.
func ValidScope(scope string) bool {
	return scope == ScopeIngest || scope == ScopeRead
}

// NormalizeScopes validates and deduplicates scopes while preserving order.
func NormalizeScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, NewValidationError("scopes must contain at least one of: ingest, read")
	}
	seen := make(map[string]bool, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		scope := strings.ToLower(strings.TrimSpace(raw))
		if !ValidScope(scope) {
			return nil, NewValidationError(fmt.Sprintf("invalid scope %q: allowed scopes are ingest, read", raw))
		}
		if seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, scope)
	}
	return out, nil
}

// CanManageProject reports whether a tenant role may modify projects and API keys.
func CanManageProject(role string) bool {
	return role == RoleOwner || role == RoleAdmin || role == RoleMember
}

// CanAdministerTenant reports whether a tenant role may manage tenant-level settings/users.
func CanAdministerTenant(role string) bool {
	return role == RoleOwner || role == RoleAdmin
}
