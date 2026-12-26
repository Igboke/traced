// Trace detail: span tree, waterfall timeline and selected-span inspector.

import { api } from "../api.js";
import {
  escapeHTML,
  formatCount,
  formatDateTime,
  formatDurationNs,
  formatRetention,
  serviceColor,
} from "../util.js";
import { icon, statusBadge } from "../ui.js";
import { renderInspector, renderWaterfall, traceSummaryFromDetail } from "../charts.js";

function backLink(projectId) {
  return `<a class="back-link" href="/p/${encodeURIComponent(projectId)}/traces" data-link>${icon("chevronLeft")}<span>All traces</span></a>`;
}

function detailPageShell(project, content) {
  return `<section class="view trace-detail-view">${backLink(project.id)}<div data-detail-body>${content}</div></section>`;
}

function loadingMarkup() {
  return `<div class="loading-block" role="status"><span class="pulse-mark" aria-hidden="true"></span><span>Loading trace…</span></div>`;
}

function errorMarkup(project, error) {
  const notFound = error?.status === 404 || error?.status === 400;
  if (notFound) {
    return `
      <div class="error-panel panel" role="alert">
        <h2>Trace not available</h2>
        <p>Trace ID <code>${escapeHTML(location.pathname.split("/").pop() || "")}</code> was not found in ${escapeHTML(project.name)}. It may have aged out of the retention window, or the ID may be incorrect.</p>
        <p class="muted">Traces without a root span are kept by direct link, but they stay out of the default trace list until the root arrives.</p>
        <a class="btn btn-secondary" href="/p/${encodeURIComponent(project.id)}/traces" data-link>Back to traces</a>
      </div>`;
  }
  return `
    <div class="error-panel panel" role="alert">
      <h2>Could not load trace</h2>
      <p>${escapeHTML(error?.message || "The request failed.")}</p>
      <button type="button" class="btn btn-secondary" data-retry-trace>Try again</button>
    </div>`;
}

export function renderTraceDetail(container, ctx) {
  const { project, traceId } = ctx;
  container.innerHTML = detailPageShell(project, loadingMarkup());

  async function load() {
    const body = container.querySelector("[data-detail-body]");
    body.innerHTML = loadingMarkup();
    try {
      const detail = await api.getTrace(project.id, traceId, ctx.signal);
      renderDetail(container, ctx, detail);
    } catch (error) {
      if (error?.name === "AbortError") return;
      if (error?.status === 401) return;
      body.innerHTML = errorMarkup(project, error);
      body.querySelector("[data-retry-trace]")?.addEventListener("click", load, { signal: ctx.signal });
    }
  }

  load();
}

function renderDetail(container, ctx, detail) {
  const { project } = ctx;
  const body = container.querySelector("[data-detail-body]");
  const spans = detail.spans ?? [];
  if (spans.length === 0) {
    body.innerHTML = `
      <div class="error-panel panel">
        <h2>No spans in this trace</h2>
        <p>The trace exists but no spans were returned. It may have been removed by retention.</p>
        <a class="btn btn-secondary" href="/p/${encodeURIComponent(project.id)}/traces" data-link>Back to traces</a>
      </div>`;
    return;
  }

  const summary = traceSummaryFromDetail(detail);
  const { rootSpan, layout, hasError, startedNs } = summary;
  const spanIds = new Set(spans.map((span) => span.span_id));
  const spanMap = new Map(spans.map((span) => [span.span_id, span]));
  let selectedId = rootSpan?.span_id ?? spans[0].span_id;

  const title = rootSpan?.operation || "Root span not received";
  const service = rootSpan?.service || "unknown service";
  const statusMarkup = `${statusBadge(hasError ? "error" : "ok")}${detail.incomplete ? statusBadge("ok", { incomplete: true }) : ""}`;

  const incompleteNotice = detail.incomplete
    ? `<div class="notice notice-warn" role="status">
        ${icon("alert")}
        <div><strong>This trace is incomplete.</strong> No root span has arrived yet, so it is hidden from the default trace list until the root is ingested.</div>
      </div>`
    : "";

  body.innerHTML = `
    <header class="trace-head">
      <div class="trace-title-row">
        <div>
          <h1>${escapeHTML(title)}</h1>
          <div class="trace-meta">
            <span class="service-pill"><span class="svc-dot" style="background:${serviceColor(service)}"></span>${escapeHTML(service)}</span>
            <span class="meta-item">${escapeHTML(formatDurationNs(layout.durationNs))}</span>
            <span class="meta-item">${escapeHTML(formatCount(spans.length))} ${spans.length === 1 ? "span" : "spans"}</span>
            <span class="meta-item">${escapeHTML(formatDateTime(startedNs))}</span>
            <span class="meta-status">${statusMarkup}</span>
          </div>
        </div>
      </div>
      <div class="trace-id-line">
        <span class="id-label">Trace ID</span>
        <code class="trace-id">${escapeHTML(detail.trace_id)}</code>
        <button type="button" class="mini-copy" data-copy="${escapeHTML(detail.trace_id)}">${icon("copy")}<span>Copy</span></button>
        <span class="muted project-note">${escapeHTML(project.name)} · ${escapeHTML(formatRetention(project.retention_seconds))}</span>
      </div>
    </header>
    ${incompleteNotice}
    <div class="trace-stage">
      ${renderWaterfall(detail, selectedId)}
      <aside class="inspector-panel panel" aria-label="Span details">
        <div class="inspector-title">
          <span>Span details</span>
          <span class="inspector-hint">Click any span to inspect it</span>
        </div>
        <div id="inspector-body">
          ${renderInspector(spanMap.get(selectedId), layout, spanIds)}
        </div>
      </aside>
    </div>`;

  const inspectorBody = container.querySelector("#inspector-body");

  function select(spanId) {
    const span = spanMap.get(spanId);
    if (!span) return;
    selectedId = spanId;
    for (const row of container.querySelectorAll(".wf-row")) {
      const selected = row.dataset.spanId === spanId;
      row.classList.toggle("selected", selected);
      row.setAttribute("aria-pressed", String(selected));
    }
    inspectorBody.innerHTML = renderInspector(span, layout, spanIds);
  }

  container.addEventListener(
    "click",
    (event) => {
      const row = event.target.closest(".wf-row");
      if (row && container.contains(row)) {
        select(row.dataset.spanId);
        return;
      }
      const target = event.target.closest("[data-span-target]");
      if (target && container.contains(target)) {
        select(target.dataset.spanTarget);
      }
    },
    { signal: ctx.signal },
  );
}
