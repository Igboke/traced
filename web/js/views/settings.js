// Project settings: name, slug, retention, project metadata and ingestion snippets.

import { api } from "../api.js";
import {
  escapeHTML,
  formatDateTimeFromISO,
  roleCanAdminister,
} from "../util.js";
import { codeBlock, icon, showToast } from "../ui.js";
import { bindRetentionField, retentionFieldHTML } from "./projects.js";

function nativeSnippet(origin, authEnabled) {
  const keyHeader = authEnabled ? `  -H 'X-API-Key: $TRACED_API_KEY' \\\n` : "";
  return [
    "NOW=$(date +%s%N)",
    `curl -sS -X POST ${origin}/spans \\`,
    `  -H 'Content-Type: application/json' \\`,
    keyHeader + `  -d "{\\"spans\\":[{\\"trace_id\\":\\"4bf92f3577b34da6a3ce929d0e0e4736\\",\\"span_id\\":\\"00f067aa0ba902b7\\",\\"service\\":\\"checkout\\",\\"operation\\":\\"place_order\\",\\"start_time\\":$NOW,\\"end_time\\":$((NOW+120000000)),\\"status\\":\\"ok\\"}]}"`,
  ].join("\n");
}

function otlpSnippet(origin, authEnabled) {
  const lines = [
    `OTEL_SERVICE_NAME=checkout`,
    `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`,
    `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=${origin}/v1/traces`,
  ];
  if (authEnabled) {
    lines.push(`OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer $TRACED_API_KEY`);
  }
  return lines.join("\n");
}

export function renderSettings(container, ctx) {
  const { project, state } = ctx;
  const authEnabled = Boolean(state.meta?.auth_enabled);
  const canEdit = authEnabled && roleCanAdminister(project.role);
  const origin = window.location.origin;

  const editNotice = !authEnabled
    ? `<div class="notice notice-info">${icon("lock")}<div><strong>Authentication is off.</strong> The default project is configured through environment variables. Enable <code>AUTH_ENABLED=true</code> to edit projects, workspaces, and keys from the console.</div></div>`
    : !canEdit
      ? `<div class="notice notice-info">${icon("lock")}<div><strong>Read-only settings.</strong> Only workspace owners and admins can change project details. Your role is ${escapeHTML(project.role || "member")}.</div></div>`
      : "";

  container.innerHTML = `
    <section class="view settings-view">
      <header class="page-head">
        <div>
          <h1>Settings</h1>
          <p class="page-sub"><span data-project-name>${escapeHTML(project.name)}</span> · ${escapeHTML(project.tenant_name)} workspace</p>
        </div>
      </header>

      ${editNotice}

      <div class="settings-grid">
        <div class="panel settings-panel">
          <h2 class="panel-title">Project details</h2>
          <p class="panel-desc">Retention applies to new ingestion and queries; stale spans are also removed by the background sweeper.</p>
          <form id="settings-form" class="form-stack" novalidate>
            <div class="field">
              <label for="settings-name">Name</label>
              <input id="settings-name" name="name" type="text" maxlength="128" value="${escapeHTML(project.name)}" ${canEdit ? "" : "disabled"} autocomplete="off">
            </div>
            <div class="field">
              <label for="settings-slug">Slug</label>
              <input id="settings-slug" name="slug" type="text" maxlength="63" value="${escapeHTML(project.slug)}" ${canEdit ? "" : "disabled"} autocomplete="off">
              <span class="field-hint">Lowercase letters, digits, and hyphens. Unique inside the workspace.</span>
            </div>
            <div class="retention-fields">
              ${retentionFieldHTML("settings", project.retention_seconds)}
            </div>
            <p class="form-error" data-form-error role="alert" hidden></p>
            ${
              canEdit
                ? `<div class="form-actions"><button type="submit" class="btn btn-primary" data-submit>Save changes</button></div>`
                : ""
            }
          </form>
        </div>

        <aside class="panel meta-panel">
          <h2 class="panel-title">Project info</h2>
          <dl class="info-list">
            <div><dt>Workspace</dt><dd>${escapeHTML(project.tenant_name)}</dd></div>
            <div>
              <dt>Project ID</dt>
              <dd class="info-id"><span class="mono id-wrap">${escapeHTML(project.id)}</span><button type="button" class="mini-copy" data-copy="${escapeHTML(project.id)}">Copy</button></dd>
            </div>
            <div><dt>Your role</dt><dd>${escapeHTML(project.role || "unknown")}</dd></div>
            <div><dt>Created</dt><dd>${escapeHTML(formatDateTimeFromISO(project.created_at))}</dd></div>
            <div><dt>Updated</dt><dd data-updated-at>${escapeHTML(formatDateTimeFromISO(project.updated_at))}</dd></div>
          </dl>
        </aside>
      </div>

      <div class="panel connect-panel">
        <h2 class="panel-title">Send traces to this project</h2>
        <p class="panel-desc">Both endpoints accept the project's ingest-scoped API key${authEnabled ? "" : " — auth is currently off, so no key is required"} and write to the same trace store.</p>
        <div class="endpoint-rows">
          <div><span class="endpoint-label">API base URL</span><code>${escapeHTML(origin)}</code></div>
          <div><span class="endpoint-label">Native ingest</span><code>POST ${escapeHTML(origin)}/spans</code></div>
          <div><span class="endpoint-label">OTLP/HTTP traces</span><code>POST ${escapeHTML(origin)}/v1/traces</code></div>
        </div>
        <div class="connect-grid">
          <div>
            <h3 class="connect-title">Native HTTP</h3>
            <p class="connect-desc">JSON batches of up to 500 spans. Send the key as <code>X-API-Key</code> or <code>Authorization: Bearer</code>.</p>
            ${codeBlock(nativeSnippet(origin, authEnabled))}
          </div>
          <div>
            <h3 class="connect-title">OpenTelemetry OTLP/HTTP</h3>
            <p class="connect-desc">Point any OpenTelemetry exporter at the receiver. JSON and protobuf bodies are both accepted, with optional gzip.</p>
            ${codeBlock(otlpSnippet(origin, authEnabled))}
          </div>
        </div>
        <p class="connect-foot">Read API: <code>GET ${escapeHTML(origin)}/api/v1/projects/${escapeHTML(project.id)}/traces</code> · Health <code>/health</code> · Readiness <code>/ready</code> · Metrics <code>/metrics</code>. <a href="/docs/" target="_blank" rel="noopener">Full API reference ${icon("external")}</a></p>
      </div>
    </section>`;

  const form = container.querySelector("#settings-form");
  const errorEl = form.querySelector("[data-form-error]");
  const retention = bindRetentionField(form);
  if (!canEdit) {
    for (const control of form.querySelectorAll("input, select, textarea, button")) {
      control.disabled = true;
    }
    return;
  }

  const submit = form.querySelector("[data-submit]");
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
      const slug = String(data.get("slug") ?? "").trim();
      if (!name) {
        showError("Name is required.");
        form.querySelector("#settings-name").focus();
        return;
      }
      if (!slug) {
        showError("Slug is required.");
        form.querySelector("#settings-slug").focus();
        return;
      }
      const parsed = retention.read();
      if (!parsed.ok) {
        showError(parsed.error);
        return;
      }

      submit.disabled = true;
      submit.textContent = "Saving…";
      try {
        const updated = await api.updateProject(
          project.id,
          { name, slug, retention_seconds: parsed.seconds },
          ctx.signal,
        );
        Object.assign(project, updated);
        container.querySelector("[data-project-name]").textContent = project.name;
        container.querySelector("[data-updated-at]").textContent =
          formatDateTimeFromISO(project.updated_at);
        container.querySelector("#settings-slug").value = project.slug;
        container.querySelector("#settings-name").value = project.name;
        retention.sync();
        ctx.refreshProjectSwitcher?.();
        showToast("Project settings saved.");
      } catch (error) {
        if (error?.name === "AbortError") return;
        if (error?.status === 401) return;
        const message =
          error?.status === 403
            ? "Only workspace owners and admins can change project settings."
            : error?.status === 409
              ? "A project with that slug already exists in this workspace."
              : error?.message || "Could not save project settings.";
        showError(message);
      } finally {
        submit.disabled = false;
        submit.textContent = "Save changes";
      }
    },
    { signal: ctx.signal },
  );
}
