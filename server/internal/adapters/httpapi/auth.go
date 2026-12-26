package httpapi

import (
	"net/http"
	"strings"

	"traced/internal/domain"
)

const sessionCookieName = "traced_session"

// apiKeyFromRequest extracts a project key from X-API-Key or Authorization: Bearer.
func apiKeyFromRequest(r *http.Request) (string, bool) {
	if raw := strings.TrimSpace(r.Header.Get("X-API-Key")); raw != "" {
		return raw, true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return "", false
	}
	fields := strings.Fields(auth)
	if len(fields) == 2 && strings.EqualFold(fields[0], "bearer") {
		return fields[1], true
	}
	return "", true
}

func sessionTokenFromRequest(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (h *Handler) fail(w http.ResponseWriter, err error) bool {
	h.writeServiceError(w, err)
	return false
}

// requireIngestProject resolves the project for native and OTLP ingestion.
func (h *Handler) requireIngestProject(w http.ResponseWriter, r *http.Request) (domain.Project, bool) {
	if !h.authEnabled {
		return h.defaultProj, true
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return domain.Project{}, false
	}
	raw, present := apiKeyFromRequest(r)
	if !present || raw == "" {
		return domain.Project{}, h.fail(w, domain.ErrUnauthorized)
	}
	principal, err := h.identity.ResolveAPIKey(r.Context(), raw)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	if !principal.HasScope(domain.ScopeIngest) {
		return domain.Project{}, h.fail(w, domain.ErrForbidden)
	}
	project, err := h.identity.ProjectByID(r.Context(), principal.ProjectID)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	return project, true
}

// requireReadProjectV1 resolves the project for the legacy GET /traces endpoints.
func (h *Handler) requireReadProjectV1(w http.ResponseWriter, r *http.Request) (domain.Project, bool) {
	if !h.authEnabled {
		return h.defaultProj, true
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return domain.Project{}, false
	}
	if raw, present := apiKeyFromRequest(r); present {
		if raw == "" {
			return domain.Project{}, h.fail(w, domain.ErrUnauthorized)
		}
		principal, err := h.identity.ResolveAPIKey(r.Context(), raw)
		if err != nil {
			return domain.Project{}, h.fail(w, err)
		}
		if !principal.HasScope(domain.ScopeRead) {
			return domain.Project{}, h.fail(w, domain.ErrForbidden)
		}
		project, err := h.identity.ProjectByID(r.Context(), principal.ProjectID)
		if err != nil {
			return domain.Project{}, h.fail(w, err)
		}
		return project, true
	}

	token := sessionTokenFromRequest(r)
	if token == "" {
		return domain.Project{}, h.fail(w, domain.ErrUnauthorized)
	}
	user, err := h.identity.AuthenticateSession(r.Context(), token)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	if projectID := strings.TrimSpace(r.Header.Get("X-Traced-Project")); projectID != "" {
		project, _, err := h.identity.ProjectAccess(r.Context(), user.ID, projectID)
		if err != nil {
			return domain.Project{}, h.fail(w, err)
		}
		return project, true
	}
	projects, err := h.identity.ListProjects(r.Context(), user.ID)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	switch len(projects) {
	case 0:
		return domain.Project{}, h.fail(w, domain.ErrForbidden)
	case 1:
		return projects[0], true
	default:
		h.writeServiceError(w, domain.NewValidationError("project context required: set X-Traced-Project header or use /api/v1/projects/{project_id}/traces"))
		return domain.Project{}, false
	}
}

// requireProjectReadV2 resolves a project for /api/v1/projects/{id}/traces endpoints. API
// keys must match the path project; sessions must be members of the project's tenant.
func (h *Handler) requireProjectReadV2(w http.ResponseWriter, r *http.Request, projectID string) (domain.Project, bool) {
	if !h.authEnabled {
		if projectID != h.defaultProj.ID {
			return domain.Project{}, h.fail(w, domain.ErrNotFound)
		}
		return h.defaultProj, true
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return domain.Project{}, false
	}
	if raw, present := apiKeyFromRequest(r); present {
		if raw == "" {
			return domain.Project{}, h.fail(w, domain.ErrUnauthorized)
		}
		principal, err := h.identity.ResolveAPIKey(r.Context(), raw)
		if err != nil {
			return domain.Project{}, h.fail(w, err)
		}
		if !principal.HasScope(domain.ScopeRead) {
			return domain.Project{}, h.fail(w, domain.ErrForbidden)
		}
		if principal.ProjectID != projectID {
			return domain.Project{}, h.fail(w, domain.ErrForbidden)
		}
		project, err := h.identity.ProjectByID(r.Context(), principal.ProjectID)
		if err != nil {
			return domain.Project{}, h.fail(w, err)
		}
		return project, true
	}

	token := sessionTokenFromRequest(r)
	if token == "" {
		return domain.Project{}, h.fail(w, domain.ErrUnauthorized)
	}
	user, err := h.identity.AuthenticateSession(r.Context(), token)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	project, _, err := h.identity.ProjectAccess(r.Context(), user.ID, projectID)
	if err != nil {
		return domain.Project{}, h.fail(w, err)
	}
	return project, true
}

// requireSessionUser guards tenant/project/key management endpoints. Only dashboard sessions
// are accepted; project API keys cannot manage tenancy.
func (h *Handler) requireSessionUser(w http.ResponseWriter, r *http.Request) (domain.User, bool) {
	if !h.authEnabled {
		writeError(w, http.StatusForbidden, "authentication is disabled; set AUTH_ENABLED=true to manage tenants, projects, and API keys")
		return domain.User{}, false
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return domain.User{}, false
	}
	token := sessionTokenFromRequest(r)
	if token == "" {
		return domain.User{}, h.fail(w, domain.ErrUnauthorized)
	}
	user, err := h.identity.AuthenticateSession(r.Context(), token)
	if err != nil {
		return domain.User{}, h.fail(w, err)
	}
	return user, true
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, token string) {
	maxAge := int(h.sessionTTL.Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) handleMeta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, metaResponse{AuthEnabled: h.authEnabled, Version: h.version})
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !h.authEnabled {
		writeError(w, http.StatusForbidden, "authentication is disabled; set AUTH_ENABLED=true to enable login")
		return
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	var req loginRequest
	if err := decodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		h.writeDomainError(w, err)
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		h.writeServiceError(w, domain.NewValidationError("email and password are required"))
		return
	}
	user, token, err := h.identity.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	h.setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, toUserResponse(user))
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if h.authEnabled && h.identity != nil {
		if token := sessionTokenFromRequest(r); token != "" {
			_ = h.identity.Logout(r.Context(), token)
		}
	}
	h.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	if !h.authEnabled {
		writeJSON(w, http.StatusOK, meResponse{AuthEnabled: false, Memberships: []membershipResponse{}})
		return
	}
	if h.identity == nil {
		h.logger.Error("auth enabled without identity service")
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	token := sessionTokenFromRequest(r)
	if token == "" {
		h.writeServiceError(w, domain.ErrUnauthorized)
		return
	}
	user, err := h.identity.AuthenticateSession(r.Context(), token)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	memberships, err := h.identity.ListMemberships(r.Context(), user.ID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	resp := meResponse{
		AuthEnabled: true,
		User:        ptr(toUserResponse(user)),
		Memberships: toMembershipResponses(memberships),
	}
	writeJSON(w, http.StatusOK, resp)
}
