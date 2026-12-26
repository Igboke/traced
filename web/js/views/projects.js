// Projects view: all projects grouped by workspace, plus project creation.

import { api } from "../api.js";
import {
  escapeHTML,
  formatRetention,
  parseRetentionForm,
  retentionFormFromSeconds,
  retentionSentence,
  roleCanAdminister,
} from "../util.js";
import { codeBlock, icon, openModal, showToast } from "../ui.js";

export function retentionFieldHTML(prefix, seconds) {
  const form = retentionFormFromSeconds(seconds);
  const options = [
    ["30d", "30 days"],
    ["7d", "7 days"],
    ["24h", "24 hours"],
    ["1h", "1 hour"],
    ["forever", "Keep forever"],
    ["custom", "Custom seconds"],
  ];
  return `
    <div class="field">
      <label for="${prefix}-retention">Retention</label>
      <select id="${prefix}-retention" name="retention" data-retention-select>
        ${options
          .map(
            ([value, label]) =>
              `<option value="${value}"${form.mode === value ? " selected" : ""}>${label}</option>`,
          )
          .join("")}
      </select>
      <span class="field-hint" data-retention-hint></span>
    </div>
    <div class="field" data-retention-custom${form.mode === "custom" ? "" : " hidden"}>
      <label for="${prefix}-retention-custom">Retention in seconds</label>
      <input id="${prefix}-retention-custom" name="retention_custom" type="text" inputmode="numeric" value="${escapeHTML(form.customSeconds)}" placeholder="e.g. 172800" autocomplete="off">
      <span class="field-hint">Between 1 second and about 285 years.</span>
    </div>`;
}

export function bindRetentionField(root, { onChange } = {}) {
  const select = root.querySelector("[data-retention-select]");
  const customWrap = root.querySelector("[data-retention-custom]");
  const customInput = root.querySelector('[name="retention_custom"]');
  const hint = root.querySelector("[data-retention-hint]");
  if (!select) return { read: () => ({ ok: true, seconds: null }), sync: () => {} };

  const sync = () => {
    const mode = select.value;
    if (customWrap) customWrap.hidden = mode !== "custom";
    const parsed = parseRetentionForm(mode, customInput?.value);
    if (hint) {
      hint.textContent = parsed.ok
        ? retentionSentence(parsed.seconds)
        : parsed.error;
      hint.classList.toggle("field-hint-error", !parsed.ok);
    }
    return parsed;
  };
  select.addEventListener("change", () => {
    sync();
    onChange?.();
  });
  customInput?.addEventListener("input", () => {
    sync();
    onChange?.();
  });
  sync();
  return {
    read: () => sync(),
    sync,
  };
}

function buildProjectRows(projects, authEnabled, canEditRetention) {
  return projects
    .map((project) => {
      const openHref = `/p/${encodeURIComponent(project.id)}/traces`;
      return `
        <div class="project-row">
          <div class="project-main">
            <a class="project-name" href="${openHref}" data-link>${escapeHTML(project.name)}</a>
            <span class="project-slug mono">${escapeHTML(project.slug)}</span>
          </div>
          <div class="project-retention">${escapeHTML(formatRetention(project.retention_seconds))}</div>
          <div class="project-actions">
            <a class="btn btn-small btn-secondary" href="${openHref}" data-link>Open traces</a>
            ${authEnabled ? `<a class="btn btn-small btn-ghost" href="/p/${encodeURIComponent(project.id)}/keys" data-link>API keys</a>` : ""}
            <a class="btn btn-small btn-ghost" href="/p/${encodeURIComponent(project.id)}/settings" data-link>Settings</a>
          </div>
        </div>`;
    })
    .join("");
}

function openCreateProjectDialog(ctx) {
  const { state } = ctx;
  const adminMemberships = (state.me?.memberships ?? []).filter((m) => roleCanAdminister(m.role));
  if (adminMemberships.length === 0) {
    showToast("Only workspace owners and admins can create projects.", "error");
    return;
  }

  openModal({
    title: "New project",
    description: "Projects keep traces, API keys, and retention isolated inside a workspace.",
    bodyHTML: `
      <form id="create-project-form" class="form-stack" novalidate>
        <div class="field">
          <label for="create-project-tenant">Workspace</label>
          <select id="create-project-tenant" name="tenant_id" required>
            ${adminMemberships
              .map(
                (membership) =>
                  `<option value="${escapeHTML(membership.tenant_id)}">${escapeHTML(membership.tenant_name)} (${escapeHTML(membership.tenant_slug)})</option>`,
              )
              .join("")}
          </select>
        </div>
        <div class="field">
          <label for="create-project-name">Name</label>
          <input id="create-project-name" name="name" type="text" maxlength="128" required placeholder="checkout-service" autocomplete="off">
        </div>
        <div class="field">
          <label for="create-project-slug">Slug <span class="optional">optional</span></label>
          <input id="create-project-slug" name="slug" type="text" maxlength="63" placeholder="Generated from the name" autocomplete="off">
          <span class="field-hint">Lowercase letters, digits, and hyphens.</span>
        </div>
        ${retentionFieldHTML("create-project", 30 * 24 * 60 * 60)}
        <p class="form-error" data-form-error role="alert" hidden></p>
        <div class="modal-actions">
          <button type="button" class="btn btn-secondary" data-modal-cancel>Cancel</button>
          <button type="submit" class="btn btn-primary" data-submit>Create project</button>
        </div>
      </form>`,
    onMount(dialog, close, signal) {
      const form = dialog.querySelector("#create-project-form");
      const retention = bindRetentionField(form);
      const errorEl = form.querySelector("[data-form-error]");
      const submit = form.querySelector("[data-submit]");

      dialog.querySelector("[data-modal-cancel]").addEventListener("click", close, { signal });

      const showError = (message) => {
        errorEl.textContent = message;
        errorEl.hidden = !message;
      };

      form.addEventListener(
        "submit",
        async (event) => {
          event.preventDefault();
          showError("");
          const data = new FormData(form);
          const name = String(data.get("name") ?? "").trim();
          if (!name) {
            showError("Name is required.");
            form.querySelector("#create-project-name").focus();
            return;
          }
          const parsed = retention.read();
          if (!parsed.ok) {
            showError(parsed.error);
            return;
          }
          const payload = {
            tenant_id: String(data.get("tenant_id") ?? ""),
            name,
            retention_seconds: parsed.seconds,
          };
          const slug = String(data.get("slug") ?? "").trim();
          if (slug) payload.slug = slug;

          submit.disabled = true;
          submit.textContent = "Creating…";
          try {
            const project = await api.createProject(payload, signal);
            close();
            showToast(`Project “${project.name}” created.`);
            await ctx.reloadProjects();
            ctx.navigate(`/p/${encodeURIComponent(project.id)}/traces`);
          } catch (error) {
            if (error?.name === "AbortError") return;
            submit.disabled = false;
            submit.textContent = "Create project";
            if (error?.status === 401) return;
            const message =
              error?.status === 403
                ? "Only workspace owners and admins can create projects."
                : error?.status === 409
                  ? "A project with that slug already exists in this workspace."
                  : error?.message || "Could not create the project.";
            showError(message);
          }
        },
        { signal },
      );
    },
  });
}

export function renderProjects(container, ctx) {
  const { state } = ctx;
  const authEnabled = Boolean(state.meta?.auth_enabled);
  const projects = state.projects ?? [];
  const memberships = state.me?.memberships ?? [];
  const canCreate = authEnabled && memberships.some((m) => roleCanAdminister(m.role));

  const header = `
    <header class="page-head">
      <div>
        <h1>Projects</h1>
        <p class="page-sub">Workspaces group people; projects isolate traces, keys, and retention.</p>
      </div>
      ${
        canCreate
          ? `<div class="head-actions"><button type="button" class="btn btn-primary" id="new-project-btn">${icon("plus")}<span>New project</span></button></div>`
          : ""
      }
    </header>`;

  let content = "";
  if (!authEnabled) {
    content = `
      <div class="notice notice-info">
        ${icon("lock")}
        <div><strong>Authentication is off.</strong> This instance runs in single-project compatibility mode. Set <code>AUTH_ENABLED=true</code>, connect PostgreSQL, and restart to add workspaces, users, and scoped API keys.</div>
      </div>
      <div class="tenant-group">
        <div class="tenant-head">
          <h2>${escapeHTML(projects[0]?.tenant_name || "Default workspace")}</h2>
          <span class="tenant-slug mono">default</span>
          <span class="role-chip" title="Your role in this workspace">owner</span>
        </div>
        <div class="project-table panel">
          <div class="project-columns" aria-hidden="true"><div>Project</div><div>Retention</div><div></div></div>
          ${buildProjectRows(projects, false, true)}
        </div>
      </div>`;
  } else if (projects.length === 0) {
    content = `
      <div class="empty-state panel">
        <h2>No projects yet</h2>
        <p class="empty-copy">Create a project inside one of your workspaces, or run <code>traced admin create-project</code> from the API container if you are setting up the instance.</p>
        ${canCreate ? `<button type="button" class="btn btn-primary" data-new-project>${icon("plus")}<span>New project</span></button>` : `<p class="empty-copy muted">Your role lets you view workspace projects; an owner or admin can create one for you.</p>`}
      </div>`;
  } else {
    const order = [];
    const groups = new Map();
    for (const project of projects) {
      if (!groups.has(project.tenant_id)) {
        groups.set(project.tenant_id, []);
        order.push(project.tenant_id);
      }
      groups.get(project.tenant_id).push(project);
    }
    const membershipByTenant = new Map(memberships.map((m) => [m.tenant_id, m]));

    content = order
      .map((tenantId) => {
        const list = groups.get(tenantId);
        const membership = membershipByTenant.get(tenantId);
        const tenantName = membership?.tenant_name || list[0]?.tenant_name || "Workspace";
        const tenantSlug = membership?.tenant_slug || "";
        const role = membership?.role || list[0]?.role || "member";
        return `
          <div class="tenant-group">
            <div class="tenant-head">
              <h2>${escapeHTML(tenantName)}</h2>
              ${tenantSlug ? `<span class="tenant-slug mono">${escapeHTML(tenantSlug)}</span>` : ""}
              <span class="role-chip" title="Your role in this workspace">${escapeHTML(role)}</span>
            </div>
            <div class="project-table panel">
              <div class="project-columns" aria-hidden="true"><div>Project</div><div>Retention</div><div></div></div>
              ${buildProjectRows(list, true, false)}
            </div>
          </div>`;
      })
      .join("");
  }

  const setupNote = authEnabled
    ? ""
    : `<div class="setup-panel panel">
        <h2>Turn on multi-tenancy</h2>
        <p class="empty-copy">Auth mode stores everything in PostgreSQL and enables workspaces, sessions, and scoped project keys.</p>
        ${codeBlock(`AUTH_ENABLED=true\nDATABASE_URL=postgres://traced:change-me@db:5432/traced?sslmode=disable\nBOOTSTRAP_EMAIL=you@example.com\nBOOTSTRAP_PASSWORD=change-me-now`)}
      </div>`;

  container.innerHTML = `
    <section class="view projects-view">
      ${header}
      ${content}
      ${setupNote}
    </section>`;

  container.querySelector("#new-project-btn")?.addEventListener("click", () => openCreateProjectDialog(ctx), { signal: ctx.signal });
  container.addEventListener(
    "click",
    (event) => {
      if (event.target.closest("[data-new-project]")) openCreateProjectDialog(ctx);
    },
    { signal: ctx.signal },
  );
}
