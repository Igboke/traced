// Console boot, shell, routing and shared interactions.

import { api, setUnauthorizedHandler } from "./api.js";
import { copyText, escapeHTML, formatVersion, shortId } from "./util.js";
import { brandMark, icon, showToast } from "./ui.js";
import { renderLogin } from "./views/login.js";
import { renderTraces } from "./views/traces.js";
import { renderTraceDetail } from "./views/traceDetail.js";
import { renderProjects } from "./views/projects.js";
import { renderKeys } from "./views/keys.js";
import { renderSettings } from "./views/settings.js";

const appEl = document.getElementById("app");
const ACTIVE_KEY = "traced.activeProject";

const state = {
  meta: { auth_enabled: false, version: "" },
  me: null,
  projects: [],
  activeProjectId: null,
  loginReason: "",
  pendingPath: null,
};

let routeController = null;
let routeCleanups = [];

function parseRoute(pathname) {
  if (pathname === "/" || pathname === "") return { name: "root", params: {} };
  if (pathname === "/login" || pathname === "/login/") return { name: "login", params: {} };
  if (pathname === "/projects" || pathname === "/projects/") {
    return { name: "projects", params: {} };
  }
  const detail = pathname.match(/^\/p\/([^/]+)\/traces\/([^/]+)\/?$/);
  if (detail) {
    return {
      name: "trace",
      params: {
        projectId: decodeURIComponent(detail[1]),
        traceId: decodeURIComponent(detail[2]),
      },
    };
  }
  const section = pathname.match(/^\/p\/([^/]+)\/(traces|keys|settings)\/?$/);
  if (section) {
    return {
      name: section[2],
      params: { projectId: decodeURIComponent(section[1]) },
    };
  }
  const bareProject = pathname.match(/^\/p\/([^/]+)\/?$/);
  if (bareProject) {
    return {
      name: "projectRoot",
      params: { projectId: decodeURIComponent(bareProject[1]) },
    };
  }
  return { name: "notfound", params: {} };
}

export function navigate(target, { replace = false } = {}) {
  if (replace) window.history.replaceState(window.history.state, "", target);
  else window.history.pushState({}, "", target);
  renderRoute();
}

function getActiveProject() {
  return state.projects.find((project) => project.id === state.activeProjectId) ?? null;
}

function resolveActiveProject(preferredId) {
  if (preferredId && state.projects.some((project) => project.id === preferredId)) {
    state.activeProjectId = preferredId;
  } else if (
    !state.activeProjectId ||
    !state.projects.some((project) => project.id === state.activeProjectId)
  ) {
    const stored = localStorage.getItem(ACTIVE_KEY);
    if (stored && state.projects.some((project) => project.id === stored)) {
      state.activeProjectId = stored;
    } else {
      state.activeProjectId = state.projects[0]?.id ?? null;
    }
  }
  if (state.activeProjectId) localStorage.setItem(ACTIVE_KEY, state.activeProjectId);
}

function projectOptionsHTML(selectedId) {
  const projects = state.projects ?? [];
  if (projects.length === 0) return "";
  const tenantIds = new Set(projects.map((project) => project.tenant_id));
  const option = (project) =>
    `<option value="${escapeHTML(project.id)}"${project.id === selectedId ? " selected" : ""}>${escapeHTML(project.name)}</option>`;

  if (tenantIds.size <= 1) return projects.map(option).join("");

  const order = [];
  const groups = new Map();
  for (const project of projects) {
    if (!groups.has(project.tenant_id)) {
      groups.set(project.tenant_id, []);
      order.push(project.tenant_id);
    }
    groups.get(project.tenant_id).push(project);
  }
  return order
    .map((tenantId) => {
      const list = groups.get(tenantId);
      const name = list[0]?.tenant_name || "Workspace";
      return `<optgroup label="${escapeHTML(name)}">${list.map(option).join("")}</optgroup>`;
    })
    .join("");
}

function shellHTML(route, activeProject) {
  const authEnabled = Boolean(state.meta.auth_enabled);
  const projectBase = activeProject ? `/p/${encodeURIComponent(activeProject.id)}` : null;
  const projectRoute = route.params?.projectId && activeProject?.id === route.params.projectId;
  const tracesActive = projectRoute && (route.name === "traces" || route.name === "trace");
  const keysActive = projectRoute && route.name === "keys";
  const settingsActive = projectRoute && route.name === "settings";
  const projectsActive = route.name === "projects";

  const projectNav = projectBase
    ? `
      <nav class="side-nav" aria-label="Project">
        <a class="side-link${tracesActive ? " active" : ""}" href="${projectBase}/traces" data-link${tracesActive ? ' aria-current="page"' : ""}>
          ${icon("traces")}<span>Traces</span>
        </a>
        ${
          authEnabled
            ? `<a class="side-link${keysActive ? " active" : ""}" href="${projectBase}/keys" data-link${keysActive ? ' aria-current="page"' : ""}>
                ${icon("keys")}<span>API keys</span>
              </a>`
            : ""
        }
        <a class="side-link${settingsActive ? " active" : ""}" href="${projectBase}/settings" data-link${settingsActive ? ' aria-current="page"' : ""}>
          ${icon("settings")}<span>Settings</span>
        </a>
      </nav>`
    : `<nav class="side-nav" aria-label="Project"><span class="side-empty">No projects available yet</span></nav>`;

  const footer = authEnabled
    ? `
      <div class="side-user">
        <span class="side-user-name">${escapeHTML(state.me?.user?.name || state.me?.user?.email || "Signed in")}</span>
        <span class="side-user-email">${escapeHTML(state.me?.user?.email || "")}</span>
        <button type="button" class="side-signout" id="signout-btn">${icon("logout")}<span>Sign out</span></button>
      </div>`
    : `
      <div class="side-user side-user-off">
        <span class="side-off-title">Authentication is off</span>
        <span class="side-off-copy">Single default project. Set <code>AUTH_ENABLED=true</code> for workspaces and scoped API keys.</span>
      </div>`;

  return `
    <a class="skip-link" href="#view">Skip to content</a>
    <div class="app-shell">
      <aside class="sidebar">
        <a class="brand" href="/" data-link>
          ${brandMark()}
          <span>Traced</span>
        </a>

        <div class="side-section">
          <label class="side-label" for="project-switcher">Project</label>
          ${
            activeProject
              ? `<div class="project-switch">
                  <select id="project-switcher" aria-label="Active project">${projectOptionsHTML(activeProject.id)}</select>
                </div>`
              : `<div class="side-empty">No project selected</div>`
          }
          ${projectNav}
        </div>

        <div class="side-section side-section-secondary">
          <a class="side-link${projectsActive ? " active" : ""}" href="/projects" data-link${projectsActive ? ' aria-current="page"' : ""}>
            ${icon("projects")}<span>All projects</span>
          </a>
          <a class="side-link" href="/docs/" target="_blank" rel="noopener">
            ${icon("external")}<span>API docs</span>
          </a>
        </div>

        <div class="side-foot">
          ${footer}
          <div class="side-version">Traced ${escapeHTML(formatVersion(state.meta.version))}</div>
        </div>
      </aside>
      <main class="main" id="main-content">
        <div id="view" class="view-root"></div>
      </main>
    </div>`;
}

function updateSidebarProjectSelect() {
  const select = document.getElementById("project-switcher");
  if (!select) return;
  const active = getActiveProject();
  select.innerHTML = projectOptionsHTML(active?.id);
  if (active) select.value = active.id;
}

function renderBootError(message) {
  appEl.innerHTML = `
    <div class="boot-error">
      <div class="boot-error-card panel">
        <span class="boot-error-mark">${brandMark()}</span>
        <h1>Could not open Traced</h1>
        <p>${escapeHTML(message)}</p>
        <button type="button" class="btn btn-primary" id="boot-retry">Retry</button>
      </div>
    </div>`;
  document.getElementById("boot-retry")?.addEventListener("click", () => window.location.reload());
}

async function fetchSessionData() {
  const me = await api.me();
  const projects = await api.listProjects();
  state.me = me;
  state.projects = projects;
}

function buildContext(route, signal) {
  const activeProject = getActiveProject();
  return {
    state,
    route,
    signal,
    query: new URLSearchParams(window.location.search),
    origin: window.location.origin,
    project: null,
    navigate,
    toast: showToast,
    onCleanup(fn) {
      routeCleanups.push(fn);
    },
    async reloadProjects() {
      state.projects = await api.listProjects();
      resolveActiveProject();
    },
    async completeLogin(email, password) {
      await api.login(email, password);
      await fetchSessionData();
      resolveActiveProject();
      const target =
        state.pendingPath && state.pendingPath.startsWith("/") && state.pendingPath !== "/login"
          ? state.pendingPath
          : "/";
      state.pendingPath = null;
      navigate(target, { replace: true });
    },
    refreshProjectSwitcher() {
      updateSidebarProjectSelect();
    },
  };
}

async function handleLogout() {
  try {
    await api.logout();
  } catch {
    // The cookie is cleared server-side when reachable; still drop local session state.
  }
  state.me = null;
  state.projects = [];
  state.activeProjectId = null;
  state.pendingPath = null;
  showToast("Signed out.");
  navigate("/login", { replace: true });
}

function notFoundView(container, { title, message, backHref, backLabel }) {
  container.innerHTML = `
    <section class="view">
      <div class="empty-state panel">
        <h2>${escapeHTML(title)}</h2>
        <p class="empty-copy">${escapeHTML(message)}</p>
        <a class="btn btn-secondary" href="${backHref}" data-link>${escapeHTML(backLabel)}</a>
      </div>
    </section>`;
}

function renderRoute() {
  if (routeController) routeController.abort();
  const cleanups = routeCleanups;
  routeCleanups = [];
  for (const cleanup of cleanups) {
    try {
      cleanup();
    } catch {
      // A cleanup failure should not block the next view.
    }
  }
  routeController = new AbortController();
  const signal = routeController.signal;
  const route = parseRoute(window.location.pathname);
  const authEnabled = Boolean(state.meta.auth_enabled);
  const loggedIn = !authEnabled || Boolean(state.me?.user);

  if (route.name === "login") {
    if (authEnabled && loggedIn) {
      navigate("/", { replace: true });
      return;
    }
    renderLogin(appEl, buildContext(route, signal));
    document.title = "Sign in · Traced";
    window.scrollTo(0, 0);
    return;
  }

  if (authEnabled && !loggedIn) {
    const current = window.location.pathname + window.location.search;
    if (current && current !== "/login") state.pendingPath = current;
    window.history.replaceState(window.history.state, "", "/login");
    renderLogin(appEl, buildContext({ name: "login", params: {} }, signal));
    document.title = "Sign in · Traced";
    window.scrollTo(0, 0);
    return;
  }

  if (route.name === "root") {
    if (state.projects.length > 0) {
      resolveActiveProject();
      navigate(`/p/${encodeURIComponent(state.activeProjectId)}/traces`, { replace: true });
    } else {
      navigate("/projects", { replace: true });
    }
    return;
  }

  if (route.name === "projectRoot") {
    navigate(`/p/${encodeURIComponent(route.params.projectId)}/traces`, { replace: true });
    return;
  }

  resolveActiveProject(route.params?.projectId);

  const activeProject = getActiveProject();
  appEl.innerHTML = shellHTML(route, activeProject);
  const view = document.getElementById("view");
  const ctx = buildContext(route, signal);

  document.getElementById("project-switcher")?.addEventListener(
    "change",
    (event) => {
      const projectId = event.target.value;
      if (projectId) navigate(`/p/${encodeURIComponent(projectId)}/traces`);
    },
    { signal },
  );
  document.getElementById("signout-btn")?.addEventListener("click", handleLogout, { signal });

  try {
    if (route.name === "projects") {
      renderProjects(view, ctx);
      document.title = "Projects · Traced";
    } else if (route.params?.projectId) {
      const project = state.projects.find((item) => item.id === route.params.projectId);
      if (!project) {
        notFoundView(view, {
          title: "Project not found",
          message:
            "This project does not exist, or your account is not a member of its workspace.",
          backHref: "/projects",
          backLabel: "All projects",
        });
        document.title = "Project not found · Traced";
      } else {
        ctx.project = project;
        if (route.name === "traces") {
          renderTraces(view, ctx);
          document.title = `${project.name} traces · Traced`;
        } else if (route.name === "trace") {
          renderTraceDetail(view, {
            ...ctx,
            traceId: route.params.traceId,
          });
          document.title = `Trace ${shortId(route.params.traceId)} · Traced`;
        } else if (route.name === "keys") {
          renderKeys(view, ctx);
          document.title = `API keys · ${project.name} · Traced`;
        } else if (route.name === "settings") {
          renderSettings(view, ctx);
          document.title = `Settings · ${project.name} · Traced`;
        }
      }
    } else {
      notFoundView(view, {
        title: "Page not found",
        message: "That page does not exist in the console.",
        backHref: "/",
        backLabel: "Back to traces",
      });
      document.title = "Not found · Traced";
    }
  } catch (error) {
    console.error(error);
    notFoundView(view, {
      title: "Something went wrong",
      message: "The console could not render this page. Reload to try again.",
      backHref: "/",
      backLabel: "Back to traces",
    });
  }
  window.scrollTo(0, 0);
}

async function handleCopyButton(button) {
  const value = button.dataset.copy ?? "";
  const ok = await copyText(value);
  if (!ok) {
    showToast("Could not copy — select the text manually.", "error");
    return;
  }
  showToast("Copied to clipboard.");
  const label = button.querySelector("span") ?? button;
  const original = label.dataset.copyOriginal ?? label.textContent;
  label.dataset.copyOriginal = original;
  label.textContent = "Copied";
  if (button._copyTimer) clearTimeout(button._copyTimer);
  button._copyTimer = setTimeout(() => {
    label.textContent = original;
    button._copyTimer = null;
  }, 1500);
}

function installGlobalListeners() {
  document.addEventListener("click", (event) => {
    const copyButton = event.target.closest("[data-copy]");
    if (copyButton) {
      event.preventDefault();
      handleCopyButton(copyButton);
      return;
    }
    const link = event.target.closest("a[data-link]");
    if (!link) return;
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
      return;
    }
    const href = link.getAttribute("href");
    if (!href || !href.startsWith("/") || href.startsWith("//")) return;
    event.preventDefault();
    navigate(href);
  });

  window.addEventListener("popstate", () => renderRoute());
}

setUnauthorizedHandler(() => {
  if (!state.meta?.auth_enabled) return;
  if (parseRoute(window.location.pathname).name === "login") return;
  state.pendingPath = window.location.pathname + window.location.search;
  state.loginReason = "Your session ended. Sign in again to continue.";
  state.me = null;
  state.projects = [];
  state.activeProjectId = null;
  navigate("/login", { replace: true });
});

async function init() {
  installGlobalListeners();
  try {
    state.meta = await api.meta();
    if (state.meta.auth_enabled) {
      try {
        await fetchSessionData();
      } catch (error) {
        if (error?.status === 401) {
          state.me = null;
          state.projects = [];
        } else {
          throw error;
        }
      }
    } else {
      state.me = { auth_enabled: false, user: null, memberships: [] };
      state.projects = await api.listProjects();
    }
  } catch (error) {
    renderBootError(error?.message || "The Traced API did not respond.");
    return;
  }
  resolveActiveProject();
  renderRoute();
}

init();
