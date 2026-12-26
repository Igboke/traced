// Project API keys: list metadata, create a scoped key (revealed once), and revoke keys.

import { api } from "../api.js";
import {
  escapeHTML,
  formatDateTimeFromISO,
  roleCanManage,
} from "../util.js";
import { codeBlock, confirmDialog, icon, openModal, showToast } from "../ui.js";

function createKeyDialog(ctx, onCreated) {
  openModal({
    title: "Create API key",
    description: `Keys are scoped to ${ctx.project.name} and can be revoked at any time.`,
    bodyHTML: `
      <form id="create-key-form" class="form-stack" novalidate>
        <div class="field">
          <label for="key-name">Name</label>
          <input id="key-name" name="name" type="text" maxlength="128" placeholder="e.g. checkout ingest" autocomplete="off">
          <span class="field-hint">A label to recognise this key later.</span>
        </div>
        <fieldset class="field scope-field">
          <legend>Scopes</legend>
          <label class="scope-option">
            <input type="checkbox" name="scope" value="ingest" checked>
            <span class="scope-text"><strong>Ingest</strong> — send spans to <code>/spans</code> and OTLP <code>/v1/traces</code>.</span>
          </label>
          <label class="scope-option">
            <input type="checkbox" name="scope" value="read">
            <span class="scope-text"><strong>Read</strong> — query traces through the API.</span>
          </label>
        </fieldset>
        <p class="form-error" data-form-error role="alert" hidden></p>
        <div class="modal-actions">
          <button type="button" class="btn btn-secondary" data-modal-cancel>Cancel</button>
          <button type="submit" class="btn btn-primary" data-submit>Create key</button>
        </div>
      </form>`,
    onMount(dialog, close, signal) {
      const form = dialog.querySelector("#create-key-form");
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
          const scopes = data.getAll("scope").map(String);
          if (scopes.length === 0) {
            showError("Choose at least one scope: ingest or read.");
            return;
          }
          const name = String(data.get("name") ?? "").trim() || "API key";
          submit.disabled = true;
          submit.textContent = "Creating…";
          try {
            const created = await api.createAPIKey(
              ctx.project.id,
              { name, scopes },
              signal,
            );
            close();
            onCreated(created);
          } catch (error) {
            if (error?.name === "AbortError") return;
            submit.disabled = false;
            submit.textContent = "Create key";
            if (error?.status === 401) return;
            const message =
              error?.status === 403
                ? "Your role cannot create API keys in this project."
                : error?.message || "Could not create the key.";
            showError(message);
          }
        },
        { signal },
      );
    },
  });
}

function revealKeyDialog(created, ctx) {
  const rawKey = created.key;
  const scopes = (created.scopes ?? []).join(", ");
  const origin = window.location.origin;
  openModal({
    title: "API key created",
    description: `Copy the key for “${created.name}” now. It is stored as a hash and will not be shown again.`,
    bodyHTML: `
      <div class="key-reveal">
        <code>${escapeHTML(rawKey)}</code>
        <button type="button" class="btn btn-secondary btn-small" data-copy="${escapeHTML(rawKey)}" data-autofocus>${icon("copy")}<span>Copy</span></button>
      </div>
      <p class="modal-message">Scopes: ${escapeHTML(scopes)}. Only the prefix <code>${escapeHTML(created.key_prefix)}</code> stays visible in the key list.</p>
      ${codeBlock(`curl -sS -X POST ${origin}/spans \\\n  -H 'Content-Type: application/json' \\\n  -H 'X-API-Key: ${rawKey}' \\\n  -d '{"spans":[…]}'`)}
      <div class="modal-actions">
        <button type="button" class="btn btn-primary" data-modal-done>Done</button>
      </div>`,
    onMount(dialog, close, signal) {
      dialog.querySelector("[data-modal-done]").addEventListener("click", close, { signal });
    },
  });
}

export function renderKeys(container, ctx) {
  const { project, state } = ctx;
  const authEnabled = Boolean(state.meta?.auth_enabled);

  if (!authEnabled) {
    container.innerHTML = `
      <section class="view keys-view">
        <header class="page-head">
          <div>
            <h1>API keys</h1>
            <p class="page-sub">${escapeHTML(project.name)} · Scoped keys are available when authentication is enabled.</p>
          </div>
        </header>
        <div class="empty-state panel">
          <h2>API keys need auth mode</h2>
          <p class="empty-copy">Authentication is currently off, so this instance accepts spans into the default project without credentials. Turn on auth mode with PostgreSQL to issue ingest and read keys per project.</p>
          ${codeBlock(`AUTH_ENABLED=true\nDATABASE_URL=postgres://traced:change-me@db:5432/traced?sslmode=disable\nBOOTSTRAP_EMAIL=you@example.com\nBOOTSTRAP_PASSWORD=change-me-now`)}
          <p class="empty-links"><a href="/p/${encodeURIComponent(project.id)}/traces" data-link>Back to traces</a></p>
        </div>
      </section>`;
    return;
  }

  const canManage = roleCanManage(project.role);

  container.innerHTML = `
    <section class="view keys-view">
      <header class="page-head">
        <div>
          <h1>API keys</h1>
          <p class="page-sub">${escapeHTML(project.name)} · Keys authenticate this project only. Full values are shown once at creation.</p>
        </div>
        ${
          canManage
            ? `<div class="head-actions"><button type="button" class="btn btn-primary" id="create-key-btn">${icon("plus")}<span>Create key</span></button></div>`
            : ""
        }
      </header>
      ${
        canManage
          ? ""
          : `<div class="notice notice-info">${icon("lock")}<div><strong>Read-only access.</strong> Your role in this workspace can view keys but needs member, admin, or owner to create or revoke them.</div></div>`
      }
      <div id="keys-body">
        <div class="loading-block" role="status"><span class="pulse-mark" aria-hidden="true"></span><span>Loading API keys…</span></div>
      </div>
    </section>`;

  const keysBody = container.querySelector("#keys-body");
  let loadedKeys = [];

  function renderKeysList() {
    if (loadedKeys.length === 0) {
      keysBody.innerHTML = `
        <div class="empty-state panel">
          <h2>No API keys yet</h2>
          <p class="empty-copy">Create an ingest key so services can send spans to ${escapeHTML(project.name)}. Add the read scope for scripts that query traces.</p>
          ${canManage ? `<button type="button" class="btn btn-primary" data-open-create>${icon("plus")}<span>Create key</span></button>` : ""}
        </div>`;
      return;
    }

    keysBody.innerHTML = `
      <div class="keys-table panel">
        <div class="keys-columns" aria-hidden="true">
          <div>Name</div><div>Key prefix</div><div>Scopes</div><div>Created</div><div>Last used</div><div></div>
        </div>
        <div class="keys-list">
          ${loadedKeys
            .map((key) => {
              const revoked = Boolean(key.revoked_at);
              return `
                <div class="key-row${revoked ? " is-revoked" : ""}">
                  <div class="key-name">
                    <span class="key-name-text">${escapeHTML(key.name)}</span>
                    ${revoked ? `<span class="status-badge status-revoked">revoked</span>` : ""}
                  </div>
                  <div><code class="key-prefix" title="Only the prefix is stored for display">${escapeHTML(key.key_prefix)}</code></div>
                  <div class="key-scopes">${(key.scopes ?? []).map((scope) => `<span class="chip">${escapeHTML(scope)}</span>`).join("")}</div>
                  <div class="key-date">${escapeHTML(formatDateTimeFromISO(key.created_at))}</div>
                  <div class="key-date">${escapeHTML(formatDateTimeFromISO(key.last_used_at))}</div>
                  <div class="key-actions">
                    ${canManage && !revoked ? `<button type="button" class="btn btn-small btn-ghost btn-danger-ghost" data-revoke="${escapeHTML(key.id)}" data-key-name="${escapeHTML(key.name)}">Revoke</button>` : ""}
                  </div>
                </div>`;
            })
            .join("")}
        </div>
      </div>`;
  }

  async function loadKeys() {
    keysBody.innerHTML = `<div class="loading-block" role="status"><span class="pulse-mark" aria-hidden="true"></span><span>Loading API keys…</span></div>`;
    try {
      loadedKeys = await api.listAPIKeys(project.id, ctx.signal);
      renderKeysList();
    } catch (error) {
      if (error?.name === "AbortError") return;
      if (error?.status === 401) return;
      keysBody.innerHTML = `
        <div class="error-panel panel" role="alert">
          <h2>Could not load API keys</h2>
          <p>${escapeHTML(error?.message || "The request failed.")}</p>
          <button type="button" class="btn btn-secondary" data-retry-load>Try again</button>
        </div>`;
    }
  }

  function startCreate() {
    createKeyDialog(ctx, (created) => {
      revealKeyDialog(created, ctx);
      showToast(`Key “${created.name}” created.`);
      loadKeys();
    });
  }

  container.querySelector("#create-key-btn")?.addEventListener("click", startCreate, { signal: ctx.signal });

  container.addEventListener(
    "click",
    async (event) => {
      if (event.target.closest("[data-open-create]")) {
        startCreate();
        return;
      }
      if (event.target.closest("[data-retry-load]")) {
        loadKeys();
        return;
      }
      const revokeBtn = event.target.closest("[data-revoke]");
      if (!revokeBtn) return;
      const keyId = revokeBtn.dataset.revoke;
      const keyName = revokeBtn.dataset.keyName || "this key";
      const confirmed = await confirmDialog({
        title: "Revoke API key",
        message: `Revoke “${keyName}”? Any service still using this key will be rejected immediately. This cannot be undone.`,
        confirmLabel: "Revoke key",
        danger: true,
      });
      if (!confirmed) return;
      try {
        await api.revokeAPIKey(project.id, keyId, ctx.signal);
        showToast(`Key “${keyName}” revoked.`);
        await loadKeys();
      } catch (error) {
        if (error?.name === "AbortError") return;
        if (error?.status === 401) return;
        showToast(error?.message || "Could not revoke the key.", "error");
      }
    },
    { signal: ctx.signal },
  );

  loadKeys();
}
