package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"traced/internal/domain"
)

func scanOptionalInt64(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	out := v.Int64
	return &out
}

func nullableArg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableTime(v *time.Time) any {
	if v == nil {
		return nil
	}
	return *v
}

func (s *Store) CreateTenant(ctx context.Context, tenant domain.Tenant) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO tenants (id, name, slug, created_at)
		VALUES ($1::text::uuid, $2, $3, $4)
	`, tenant.ID, tenant.Name, tenant.Slug, tenant.CreatedAt)
	if err != nil {
		return mapError(fmt.Errorf("insert tenant: %w", err))
	}
	return nil
}

func (s *Store) GetTenant(ctx context.Context, id string) (domain.Tenant, bool, error) {
	var tenant domain.Tenant
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, slug, created_at FROM tenants WHERE id = $1::text::uuid
	`, id).Scan(&tenant.ID, &tenant.Name, &tenant.Slug, &tenant.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Tenant{}, false, nil
	}
	if err != nil {
		return domain.Tenant{}, false, fmt.Errorf("get tenant: %w", err)
	}
	return tenant, true, nil
}

func (s *Store) ListTenants(ctx context.Context) ([]domain.Tenant, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, slug, created_at FROM tenants ORDER BY name ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	defer rows.Close()
	var out []domain.Tenant
	for rows.Next() {
		var t domain.Tenant
		if err := rows.Scan(&t.ID, &t.Name, &t.Slug, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan tenant: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) ListMemberships(ctx context.Context, userID string) ([]domain.Membership, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text, t.name, t.slug, m.role
		FROM tenant_memberships m
		JOIN tenants t ON t.id = m.tenant_id
		WHERE m.user_id = $1::text::uuid
		ORDER BY t.name ASC, t.id ASC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	defer rows.Close()
	var out []domain.Membership
	for rows.Next() {
		var m domain.Membership
		if err := rows.Scan(&m.TenantID, &m.TenantName, &m.TenantSlug, &m.Role); err != nil {
			return nil, fmt.Errorf("scan membership: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) AddMembership(ctx context.Context, tenantID, userID, role string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO tenant_memberships (tenant_id, user_id, role)
		VALUES ($1::text::uuid, $2::text::uuid, $3)
	`, tenantID, userID, role)
	if err != nil {
		return mapError(fmt.Errorf("insert membership: %w", err))
	}
	return nil
}

func (s *Store) GetMembership(ctx context.Context, tenantID, userID string) (string, bool, error) {
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT role FROM tenant_memberships WHERE tenant_id = $1::text::uuid AND user_id = $2::text::uuid
	`, tenantID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get membership: %w", err)
	}
	return role, true, nil
}

func (s *Store) CreateUser(ctx context.Context, user domain.User) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO users (id, email, name, password_hash, created_at)
		VALUES ($1::text::uuid, $2, $3, $4, $5)
	`, user.ID, user.Email, user.Name, user.PasswordHash, user.CreatedAt)
	if err != nil {
		return mapError(fmt.Errorf("insert user: %w", err))
	}
	return nil
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (domain.User, bool, error) {
	var user domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, email, name, password_hash, created_at
		FROM users WHERE email = $1
	`, email).Scan(&user.ID, &user.Email, &user.Name, &user.PasswordHash, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, false, nil
	}
	if err != nil {
		return domain.User{}, false, fmt.Errorf("get user by email: %w", err)
	}
	return user, true, nil
}

func (s *Store) GetUserByID(ctx context.Context, id string) (domain.User, bool, error) {
	var user domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, email, name, password_hash, created_at
		FROM users WHERE id = $1::text::uuid
	`, id).Scan(&user.ID, &user.Email, &user.Name, &user.PasswordHash, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, false, nil
	}
	if err != nil {
		return domain.User{}, false, fmt.Errorf("get user: %w", err)
	}
	return user, true, nil
}

func (s *Store) CreateProject(ctx context.Context, project domain.Project) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO projects (id, tenant_id, name, slug, retention_seconds, created_at, updated_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3, $4, $5, $6, $7)
	`, project.ID, project.TenantID, project.Name, project.Slug,
		nullableArg(project.RetentionSeconds), project.CreatedAt, project.UpdatedAt)
	if err != nil {
		return mapError(fmt.Errorf("insert project: %w", err))
	}
	return nil
}

func scanProject(row pgx.Row, withTenant, withRole bool) (domain.Project, error) {
	var project domain.Project
	var retention pgtype.Int8
	var err error
	if withRole {
		err = row.Scan(&project.ID, &project.TenantID, &project.TenantName, &project.Name,
			&project.Slug, &retention, &project.CreatedAt, &project.UpdatedAt, &project.Role)
	} else if withTenant {
		err = row.Scan(&project.ID, &project.TenantID, &project.TenantName, &project.Name,
			&project.Slug, &retention, &project.CreatedAt, &project.UpdatedAt)
	} else {
		project.TenantName = "Default"
		err = row.Scan(&project.ID, &project.TenantID, &project.Name, &project.Slug,
			&retention, &project.CreatedAt, &project.UpdatedAt)
	}
	project.RetentionSeconds = scanOptionalInt64(retention)
	return project, err
}

func (s *Store) GetProject(ctx context.Context, id string) (domain.Project, bool, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT p.id::text, p.tenant_id::text, t.name, p.name, p.slug,
		       p.retention_seconds, p.created_at, p.updated_at
		FROM projects p
		JOIN tenants t ON t.id = p.tenant_id
		WHERE p.id = $1::text::uuid
	`, id)
	project, err := scanProject(row, true, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Project{}, false, nil
	}
	if err != nil {
		return domain.Project{}, false, fmt.Errorf("get project: %w", err)
	}
	return project, true, nil
}

func (s *Store) ListProjectsForTenant(ctx context.Context, tenantID string) ([]domain.Project, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.tenant_id::text, t.name, p.name, p.slug,
		       p.retention_seconds, p.created_at, p.updated_at
		FROM projects p
		JOIN tenants t ON t.id = p.tenant_id
		WHERE p.tenant_id = $1::text::uuid
		ORDER BY p.name ASC, p.id ASC
	`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list tenant projects: %w", err)
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		var p domain.Project
		var retention pgtype.Int8
		if err := rows.Scan(&p.ID, &p.TenantID, &p.TenantName, &p.Name, &p.Slug,
			&retention, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		p.RetentionSeconds = scanOptionalInt64(retention)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListProjectsForUser(ctx context.Context, userID string) ([]domain.Project, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.tenant_id::text, t.name, p.name, p.slug,
		       p.retention_seconds, p.created_at, p.updated_at, m.role
		FROM projects p
		JOIN tenants t ON t.id = p.tenant_id
		JOIN tenant_memberships m ON m.tenant_id = p.tenant_id AND m.user_id = $1::text::uuid
		ORDER BY t.name ASC, p.name ASC, p.id ASC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list projects for user: %w", err)
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		var p domain.Project
		var retention pgtype.Int8
		if err := rows.Scan(&p.ID, &p.TenantID, &p.TenantName, &p.Name, &p.Slug,
			&retention, &p.CreatedAt, &p.UpdatedAt, &p.Role); err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		p.RetentionSeconds = scanOptionalInt64(retention)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProject(ctx context.Context, id string, update domain.ProjectUpdate) (domain.Project, error) {
	sets := make([]string, 0, 4)
	args := []any{id}
	if update.Name != nil {
		args = append(args, *update.Name)
		sets = append(sets, fmt.Sprintf("name = $%d", len(args)))
	}
	if update.Slug != nil {
		args = append(args, *update.Slug)
		sets = append(sets, fmt.Sprintf("slug = $%d", len(args)))
	}
	if update.RetentionSet {
		args = append(args, nullableArg(update.RetentionSeconds))
		sets = append(sets, fmt.Sprintf("retention_seconds = $%d", len(args)))
	}
	sets = append(sets, "updated_at = now()")
	tag, err := s.pool.Exec(ctx, "UPDATE projects SET "+strings.Join(sets, ", ")+" WHERE id = $1::text::uuid", args...)
	if err != nil {
		return domain.Project{}, mapError(fmt.Errorf("update project: %w", err))
	}
	if tag.RowsAffected() == 0 {
		return domain.Project{}, domain.ErrNotFound
	}
	project, found, err := s.GetProject(ctx, id)
	if err != nil {
		return domain.Project{}, err
	}
	if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	return project, nil
}

func (s *Store) EnsureDefaultProject(ctx context.Context, project domain.Project) (domain.Project, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Project{}, fmt.Errorf("begin default project transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO tenants (id, name, slug, created_at)
		VALUES ($1::text::uuid, 'Default', 'default', $2)
		ON CONFLICT (id) DO NOTHING
	`, project.TenantID, project.CreatedAt); err != nil {
		return domain.Project{}, fmt.Errorf("ensure default tenant: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO projects (id, tenant_id, name, slug, retention_seconds, created_at, updated_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET
			retention_seconds = EXCLUDED.retention_seconds,
			updated_at = now()
	`, project.ID, project.TenantID, project.Name, project.Slug,
		nullableArg(project.RetentionSeconds), project.CreatedAt, project.UpdatedAt); err != nil {
		return domain.Project{}, mapError(fmt.Errorf("ensure default project: %w", err))
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Project{}, fmt.Errorf("commit default project: %w", err)
	}
	result, found, err := s.GetProject(ctx, project.ID)
	if err != nil {
		return domain.Project{}, err
	}
	if !found {
		return domain.Project{}, domain.ErrNotFound
	}
	return result, nil
}

func (s *Store) CreateAPIKey(ctx context.Context, key domain.APIKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO api_keys (id, project_id, name, key_prefix, key_hash, scopes, created_at, last_used_at, revoked_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3, $4, $5, $6, $7, $8, $9)
	`, key.ID, key.ProjectID, key.Name, key.KeyPrefix, key.KeyHash, key.Scopes,
		key.CreatedAt, nullableTime(key.LastUsedAt), nullableTime(key.RevokedAt))
	if err != nil {
		return mapError(fmt.Errorf("insert api key: %w", err))
	}
	return nil
}

func scanAPIKey(row pgx.Row) (domain.APIKey, error) {
	var key domain.APIKey
	var lastUsed, revoked pgtype.Timestamptz
	err := row.Scan(&key.ID, &key.ProjectID, &key.Name, &key.KeyPrefix, &key.KeyHash,
		&key.Scopes, &key.CreatedAt, &lastUsed, &revoked)
	if lastUsed.Valid {
		t := lastUsed.Time
		key.LastUsedAt = &t
	}
	if revoked.Valid {
		t := revoked.Time
		key.RevokedAt = &t
	}
	return key, err
}

func (s *Store) GetAPIKeyByPrefix(ctx context.Context, prefix string) (domain.APIKey, bool, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id::text, project_id::text, name, key_prefix, key_hash, scopes,
		       created_at, last_used_at, revoked_at
		FROM api_keys WHERE key_prefix = $1
	`, prefix)
	key, err := scanAPIKey(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.APIKey{}, false, nil
	}
	if err != nil {
		return domain.APIKey{}, false, fmt.Errorf("get api key: %w", err)
	}
	return key, true, nil
}

func (s *Store) ListAPIKeys(ctx context.Context, projectID string) ([]domain.APIKey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, project_id::text, name, key_prefix, ''::bytea, scopes,
		       created_at, last_used_at, revoked_at
		FROM api_keys
		WHERE project_id = $1::text::uuid
		ORDER BY created_at DESC, id ASC
	`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()
	var out []domain.APIKey
	for rows.Next() {
		key, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

func (s *Store) RevokeAPIKey(ctx context.Context, projectID, keyID string, revokedAt time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE api_keys SET revoked_at = $3
		WHERE id = $1::text::uuid AND project_id = $2::text::uuid AND revoked_at IS NULL
	`, keyID, projectID, revokedAt)
	if err != nil {
		return false, fmt.Errorf("revoke api key: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) TouchAPIKey(ctx context.Context, keyID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, "UPDATE api_keys SET last_used_at = $2 WHERE id = $1::text::uuid", keyID, at)
	return err
}

func (s *Store) CreateSession(ctx context.Context, session domain.Session) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, created_at, expires_at)
		VALUES ($1, $2::text::uuid, $3, $4)
	`, session.TokenHash, session.UserID, session.CreatedAt, session.ExpiresAt)
	if err != nil {
		return mapError(fmt.Errorf("insert session: %w", err))
	}
	return nil
}

func (s *Store) GetSessionUser(ctx context.Context, tokenHash []byte, now time.Time) (domain.User, bool, error) {
	var user domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.name, u.password_hash, u.created_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > $2
	`, tokenHash, now).Scan(&user.ID, &user.Email, &user.Name, &user.PasswordHash, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, false, nil
	}
	if err != nil {
		return domain.User{}, false, fmt.Errorf("get session user: %w", err)
	}
	return user, true, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM sessions WHERE token_hash = $1", tokenHash)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, "DELETE FROM sessions WHERE expires_at <= $1", now)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
