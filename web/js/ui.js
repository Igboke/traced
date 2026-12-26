// Shared UI primitives: inline icons, toasts, modal dialogs and code blocks.

import { escapeHTML } from "./util.js";

const ICON_PATHS = {
  traces: '<path d="M2 12h4l2.5-6.5 4.5 13 3-9 1.8 2.5H22"/>',
  keys: '<circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.8 12.2 20.5 2.5M16 7l3 3M13 10l2 2"/>',
  settings:
    '<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>',
  projects: '<path d="m12 3 9 5-9 5-9-5 9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 16 9 5 9-5"/>',
  logout:
    '<path d="M10 4H5a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h5"/><path d="M15 8l4 4-4 4M19 12H9"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  refresh: '<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>',
  close: '<path d="m6 6 12 12M18 6 6 18"/>',
  chevronLeft: '<path d="m14 6-6 6 6 6"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1"/>',
  external:
    '<path d="M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/>',
  alert: '<path d="M12 3 2 20h20L12 3Z"/><path d="M12 9v5M12 17h.01"/>',
  lock: '<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>',
};

export function icon(name, className = "") {
  const path = ICON_PATHS[name] ?? ICON_PATHS.traces;
  const classes = className ? `icon ${className}` : "icon";
  return `<svg class="${classes}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${path}</svg>`;
}

export function brandMark() {
  return `<svg class="brand-mark" viewBox="0 0 32 32" aria-hidden="true">
    <rect width="32" height="32" rx="7" fill="#2b46b8"/>
    <path d="M4 17h6l2.2-8 4.6 14 3-9 1.7 3H28" fill="none" stroke="#f1f5f0" stroke-width="2.2" stroke-linecap="square" stroke-linejoin="miter"/>
    <circle cx="26" cy="17" r="2.2" fill="#ef6a52"/>
  </svg>`;
}

let toastContainer = null;

export function showToast(message, kind = "info") {
  if (!toastContainer || !document.body.contains(toastContainer)) {
    toastContainer = document.createElement("div");
    toastContainer.id = "toasts";
    toastContainer.className = "toast-stack";
    toastContainer.setAttribute("aria-live", "polite");
    toastContainer.setAttribute("aria-atomic", "false");
    document.body.appendChild(toastContainer);
  }
  const toast = document.createElement("div");
  toast.className = `toast${kind === "error" ? " toast-error" : ""}`;
  toast.setAttribute("role", kind === "error" ? "alert" : "status");
  toast.textContent = message;
  toastContainer.appendChild(toast);
  setTimeout(() => {
    toast.classList.add("toast-leaving");
    setTimeout(() => toast.remove(), 220);
  }, 3400);
}

export function codeBlock(code, { label = "", copy = true } = {}) {
  const copyButton = copy
    ? `<button type="button" class="code-copy" data-copy="${escapeHTML(code)}" aria-label="Copy ${escapeHTML(label || "code")}">${icon("copy")}<span>Copy</span></button>`
    : "";
  const labelMarkup = label ? `<div class="code-label">${escapeHTML(label)}</div>` : "";
  return `<div class="code-block">${labelMarkup}<pre><code>${escapeHTML(code)}</code></pre>${copyButton}</div>`;
}

let modalSequence = 0;

export function openModal({ title, description = "", bodyHTML = "", size = "", onMount }) {
  const dialog = document.createElement("dialog");
  dialog.className = `modal${size ? ` modal-${size}` : ""}`;
  const titleId = `modal-title-${++modalSequence}`;
  dialog.setAttribute("aria-labelledby", titleId);
  dialog.innerHTML = `
    <div class="modal-card">
      <div class="modal-head">
        <div>
          <h2 class="modal-title" id="${titleId}">${escapeHTML(title)}</h2>
          ${description ? `<p class="modal-desc">${escapeHTML(description)}</p>` : ""}
        </div>
        <button type="button" class="icon-btn modal-close" aria-label="Close dialog">${icon("close")}</button>
      </div>
      <div class="modal-body">${bodyHTML}</div>
    </div>`;
  document.body.appendChild(dialog);

  const close = () => {
    if (dialog.open) dialog.close();
  };
  dialog.addEventListener("click", (event) => {
    if (event.target === dialog) close();
  });
  dialog.addEventListener("close", () => dialog.remove(), { once: true });
  dialog.querySelector(".modal-close").addEventListener("click", close);

  const controller = new AbortController();
  dialog.addEventListener("close", () => controller.abort(), { once: true });

  dialog.showModal();
  onMount?.(dialog, close, controller.signal);

  const focusTarget = dialog.querySelector(
    "[data-autofocus], input:not([type=hidden]), select, textarea",
  );
  focusTarget?.focus();
  return { dialog, close };
}

export function confirmDialog({
  title,
  message,
  confirmLabel = "Confirm",
  cancelLabel = "Cancel",
  danger = false,
}) {
  return new Promise((resolve) => {
    let settled = false;
    openModal({
      title,
      bodyHTML: `
        <p class="modal-message">${escapeHTML(message)}</p>
        <div class="modal-actions">
          <button type="button" class="btn btn-secondary" data-modal-cancel>${escapeHTML(cancelLabel)}</button>
          <button type="button" class="btn ${danger ? "btn-danger" : "btn-primary"}" data-modal-confirm>${escapeHTML(confirmLabel)}</button>
        </div>`,
      onMount(dialog, close, signal) {
        const finish = (value) => {
          if (settled) return;
          settled = true;
          resolve(value);
          close();
        };
        dialog
          .querySelector("[data-modal-cancel]")
          .addEventListener("click", () => finish(false), { signal });
        dialog
          .querySelector("[data-modal-confirm]")
          .addEventListener("click", () => finish(true), { signal });
        dialog.addEventListener(
          "close",
          () => {
            if (!settled) {
              settled = true;
              resolve(false);
            }
          },
          { once: true },
        );
      },
    });
  });
}

export function statusBadge(status, { incomplete = false } = {}) {
  if (incomplete) {
    return `<span class="status-badge status-incomplete"><span class="status-dot"></span>incomplete</span>`;
  }
  if (status === "error") {
    return `<span class="status-badge status-error"><span class="status-dot"></span>error</span>`;
  }
  return `<span class="status-badge status-ok"><span class="status-dot"></span>ok</span>`;
}
