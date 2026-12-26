package httpapi

import (
	"net/http"
	"strings"

	"traced/internal/domain"
)

func (h *Handler) handleListTenants(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	memberships, err := h.identity.ListMemberships(r.Context(), user.ID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tenantListResponse{Tenants: toMembershipResponses(memberships)})
}

func (h *Handler) handleListProjects(w http.ResponseWriter, r *http.Request) {
	if !h.authEnabled {
		writeJSON(w, http.StatusOK, projectListResponse{Projects: toProjectResponses([]domain.Project{h.defaultProj})})
		return
	}
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	projects, err := h.identity.ListProjects(r.Context(), user.ID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectListResponse{Projects: toProjectResponses(projects)})
}

func (h *Handler) handleGetProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("project_id")
	if !h.authEnabled {
		if projectID != h.defaultProj.ID {
			h.writeServiceError(w, domain.ErrNotFound)
			return
		}
		writeJSON(w, http.StatusOK, toProjectResponse(h.defaultProj))
		return
	}
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	project, _, err := h.identity.ProjectAccess(r.Context(), user.ID, projectID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toProjectResponse(project))
}

func (h *Handler) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req createProjectRequest
	if err := decodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		h.writeDomainError(w, err)
		return
	}
	if strings.TrimSpace(req.TenantID) == "" {
		h.writeServiceError(w, domain.NewValidationError("tenant_id is required"))
		return
	}
	project, err := h.identity.CreateProject(r.Context(), user.ID, req.TenantID, req.Name, req.Slug, req.RetentionSeconds)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toProjectResponse(project))
}

func (h *Handler) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req updateProjectRequest
	if err := decodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		h.writeDomainError(w, err)
		return
	}
	update, err := req.toDomain()
	if err != nil {
		h.writeDomainError(w, err)
		return
	}
	project, err := h.identity.UpdateProject(r.Context(), user.ID, r.PathValue("project_id"), update)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toProjectResponse(project))
}

func (h *Handler) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	keys, err := h.identity.ListAPIKeys(r.Context(), user.ID, r.PathValue("project_id"))
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	resp := make([]apiKeyResponse, len(keys))
	for i, key := range keys {
		resp[i] = toAPIKeyResponse(key)
	}
	writeJSON(w, http.StatusOK, apiKeyListResponse{Keys: resp})
}

func (h *Handler) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req createAPIKeyRequest
	if err := decodeJSON(w, r, h.maxBodyBytes, &req); err != nil {
		h.writeDomainError(w, err)
		return
	}
	key, raw, err := h.identity.CreateAPIKey(r.Context(), user.ID, r.PathValue("project_id"), req.Name, req.Scopes)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiKeyCreatedResponse{
		apiKeyResponse: toAPIKeyResponse(key),
		Key:            raw,
	})
}

func (h *Handler) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireSessionUser(w, r)
	if !ok {
		return
	}
	if err := h.identity.RevokeAPIKey(r.Context(), user.ID, r.PathValue("project_id"), r.PathValue("key_id")); err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}
