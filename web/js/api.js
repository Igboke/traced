// Thin typed-ish wrapper around the Traced HTTP API. All requests are same-origin so the
// browser shares the session cookie and nginx handles proxying.

export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

let unauthorizedHandler = null;

export function setUnauthorizedHandler(handler) {
  unauthorizedHandler = handler;
}

async function request(method, path, { body, redirectOn401 = true, signal } = {}) {
  const headers = { Accept: "application/json" };
  const init = { method, headers, credentials: "same-origin", signal };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }

  let response;
  try {
    response = await fetch(path, init);
  } catch (error) {
    if (error && error.name === "AbortError") throw error;
    throw new ApiError(0, "Could not reach the Traced API. Check that the server is running.");
  }

  const text = await response.text();
  let payload = null;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = null;
    }
  }

  if (!response.ok) {
    const message =
      payload && typeof payload.error === "string"
        ? payload.error
        : `Request failed with HTTP ${response.status}.`;
    if (response.status === 401 && redirectOn401 && unauthorizedHandler) {
      unauthorizedHandler();
    }
    throw new ApiError(response.status, message);
  }

  return payload;
}

export const api = {
  meta(signal) {
    return request("GET", "/api/v1/meta", { redirectOn401: false, signal });
  },
  me(signal) {
    return request("GET", "/api/v1/auth/me", { redirectOn401: false, signal });
  },
  login(email, password, signal) {
    return request("POST", "/api/v1/auth/login", {
      body: { email, password },
      redirectOn401: false,
      signal,
    });
  },
  logout(signal) {
    return request("POST", "/api/v1/auth/logout", { redirectOn401: false, signal });
  },
  listProjects(signal) {
    return request("GET", "/api/v1/projects", { signal }).then((payload) => payload?.projects ?? []);
  },
  getProject(projectId, signal) {
    return request("GET", `/api/v1/projects/${encodeURIComponent(projectId)}`, { signal });
  },
  createProject(payload, signal) {
    return request("POST", "/api/v1/projects", { body: payload, signal });
  },
  updateProject(projectId, payload, signal) {
    return request("PATCH", `/api/v1/projects/${encodeURIComponent(projectId)}`, {
      body: payload,
      signal,
    });
  },
  listTraces(projectId, params, signal) {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(params || {})) {
      if (value === undefined || value === null || value === "") continue;
      query.set(key, String(value));
    }
    const suffix = query.toString() ? `?${query.toString()}` : "";
    return request(
      "GET",
      `/api/v1/projects/${encodeURIComponent(projectId)}/traces${suffix}`,
      { signal },
    );
  },
  getTrace(projectId, traceId, signal) {
    return request(
      "GET",
      `/api/v1/projects/${encodeURIComponent(projectId)}/traces/${encodeURIComponent(traceId)}`,
      { signal },
    );
  },
  listAPIKeys(projectId, signal) {
    return request(
      "GET",
      `/api/v1/projects/${encodeURIComponent(projectId)}/api-keys`,
      { signal },
    ).then((payload) => payload?.keys ?? []);
  },
  createAPIKey(projectId, payload, signal) {
    return request(
      "POST",
      `/api/v1/projects/${encodeURIComponent(projectId)}/api-keys`,
      { body: payload, signal },
    );
  },
  revokeAPIKey(projectId, keyId, signal) {
    return request(
      "DELETE",
      `/api/v1/projects/${encodeURIComponent(projectId)}/api-keys/${encodeURIComponent(keyId)}`,
      { signal },
    );
  },
};
