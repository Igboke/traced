// Trace waterfall layout: turn the flat span list into a parent-first tree and draw the
// timing bars against a shared axis.

import {
  escapeHTML,
  formatDateTime,
  formatDurationNs,
  formatTickNs,
  formatUtcDateTime,
  serviceColor,
  shortId,
} from "./util.js";
import { statusBadge } from "./ui.js";

function compareSpans(a, b) {
  if (a.start_time !== b.start_time) return a.start_time - b.start_time;
  return a.span_id.localeCompare(b.span_id);
}

export function buildSpanTree(spans) {
  const ids = new Set(spans.map((span) => span.span_id));
  const roots = [];
  const children = new Map();

  for (const span of spans) {
    const parent =
      span.parent_span_id && ids.has(span.parent_span_id) && span.parent_span_id !== span.span_id
        ? span.parent_span_id
        : null;
    if (parent) {
      if (!children.has(parent)) children.set(parent, []);
      children.get(parent).push(span);
    } else {
      roots.push(span);
    }
  }

  roots.sort(compareSpans);
  for (const list of children.values()) list.sort(compareSpans);
  const allSorted = [...spans].sort(compareSpans);

  const ordered = [];
  const visited = new Set();
  const visit = (span, depth) => {
    if (visited.has(span.span_id)) return;
    visited.add(span.span_id);
    ordered.push({ span, depth });
    for (const child of children.get(span.span_id) ?? []) visit(child, depth + 1);
  };

  for (const root of roots) visit(root, 0);
  // Defensive: append any spans only reachable through a parent cycle.
  for (const span of allSorted) {
    if (!visited.has(span.span_id)) visit(span, 0);
  }

  const rootSpan =
    spans
      .filter((span) => !span.parent_span_id)
      .sort(compareSpans)[0] ?? null;

  return { ordered, rootSpan, roots, ids };
}

export function computeLayout(spans) {
  let startNs = Infinity;
  let endNs = -Infinity;
  for (const span of spans) {
    if (span.start_time < startNs) startNs = span.start_time;
    if (span.end_time > endNs) endNs = span.end_time;
  }
  if (!Number.isFinite(startNs) || !Number.isFinite(endNs)) {
    return { startNs: 0, endNs: 0, durationNs: 0 };
  }
  return { startNs, endNs, durationNs: Math.max(0, endNs - startNs) };
}

function rulerLabels(durationNs) {
  if (durationNs <= 0) {
    return `<span class="ruler-label ruler-start">0</span>`;
  }
  return [0, 25, 50, 75, 100]
    .map((percent) => {
      const ns = (durationNs * percent) / 100;
      const position = percent === 0 ? "ruler-start" : percent === 100 ? "ruler-end" : "";
      return `<span class="ruler-label ${position}" style="left:${percent}%">${escapeHTML(formatTickNs(ns))}</span>`;
    })
    .join("");
}

export function renderWaterfall(detail, selectedSpanId) {
  const spans = detail.spans ?? [];
  const { ordered } = buildSpanTree(spans);
  const layout = computeLayout(spans);

  const rows = ordered
    .map(({ span, depth }) => {
      const selected = span.span_id === selectedSpanId;
      const total = layout.durationNs;
      let leftPct = 0;
      let widthPct = 100;
      if (total > 0) {
        leftPct = ((span.start_time - layout.startNs) / total) * 100;
        widthPct = ((span.end_time - span.start_time) / total) * 100;
      }
      leftPct = Math.min(99.6, Math.max(0, leftPct));
      widthPct = Math.max(0, Math.min(100 - leftPct, widthPct));
      const error = span.status === "error";

      return `
        <button type="button" class="wf-row${selected ? " selected" : ""}" data-span-id="${escapeHTML(span.span_id)}" aria-pressed="${selected}">
          <span class="wf-label" style="--indent:${Math.min(depth, 14) * 13}px">
            <span class="svc-dot" style="background:${serviceColor(span.service)}"></span>
            <span class="wf-label-text">
              <span class="wf-op">${escapeHTML(span.operation || "(unnamed operation)")}</span>
              <span class="wf-sub">${escapeHTML(span.service)} · ${escapeHTML(shortId(span.span_id, 8, 4))}</span>
            </span>
          </span>
          <span class="wf-track" aria-hidden="true">
            <span class="wf-bar${error ? " wf-bar-error" : ""}" style="left:${leftPct.toFixed(3)}%;width:${widthPct.toFixed(3)}%"></span>
          </span>
        </button>`;
    })
    .join("");

  return `
    <div class="waterfall-panel panel">
      <div class="wf-scroll">
        <div class="wf-inner">
          <div class="wf-head" aria-hidden="true">
            <div class="wf-head-label">Span</div>
            <div class="wf-ruler">${rulerLabels(layout.durationNs)}</div>
          </div>
          <div class="wf-body">${rows}</div>
        </div>
      </div>
    </div>`;
}

export function renderInspector(span, layout, spanIds) {
  if (!span) {
    return `<div class="inspector-empty">Select a span to see its timing and tags.</div>`;
  }
  const tags = Object.entries(span.tags ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const offsetNs = span.start_time - layout.startNs;
  const endOffsetNs = span.end_time - layout.startNs;
  const durationNs = span.end_time - span.start_time;
  const parentId = span.parent_span_id || "";
  const parentKnown = parentId && spanIds.has(parentId);

  let parentMarkup = `<span class="muted">None · root span</span>`;
  if (parentId) {
    if (parentKnown) {
      parentMarkup = `<button type="button" class="span-target" data-span-target="${escapeHTML(parentId)}">${escapeHTML(parentId)}</button>`;
    } else {
      parentMarkup = `<span class="mono">${escapeHTML(parentId)}</span><span class="missing-note">Not received yet</span>`;
    }
  }

  const tagsMarkup = tags.length
    ? `<ul class="tag-list">${tags
        .map(
          ([key, value]) => `
            <li class="tag-item">
              <span class="tag-key">${escapeHTML(key)}</span>
              <span class="tag-value">${escapeHTML(value)}</span>
            </li>`,
        )
        .join("")}</ul>`
    : `<p class="muted inspector-empty-note">No tags on this span.</p>`;

  return `
    <div class="inspector-head">
      <span class="inspector-service"><span class="svc-dot" style="background:${serviceColor(span.service)}"></span>${escapeHTML(span.service)}</span>
      ${statusBadge(span.status)}
    </div>
    <h2 class="inspector-op">${escapeHTML(span.operation || "(unnamed operation)")}</h2>
    <div class="inspector-timing">
      <strong>${escapeHTML(formatDurationNs(durationNs))}</strong>
      <span class="muted">+${escapeHTML(formatDurationNs(Math.max(0, offsetNs)))} from trace start</span>
    </div>
    <dl class="detail-list">
      <div class="detail-row">
        <dt>Span ID</dt>
        <dd><span class="mono id-wrap">${escapeHTML(span.span_id)}</span><button type="button" class="mini-copy" data-copy="${escapeHTML(span.span_id)}">Copy</button></dd>
      </div>
      <div class="detail-row">
        <dt>Parent</dt>
        <dd>${parentMarkup}</dd>
      </div>
      <div class="detail-row">
        <dt>Started</dt>
        <dd><span title="${escapeHTML(formatUtcDateTime(span.start_time))}">${escapeHTML(formatDateTime(span.start_time))}</span></dd>
      </div>
      <div class="detail-row">
        <dt>Ended</dt>
        <dd><span title="${escapeHTML(formatUtcDateTime(span.end_time))}">${escapeHTML(formatDateTime(span.end_time))}</span></dd>
      </div>
      <div class="detail-row">
        <dt>Offsets</dt>
        <dd>+${escapeHTML(formatDurationNs(Math.max(0, offsetNs)))} → +${escapeHTML(formatDurationNs(Math.max(0, endOffsetNs)))}</dd>
      </div>
    </dl>
    <div class="tags-head">Tags <span class="tag-count">${tags.length}</span></div>
    ${tagsMarkup}`;
}

export function traceSummaryFromDetail(detail) {
  const spans = detail.spans ?? [];
  const layout = computeLayout(spans);
  const { rootSpan } = buildSpanTree(spans);
  const hasError = spans.some((span) => span.status === "error");
  return {
    spans,
    layout,
    rootSpan,
    hasError,
    startedNs: layout.startNs,
    durationNs: layout.durationNs,
  };
}
