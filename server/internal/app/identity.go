package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"traced/internal/domain"
	"traced/internal/ports"
)

// IdentityOptions configures password hashing and session lifetime.
type IdentityOptions struct {
	SessionTTL time.Duration
	BcryptCost int
}

// IdentityService owns users, sessions, API keys, and tenant/project authorization.
type IdentityService struct {
	repo       ports.IdentityRepository
	clock      ports.Clock
	sessionTTL time.Duration
	bcryptCost int

	touchMu   sync.Mutex
	lastTouch map[string]time.Time
}

// NewIdentityService wires the identity use cases.
func NewIdentityService(repo ports.IdentityRepository, clock ports.Clock, opts IdentityOptions) *IdentityService {
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 7 * 24 * time.Hour
	}
	if opts.BcryptCost <= 0 {
		opts.BcryptCost = 12
	}
	return &IdentityService{
		repo:       repo,
		clock:      clock,
		sessionTTL: opts.SessionTTL,
		bcryptCost: opts.BcryptCost,
		lastTouch:  make(map[string]time.Time),
	}
}

// BootstrapResult reports the state after bootstrapping the first admin.
type BootstrapResult struct {
	Created bool
	User    domain.User
	Tenant  domain.Tenant
	Project domain.Project
}

// BootstrapAdmin creates the first account, workspace, and default project if the email does
// not exist yet. Calling it repeatedly is a no-op.
func (s *IdentityService) BootstrapAdmin(ctx context.Context, spec domain.BootstrapAdmin) (BootstrapResult, error) {
	email, err := domain.NormalizeEmail(spec.Email)
	if err != nil {
		return BootstrapResult{}, err
	}
	if err := domain.ValidatePassword(spec.Password); err != nil {
		return BootstrapResult{}, err
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = "Admin"
	}
	name, err = domain.NormalizeName(name, "name", 128)
	if err != nil {
		return BootstrapResult{}, err
	}

	existing, found, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("lookup bootstrap user: %w", err)
	}
	if found {
		memberships, err := s.repo.ListMemberships(ctx, existing.ID)
		if err != nil {
			return BootstrapResult{}, fmt.Errorf("list bootstrap memberships: %w", err)
		}
		result := BootstrapResult{Created: false, User: existing}
		if len(memberships) > 0 {
			result.Tenant = domain.Tenant{ID: memberships[0].TenantID, Name: memberships[0].TenantName, Slug: memberships[0].TenantSlug, Role: memberships[0].Role}
			if projects, err := s.repo.ListProjectsForTenant(ctx, result.Tenant.ID); err == nil && len(projects) > 0 {
				result.Project = projects[0]
			}
		}
		return result, nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(spec.Password), s.bcryptCost)
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("hash password: %w", err)
	}
	now := s.clock.Now().UTC()
	tenant := domain.Tenant{
		ID:        newID(),
		Name:      name + "'s workspace",
		Slug:      "workspace-" + shortID(),
		CreatedAt: now,
	}
	user := domain.User{
		ID:           newID(),
		Email:        email,
		Name:         name,
		PasswordHash: string(hash),
		CreatedAt:    now,
	}
	retention := domain.DefaultProjectRetentionSeconds
	project := domain.Project{
		ID:               newID(),
		TenantID:         tenant.ID,
		TenantName:       tenant.Name,
		Name:             "Default",
		Slug:             "default",
		RetentionSeconds: &retention,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if err := s.repo.CreateTenant(ctx, tenant); err != nil {
		return BootstrapResult{}, fmt.Errorf("create tenant: %w", err)
	}
	if err := s.repo.CreateUser(ctx, user); err != nil {
		return BootstrapResult{}, fmt.Errorf("create user: %w", err)
	}
	if err := s.repo.AddMembership(ctx, tenant.ID, user.ID, domain.RoleOwner); err != nil {
		return BootstrapResult{}, fmt.Errorf("create membership: %w", err)
	}
	if err := s.repo.CreateProject(ctx, project); err != nil {
		return BootstrapResult{}, fmt.Errorf("create project: %w", err)
	}
	tenant.Role = domain.RoleOwner
	return BootstrapResult{Created: true, User: user, Tenant: tenant, Project: project}, nil
}

// CreateUserAccount creates a user and a new workspace with an owner membership and a default
// project. Used by the admin CLI.
func (s *IdentityService) CreateUserAccount(ctx context.Context, email, password, name, tenantName string) (BootstrapResult, error) {
	email, err := domain.NormalizeEmail(email)
	if err != nil {
		return BootstrapResult{}, err
	}
	if err := domain.ValidatePassword(password); err != nil {
		return BootstrapResult{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = strings.Split(email, "@")[0]
	}
	name, err = domain.NormalizeName(name, "name", 128)
	if err != nil {
		return BootstrapResult{}, err
	}
	if strings.TrimSpace(tenantName) == "" {
		tenantName = name + "'s workspace"
	}
	tenantName, err = domain.NormalizeName(tenantName, "tenant name", 128)
	if err != nil {
		return BootstrapResult{}, err
	}
	if _, found, err := s.repo.GetUserByEmail(ctx, email); err != nil {
		return BootstrapResult{}, err
	} else if found {
		return BootstrapResult{}, domain.ErrConflict
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("hash password: %w", err)
	}
	now := s.clock.Now().UTC()
	tenant := domain.Tenant{ID: newID(), Name: tenantName, Slug: "workspace-" + shortID(), CreatedAt: now}
	user := domain.User{ID: newID(), Email: email, Name: name, PasswordHash: string(hash), CreatedAt: now}
	retention := domain.DefaultProjectRetentionSeconds
	project := domain.Project{
		ID: newID(), TenantID: tenant.ID, TenantName: tenant.Name, Name: "Default", Slug: "default",
		RetentionSeconds: &retention, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateTenant(ctx, tenant); err != nil {
		return BootstrapResult{}, fmt.Errorf("create tenant: %w", err)
	}
	if err := s.repo.CreateUser(ctx, user); err != nil {
		return BootstrapResult{}, fmt.Errorf("create user: %w", err)
	}
	if err := s.repo.AddMembership(ctx, tenant.ID, user.ID, domain.RoleOwner); err != nil {
		return BootstrapResult{}, fmt.Errorf("create membership: %w", err)
	}
	if err := s.repo.CreateProject(ctx, project); err != nil {
		return BootstrapResult{}, fmt.Errorf("create project: %w", err)
	}
	tenant.Role = domain.RoleOwner
	return BootstrapResult{Created: true, User: user, Tenant: tenant, Project: project}, nil
}

// AddUserToTenant creates a user and adds them to an existing tenant with role.
func (s *IdentityService) AddUserToTenant(ctx context.Context, tenantID, email, password, name, role string) (domain.User, error) {
	if !domain.ValidRole(role) {
		return domain.User{}, domain.NewValidationError("role must be owner, admin, member, or viewer")
	}
	if _, found, err := s.repo.GetTenant(ctx, tenantID); err != nil {
		return domain.User{}, err
	} else if !found {
		return domain.User{}, domain.ErrNotFound
	}
	email, err := domain.NormalizeEmail(email)
	if err != nil {
		return domain.User{}, err
	}
	if err := domain.ValidatePassword(password); err != nil {
		return domain.User{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = strings.Split(email, "@")[0]
	}
	name, err = domain.NormalizeName(name, "name", 128)
	if err != nil {
		return domain.User{}, err
	}
	if _, found, err := s.repo.GetUserByEmail(ctx, email); err != nil {
		return domain.User{}, err
	} else if found {
		return domain.User{}, domain.ErrConflict
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return domain.User{}, fmt.Errorf("hash password: %w", err)
	}
	user := domain.User{ID: newID(), Email: email, Name: name, PasswordHash: string(hash), CreatedAt: s.clock.Now().UTC()}
	if err := s.repo.CreateUser(ctx, user); err != nil {
		return domain.User{}, fmt.Errorf("create user: %w", err)
	}
	if err := s.repo.AddMembership(ctx, tenantID, user.ID, role); err != nil {
		return domain.User{}, fmt.Errorf("add membership: %w", err)
	}
	return user, nil
}

// Login verifies credentials and creates a session, returning the raw cookie token.
func (s *IdentityService) Login(ctx context.Context, rawEmail, password string) (domain.User, string, error) {
	email, err := domain.NormalizeEmail(rawEmail)
	if err != nil {
		return domain.User{}, "", domain.ErrUnauthorized
	}
	user, found, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return domain.User{}, "", fmt.Errorf("lookup user: %w", err)
	}
	if !found {
		return domain.User{}, "", domain.ErrUnauthorized
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return domain.User{}, "", domain.ErrUnauthorized
	}
	rawToken, hash, err := newSessionToken()
	if err != nil {
		return domain.User{}, "", fmt.Errorf("generate session: %w", err)
	}
	now := s.clock.Now().UTC()
	session := domain.Session{
		TokenHash: hash,
		UserID:    user.ID,
		CreatedAt: now,
		ExpiresAt: now.Add(s.sessionTTL),
	}
	if err := s.repo.CreateSession(ctx, session); err != nil {
		return domain.User{}, "", fmt.Errorf("create session: %w", err)
	}
	// Keep sessions bounded in long-running deployments.
	if removed, err := s.repo.DeleteExpiredSessions(ctx, now); err == nil && removed > 0 {
		_ = removed
	}
	return user, rawToken, nil
}

// AuthenticateSession resolves a raw cookie token to a user.
func (s *IdentityService) AuthenticateSession(ctx context.Context, rawToken string) (domain.User, error) {
	if rawToken == "" {
		return domain.User{}, domain.ErrUnauthorized
	}
	hash := sha256.Sum256([]byte(rawToken))
	user, found, err := s.repo.GetSessionUser(ctx, hash[:], s.clock.Now().UTC())
	if err != nil {
		return domain.User{}, fmt.Errorf("lookup session: %w", err)
	}
	if !found {
		return domain.User{}, domain.ErrUnauthorized
	}
	return user, nil
}

// Logout deletes a session by raw token; unknown tokens are ignored.
func (s *IdentityService) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	hash := sha256.Sum256([]byte(rawToken))
	if err := s.repo.DeleteSession(ctx, hash[:]); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// ResolveAPIKey validates a raw project key and returns its principal.
func (s *IdentityService) ResolveAPIKey(ctx context.Context, rawKey string) (domain.APIKeyPrincipal, error) {
	prefix, ok := parseAPIKeyPrefix(rawKey)
	if !ok {
		return domain.APIKeyPrincipal{}, domain.ErrUnauthorized
	}
	key, found, err := s.repo.GetAPIKeyByPrefix(ctx, prefix)
	if err != nil {
		return domain.APIKeyPrincipal{}, fmt.Errorf("lookup api key: %w", err)
	}
	if !found || key.RevokedAt != nil {
		return domain.APIKeyPrincipal{}, domain.ErrUnauthorized
	}
	hash := sha256.Sum256([]byte(rawKey))
	if subtle.ConstantTimeCompare(hash[:], key.KeyHash) != 1 {
		return domain.APIKeyPrincipal{}, domain.ErrUnauthorized
	}
	s.touchKey(ctx, key.ID)
	return domain.APIKeyPrincipal{KeyID: key.ID, ProjectID: key.ProjectID, Scopes: key.Scopes}, nil
}

func (s *IdentityService) touchKey(ctx context.Context, keyID string) {
	now := s.clock.Now().UTC()
	s.touchMu.Lock()
	last, seen := s.lastTouch[keyID]
	if seen && now.Sub(last) < time.Minute {
		s.touchMu.Unlock()
		return
	}
	s.lastTouch[keyID] = now
	s.touchMu.Unlock()
	// Best effort: last-used metadata must never fail authentication.
	_ = s.repo.TouchAPIKey(context.WithoutCancel(ctx), keyID, now)
}

// ProjectByID returns project metadata without a membership check. Callers must have
// authenticated the project scope another way (for example, via an API key).
func (s *IdentityService) ProjectByID(ctx context.Context, projectID string) (domain.Project, error) {
	project, found, err := s.repo.GetProject(ctx, projectID)
	if err != nil {
		return domain.Project{}, fmt.Errorf("lookup project: %w", err)
	}
	if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	return project, nil
}

// ProjectAccess returns a project and the user's tenant role if the user is a member.
func (s *IdentityService) ProjectAccess(ctx context.Context, userID, projectID string) (domain.Project, string, error) {
	project, found, err := s.repo.GetProject(ctx, projectID)
	if err != nil {
		return domain.Project{}, "", fmt.Errorf("lookup project: %w", err)
	}
	if !found {
		return domain.Project{}, "", domain.ErrNotFound
	}
	role, member, err := s.repo.GetMembership(ctx, project.TenantID, userID)
	if err != nil {
		return domain.Project{}, "", fmt.Errorf("lookup membership: %w", err)
	}
	if !member {
		return domain.Project{}, "", domain.ErrForbidden
	}
	project.Role = role
	return project, role, nil
}

// ListProjects returns all projects the user can access.
func (s *IdentityService) ListProjects(ctx context.Context, userID string) ([]domain.Project, error) {
	projects, err := s.repo.ListProjectsForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	if projects == nil {
		projects = []domain.Project{}
	}
	return projects, nil
}

// ListMemberships returns the user's tenants and roles.
func (s *IdentityService) ListMemberships(ctx context.Context, userID string) ([]domain.Membership, error) {
	memberships, err := s.repo.ListMemberships(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	if memberships == nil {
		memberships = []domain.Membership{}
	}
	return memberships, nil
}

// CreateProject creates a project in a tenant where the user is an owner or admin.
func (s *IdentityService) CreateProject(ctx context.Context, userID, tenantID, name, slug string, retentionSeconds *int64) (domain.Project, error) {
	name, err := domain.NormalizeName(name, "name", 128)
	if err != nil {
		return domain.Project{}, err
	}
	if strings.TrimSpace(slug) == "" {
		slug = slugify(name)
	}
	slug, err = domain.NormalizeSlug(slug)
	if err != nil {
		return domain.Project{}, err
	}
	if err := domain.ValidateRetentionSeconds(retentionSeconds); err != nil {
		return domain.Project{}, err
	}
	role, member, err := s.repo.GetMembership(ctx, tenantID, userID)
	if err != nil {
		return domain.Project{}, fmt.Errorf("lookup membership: %w", err)
	}
	if !member {
		return domain.Project{}, domain.ErrForbidden
	}
	if !domain.CanAdministerTenant(role) {
		return domain.Project{}, domain.ErrForbidden
	}
	tenant, found, err := s.repo.GetTenant(ctx, tenantID)
	if err != nil {
		return domain.Project{}, fmt.Errorf("lookup tenant: %w", err)
	}
	if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	now := s.clock.Now().UTC()
	project := domain.Project{
		ID:               newID(),
		TenantID:         tenantID,
		TenantName:       tenant.Name,
		Name:             name,
		Slug:             slug,
		RetentionSeconds: retentionSeconds,
		CreatedAt:        now,
		UpdatedAt:        now,
		Role:             role,
	}
	if err := s.repo.CreateProject(ctx, project); err != nil {
		return domain.Project{}, fmt.Errorf("create project: %w", err)
	}
	return project, nil
}

// UpdateProject changes a project's name, slug, or retention. Requires owner/admin.
func (s *IdentityService) UpdateProject(ctx context.Context, userID, projectID string, update domain.ProjectUpdate) (domain.Project, error) {
	_, role, err := s.ProjectAccess(ctx, userID, projectID)
	if err != nil {
		return domain.Project{}, err
	}
	if !domain.CanAdministerTenant(role) {
		return domain.Project{}, domain.ErrForbidden
	}
	if update.Name != nil {
		name, err := domain.NormalizeName(*update.Name, "name", 128)
		if err != nil {
			return domain.Project{}, err
		}
		update.Name = &name
	}
	if update.Slug != nil {
		slug, err := domain.NormalizeSlug(*update.Slug)
		if err != nil {
			return domain.Project{}, err
		}
		update.Slug = &slug
	}
	if update.RetentionSet {
		if err := domain.ValidateRetentionSeconds(update.RetentionSeconds); err != nil {
			return domain.Project{}, err
		}
	}
	project, err := s.repo.UpdateProject(ctx, projectID, update)
	if err != nil {
		return domain.Project{}, fmt.Errorf("update project: %w", err)
	}
	project.Role = role
	return project, nil
}

// CreateAPIKey issues a new project key and returns the plaintext once.
func (s *IdentityService) CreateAPIKey(ctx context.Context, userID, projectID, name string, scopes []string) (domain.APIKey, string, error) {
	_, role, err := s.ProjectAccess(ctx, userID, projectID)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	if !domain.CanManageProject(role) {
		return domain.APIKey{}, "", domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "API key"
	}
	name, err = domain.NormalizeName(name, "name", 128)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	scopes, err = domain.NormalizeScopes(scopes)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	prefix, raw, hash, err := newAPIKey()
	if err != nil {
		return domain.APIKey{}, "", fmt.Errorf("generate api key: %w", err)
	}
	now := s.clock.Now().UTC()
	key := domain.APIKey{
		ID:        newID(),
		ProjectID: projectID,
		Name:      name,
		KeyPrefix: prefix,
		KeyHash:   hash,
		Scopes:    scopes,
		CreatedAt: now,
	}
	if err := s.repo.CreateAPIKey(ctx, key); err != nil {
		return domain.APIKey{}, "", fmt.Errorf("create api key: %w", err)
	}
	return key, raw, nil
}

// ListAPIKeys returns key metadata for a project the user can access.
func (s *IdentityService) ListAPIKeys(ctx context.Context, userID, projectID string) ([]domain.APIKey, error) {
	if _, _, err := s.ProjectAccess(ctx, userID, projectID); err != nil {
		return nil, err
	}
	keys, err := s.repo.ListAPIKeys(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	if keys == nil {
		keys = []domain.APIKey{}
	}
	return keys, nil
}

// RevokeAPIKey marks a key unusable. Requires member role or above.
func (s *IdentityService) RevokeAPIKey(ctx context.Context, userID, projectID, keyID string) error {
	_, role, err := s.ProjectAccess(ctx, userID, projectID)
	if err != nil {
		return err
	}
	if !domain.CanManageProject(role) {
		return domain.ErrForbidden
	}
	ok, err := s.repo.RevokeAPIKey(ctx, projectID, keyID, s.clock.Now().UTC())
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	if !ok {
		return domain.ErrNotFound
	}
	return nil
}

// EnsureDefaultProject creates or updates the fixed compatibility project used when auth is
// disabled.
func (s *IdentityService) EnsureDefaultProject(ctx context.Context, retentionSeconds *int64) (domain.Project, error) {
	if err := domain.ValidateRetentionSeconds(retentionSeconds); err != nil {
		return domain.Project{}, err
	}
	now := s.clock.Now().UTC()
	project := domain.Project{
		ID:               domain.DefaultProjectID,
		TenantID:         domain.DefaultTenantID,
		TenantName:       "Default",
		Name:             "Default",
		Slug:             "default",
		RetentionSeconds: retentionSeconds,
		CreatedAt:        now,
		UpdatedAt:        now,
		Role:             domain.RoleOwner,
	}
	result, err := s.repo.EnsureDefaultProject(ctx, project)
	if err != nil {
		return domain.Project{}, fmt.Errorf("ensure default project: %w", err)
	}
	return result, nil
}

// AdminCreateProject creates a project in a tenant without a user session. Used by the CLI.
func (s *IdentityService) AdminCreateProject(ctx context.Context, tenantID, name, slug string, retentionSeconds *int64) (domain.Project, error) {
	name, err := domain.NormalizeName(name, "name", 128)
	if err != nil {
		return domain.Project{}, err
	}
	if strings.TrimSpace(slug) == "" {
		slug = slugify(name)
	}
	slug, err = domain.NormalizeSlug(slug)
	if err != nil {
		return domain.Project{}, err
	}
	if err := domain.ValidateRetentionSeconds(retentionSeconds); err != nil {
		return domain.Project{}, err
	}
	tenant, found, err := s.repo.GetTenant(ctx, tenantID)
	if err != nil {
		return domain.Project{}, fmt.Errorf("lookup tenant: %w", err)
	}
	if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	now := s.clock.Now().UTC()
	project := domain.Project{
		ID:               newID(),
		TenantID:         tenantID,
		TenantName:       tenant.Name,
		Name:             name,
		Slug:             slug,
		RetentionSeconds: retentionSeconds,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.repo.CreateProject(ctx, project); err != nil {
		return domain.Project{}, fmt.Errorf("create project: %w", err)
	}
	return project, nil
}

// AdminUpdateProject updates a project without a user session. Used by the CLI.
func (s *IdentityService) AdminUpdateProject(ctx context.Context, projectID string, update domain.ProjectUpdate) (domain.Project, error) {
	if _, found, err := s.repo.GetProject(ctx, projectID); err != nil {
		return domain.Project{}, err
	} else if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	if update.Name != nil {
		name, err := domain.NormalizeName(*update.Name, "name", 128)
		if err != nil {
			return domain.Project{}, err
		}
		update.Name = &name
	}
	if update.Slug != nil {
		slug, err := domain.NormalizeSlug(*update.Slug)
		if err != nil {
			return domain.Project{}, err
		}
		update.Slug = &slug
	}
	if update.RetentionSet {
		if err := domain.ValidateRetentionSeconds(update.RetentionSeconds); err != nil {
			return domain.Project{}, err
		}
	}
	project, err := s.repo.UpdateProject(ctx, projectID, update)
	if err != nil {
		return domain.Project{}, fmt.Errorf("update project: %w", err)
	}
	return project, nil
}

// AdminCreateAPIKey creates a project key without a user session. Used by the CLI.
func (s *IdentityService) AdminCreateAPIKey(ctx context.Context, projectID, name string, scopes []string) (domain.APIKey, string, error) {
	if _, found, err := s.repo.GetProject(ctx, projectID); err != nil {
		return domain.APIKey{}, "", err
	} else if !found {
		return domain.APIKey{}, "", domain.ErrNotFound
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "API key"
	}
	name, err := domain.NormalizeName(name, "name", 128)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	scopes, err = domain.NormalizeScopes(scopes)
	if err != nil {
		return domain.APIKey{}, "", err
	}
	prefix, raw, hash, err := newAPIKey()
	if err != nil {
		return domain.APIKey{}, "", fmt.Errorf("generate api key: %w", err)
	}
	key := domain.APIKey{
		ID: newID(), ProjectID: projectID, Name: name, KeyPrefix: prefix,
		KeyHash: hash, Scopes: scopes, CreatedAt: s.clock.Now().UTC(),
	}
	if err := s.repo.CreateAPIKey(ctx, key); err != nil {
		return domain.APIKey{}, "", fmt.Errorf("create api key: %w", err)
	}
	return key, raw, nil
}

// AdminListTenants returns all tenants. Used by the admin CLI.
func (s *IdentityService) AdminListTenants(ctx context.Context) ([]domain.Tenant, error) {
	tenants, err := s.repo.ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	if tenants == nil {
		tenants = []domain.Tenant{}
	}
	return tenants, nil
}

// ListTenantProjects is used by the admin CLI to create keys for a project.
func (s *IdentityService) ListTenantProjects(ctx context.Context, tenantID string) ([]domain.Project, error) {
	projects, err := s.repo.ListProjectsForTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if projects == nil {
		projects = []domain.Project{}
	}
	return projects, nil
}

func slugify(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "project"
	}
	if len(slug) > 63 {
		slug = strings.Trim(slug[:63], "-")
	}
	return slug
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

func shortID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

func newSessionToken() (raw string, hash []byte, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", nil, err
	}
	raw = base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(raw))
	return raw, sum[:], nil
}

func newAPIKey() (prefix, raw string, hash []byte, err error) {
	var p [8]byte
	var s [32]byte
	if _, err := rand.Read(p[:]); err != nil {
		return "", "", nil, err
	}
	if _, err := rand.Read(s[:]); err != nil {
		return "", "", nil, err
	}
	prefix = hex.EncodeToString(p[:])
	raw = "trc_" + prefix + "_" + base64.RawURLEncoding.EncodeToString(s[:])
	sum := sha256.Sum256([]byte(raw))
	return prefix, raw, sum[:], nil
}

func parseAPIKeyPrefix(raw string) (string, bool) {
	rest, ok := strings.CutPrefix(raw, "trc_")
	if !ok {
		return "", false
	}
	prefix, secret, ok := strings.Cut(rest, "_")
	if !ok || len(prefix) != 16 || len(secret) < 32 {
		return "", false
	}
	return prefix, true
}

// ParseAPIKeyPrefix exposes key-format validation for tests.
func ParseAPIKeyPrefix(raw string) (string, bool) {
	return parseAPIKeyPrefix(raw)
}
