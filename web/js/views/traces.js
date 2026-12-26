// Traces view: filterable, cursor-paginated stream of trace summaries for a project.

import { api } from "../api.js";
import {
  debounce,
  escapeHTML,
  formatClockShort,
  formatCount,
  formatDate,
  formatDateTime,
  formatDurationMs,
  formatRetention,
  formatUtcDateTime,
  shortId,
  formatVersion,
} from "../util.js";
import { codeBlock, icon, showToast, statusBadge } from "../ui.js";

const PAGE_SIZE = 50;

function normalizeFilters(query) {
  const status = query.get("status") ?? "";
  const minRaw = (query.get("min_duration_ms") ?? "").trim();
  return {
    service: query.get("service") ?? "",
    status: status === "ok" || status === "error" ? status : "",
    minDuration: /^\d+$/.test(minRaw) ? minRaw : "",
    includeIncomplete: query.get("include_incomplete") === "true",
  };
}

function hasActiveFilters(filters) {
  return Boolean(filters.service.trim() || filters.status || filters.minDuration || filters.includeIncomplete);
}

function sampleSpanCurl(origin, authEnabled) {
  const keyHeader = authEnabled ? `  -H 'X-API-Key: $TRACED_API_KEY' \\\n` : "";
  return [
    "NOW=$(date +%s%N)",
    `curl -sS -X POST ${origin}/spans \\`,
    `  -H 'Content-Type: application/json' \\`,
    keyHeader + `  -d "{\\"spans\\":[{\\"trace_id\\":\\"4bf92f3577b34da6a3ce929d0e0e4736\\",\\"span_id\\":\\"00f067aa0ba902b7\\",\\"service\\":\\"checkout\\",\\"operation\\":\\"place_order\\",\\"start_time\\":$NOW,\\"end_time\\":$((NOW+120000000)),\\"status\\":\\"ok\\",\\"tags\\":{\\"http.route\\":\\"POST /orders\\"}}]}"`,
  ].join("\n");
}

function traceRow(trace, maxDuration, projectId) {
  const href = `/p/${encodeURIComponent(projectId)}/traces/${encodeURIComponent(trace.trace_id)}`;
  const widthPct = Math.max(2, Math.min(100, (Number(trace.duration_ms) / Math.max(maxDuration, 1)) * 100));
  const operation = trace.root_operation || (trace.incomplete ? "Root span not received" : "(unnamed operation)");
  const service = trace.root_service || "unknown service";
  const when = formatDateTime(trace.start_time);
  const utc = formatUtcDateTime(trace.start_time);

  return `
    <a class="trace-row" href="${href}" data-link title="Started ${escapeHTML(when)} (${escapeHTML(utc)})">
      <span class="t-started">
        <span class="clock">${escapeHTML(formatClockShort(trace.start_time))}</span>
        <span class="date">${escapeHTML(formatDate(trace.start_time))}</span>
      </span>
      <span class="t-main">
        <span class="t-op">${escapeHTML(operation)}</span>
        <span class="t-sub">${escapeHTML(service)} · <span class="mono">${escapeHTML(shortId(trace.trace_id))}</span></span>
      </span>
      <span class="t-spans">${escapeHTML(formatCount(trace.span_count))}</span>
      <span class="t-dur">
        <span class="dur-track"><span class="dur-bar${trace.status === "error" ? " is-error" : ""}" style="width:${widthPct.toFixed(1)}%"></span></span>
        <span class="dur-label">${escapeHTML(formatDurationMs(trace.duration_ms))}</span>
      </span>
      <span class="t-status">${statusBadge(trace.status, { incomplete: trace.incomplete })}</span>
    </a>`;
}

export function renderTraces(container, ctx) {
  const { project, state } = ctx;
  const filters = normalizeFilters(ctx.query);
  let autoRefresh = sessionStorage.getItem("traced.autoRefresh") === "1";

  const viewState = {
    items: [],
    total: 0,
    nextCursor: "",
    loaded: false,
    loading: false,
    requestSeq: 0,
    timer: null,
  };

  const origin = window.location.origin;
  const authEnabled = Boolean(state.meta?.auth_enabled);

  container.innerHTML = `
    <section class="view traces-view">
      <header class="page-head">
        <div>
          <h1>Traces</h1>
          <p class="page-sub">${escapeHTML(project.name)} · ${escapeHTML(formatRetention(project.retention_seconds))}</p>
        </div>
        <div class="head-actions">
          <button type="button" class="btn btn-secondary" id="refresh-traces">${icon("refresh")}<span>Refresh</span></button>
        </div>
      </header>

      <form class="filters panel" id="trace-filters" novalidate>
        <label class="field field-grow">
          <span>Service</span>
          <input type="text" name="service" value="${escapeHTML(filters.service)}" placeholder="Any service" autocomplete="off" maxlength="256">
        </label>
        <fieldset class="field segmented-field">
          <legend>Status</legend>
          <div class="segmented" role="group" aria-label="Filter by trace status">
            ${[
              ["", "All"],
              ["ok", "Ok"],
              ["error", "Error"],
            ]
              .map(
                ([value, label]) =>
                  `<label><input type="radio" name="status" value="${value}"${filters.status === value ? " checked" : ""}><span>${label}</span></label>`,
              )
              .join("")}
          </div>
        </fieldset>
        <label class="field field-duration">
          <span>Min duration</span>
          <span class="input-unit">
            <input type="text" inputmode="numeric" name="min_duration_ms" value="${escapeHTML(filters.minDuration)}" placeholder="0" autocomplete="off">
            <span>ms</span>
          </span>
        </label>
        <label class="check check-filter">
          <input type="checkbox" name="include_incomplete"${filters.includeIncomplete ? " checked" : ""}>
          <span>Include incomplete traces</span>
        </label>
        <button type="button" class="btn btn-ghost reset-filters" id="reset-filters">Reset</button>
        <p class="filter-error" id="filter-error" role="alert" hidden></p>
      </form>

      <div class="list-bar">
        <p class="result-note" id="result-note" role="status" aria-live="polite">Loading traces…</p>
        <label class="check auto-refresh">
          <input type="checkbox" id="auto-refresh"${autoRefresh ? " checked" : ""}>
          <span>Auto-refresh every 5s</span>
        </label>
      </div>

      <div id="trace-list" class="trace-list-wrap">
        <div class="loading-block" role="status"><span class="pulse-mark" aria-hidden="true"></span><span>Loading traces…</span></div>
      </div>
      <div class="load-more-wrap">
        <button type="button" class="btn btn-secondary" id="load-more" hidden>Load older traces</button>
      </div>
    </section>`;

  const form = container.querySelector("#trace-filters");
  const listWrap = container.querySelector("#trace-list");
  const noteEl = container.querySelector("#result-note");
  const errorEl = container.querySelector("#filter-error");
  const loadMoreBtn = container.querySelector("#load-more");
  const refreshBtn = container.querySelector("#refresh-traces");
  const autoInput = container.querySelector("#auto-refresh");

  function syncURL() {
    const params = new URLSearchParams();
    if (filters.service.trim()) params.set("service", filters.service.trim());
    if (filters.status) params.set("status", filters.status);
    if (filters.minDuration) params.set("min_duration_ms", filters.minDuration);
    if (filters.includeIncomplete) params.set("include_incomplete", "true");
    const suffix = params.toString();
    const target = `${window.location.pathname}${suffix ? `?${suffix}` : ""}`;
    window.history.replaceState(window.history.state, "", target);
  }

  function showFilterError(message) {
    errorEl.textContent = message;
    errorEl.hidden = !message;
  }

  function readForm() {
    const data = new FormData(form);
    const minRaw = String(data.get("min_duration_ms") ?? "").trim();
    if (minRaw && !/^\d+$/.test(minRaw)) {
      showFilterError("Min duration must be a whole number of milliseconds.");
      return false;
    }
    showFilterError("");
    filters.service = String(data.get("service") ?? "");
    filters.status = String(data.get("status") ?? "");
    filters.minDuration = minRaw;
    filters.includeIncomplete = form.querySelector('[name="include_incomplete"]').checked;
    syncURL();
    return true;
  }

  function applyFiltersAndLoad() {
    if (!readForm()) return;
    load({ mode: "replace" });
  }

  function renderNote(updatedAt) {
    const active = hasActiveFilters(filters);
    const totalLabel = active ? "matching" : "in retention";
    let text = `${formatCount(viewState.total)} ${viewState.total === 1 ? "trace" : "traces"} ${totalLabel}`;
    if (viewState.items.length < viewState.total) {
      text += ` · showing ${formatCount(viewState.items.length)}`;
    }
    if (updatedAt) text += ` · updated ${formatClockShort(updatedAt)}`;
    noteEl.textContent = text;
  }

  function onboardingMarkup() {
    const snippet = sampleSpanCurl(origin, authEnabled);
    const keyNote = authEnabled
      ? `<p class="empty-copy">Native ingestion needs an <code>ingest</code>-scoped key — <a href="/p/${encodeURIComponent(project.id)}/keys" data-link>create one on the API keys page</a>, then export <code>TRACED_API_KEY</code>.</p>`
      : `<p class="empty-copy">Authentication is currently off, so this project accepts spans without a key.</p>`;
    return `
      <div class="empty-state panel onboarding">
        <div class="empty-copy-col">
          <h2>No traces yet</h2>
          <p class="empty-copy">Send spans to this project and they will appear here within seconds. The native endpoint and OTLP/HTTP both write to the same trace view.</p>
          ${keyNote}
          <p class="empty-copy">Using OpenTelemetry? Point an OTLP/HTTP exporter at <code>${escapeHTML(origin)}/v1/traces</code>${authEnabled ? " with an <code>Authorization: Bearer</code> ingest key" : ""}.</p>
          <p class="empty-links"><a href="/docs/" target="_blank" rel="noopener">Read the API docs ${icon("external")}</a></p>
        </div>
        <div class="empty-code-col">
          <div class="code-caption">Send your first span</div>
          ${codeBlock(snippet)}
        </div>
      </div>`;
  }

  function filteredEmptyMarkup() {
    return `
      <div class="empty-state panel">
        <h2>No traces match these filters</h2>
        <p class="empty-copy">Try a wider duration threshold, a different service, or include incomplete traces that are still waiting for their root span.</p>
        <button type="button" class="btn btn-secondary" data-clear-filters>Clear filters</button>
      </div>`;
  }

  function errorMarkup(error) {
    return `
      <div class="error-panel panel" role="alert">
        <h2>Could not load traces</h2>
        <p>${escapeHTML(error.message || "The request failed.")}</p>
        <button type="button" class="btn btn-secondary" data-retry-load>Try again</button>
      </div>`;
  }

  function renderList(updatedAt) {
    const items = viewState.items;
    renderNote(updatedAt);
    listWrap.classList.toggle("is-empty", items.length === 0);
    if (items.length === 0) {
      listWrap.innerHTML = hasActiveFilters(filters) ? filteredEmptyMarkup() : onboardingMarkup();
      loadMoreBtn.hidden = true;
      return;
    }

    const maxDuration = items.reduce((max, trace) => Math.max(max, Number(trace.duration_ms) || 0), 0);
    listWrap.innerHTML = `
      <div class="trace-columns" aria-hidden="true">
        <div>Started</div>
        <div>Trace</div>
        <div>Spans</div>
        <div>Duration</div>
        <div>Status</div>
      </div>
      <div class="trace-list">
        ${items.map((trace) => traceRow(trace, maxDuration, project.id)).join("")}
      </div>`;

    loadMoreBtn.hidden = !viewState.nextCursor;
    loadMoreBtn.disabled = false;
    loadMoreBtn.textContent = "Load older traces";
  }

  async function load({ mode = "replace" } = {}) {
    const append = mode === "append";
    const silent = mode === "refresh";
    if (append && viewState.loading) return;
    if (silent && viewState.loading) return;
    const seq = ++viewState.requestSeq;
    viewState.loading = true;

    if (append) {
      loadMoreBtn.disabled = true;
      loadMoreBtn.textContent = "Loading older traces…";
    } else if (!silent) {
      viewState.items = [];
      viewState.nextCursor = "";
      listWrap.classList.remove("is-empty");
      listWrap.innerHTML = `<div class="loading-block" role="status"><span class="pulse-mark" aria-hidden="true"></span><span>Loading traces…</span></div>`;
      noteEl.textContent = "Loading traces…";
      loadMoreBtn.hidden = true;
    }

    try {
      const payload = await api.listTraces(
        project.id,
        {
          limit: PAGE_SIZE,
          service: filters.service.trim(),
          status: filters.status,
          min_duration_ms: filters.minDuration,
          include_incomplete: filters.includeIncomplete ? "true" : "",
          cursor: append ? viewState.nextCursor : "",
        },
        ctx.signal,
      );
      if (seq !== viewState.requestSeq) return;
      const incoming = payload?.traces ?? [];
      viewState.items = append ? viewState.items.concat(incoming) : incoming;
      viewState.total = Number(payload?.total) || 0;
      viewState.nextCursor = payload?.next_cursor || "";
      viewState.loaded = true;
      viewState.loading = false;
      renderList(Date.now() * 1_000_000);
    } catch (error) {
      if (error?.name === "AbortError") return;
      if (seq !== viewState.requestSeq) return;
      viewState.loading = false;
      if (error?.status === 401) return;
      if (append) {
        showToast(error?.message || "Could not load older traces.", "error");
        loadMoreBtn.disabled = false;
        loadMoreBtn.textContent = "Load older traces";
        loadMoreBtn.hidden = !viewState.nextCursor;
        return;
      }
      if (silent) return;
      listWrap.classList.remove("is-empty");
      listWrap.innerHTML = errorMarkup(error);
      noteEl.textContent = "Could not load traces";
      loadMoreBtn.hidden = true;
    }
  }

  const debouncedFilterLoad = debounce(applyFiltersAndLoad, 400);

  const onInput = (event) => {
    const name = event.target?.name;
    if (name === "service" || name === "min_duration_ms") {
      if (name === "min_duration_ms") {
        const raw = String(event.target.value ?? "").trim();
        if (raw && !/^\d+$/.test(raw)) {
          showFilterError("Min duration must be a whole number of milliseconds.");
          return;
        }
        showFilterError("");
      }
      debouncedFilterLoad();
    }
  };
  const onChange = (event) => {
    const name = event.target?.name;
    if (name === "status" || name === "include_incomplete") {
      debouncedFilterLoad.cancel();
      applyFiltersAndLoad();
    }
  };

  form.addEventListener("input", onInput, { signal: ctx.signal });
  form.addEventListener("change", onChange, { signal: ctx.signal });
  form.addEventListener(
    "submit",
    (event) => {
      event.preventDefault();
      debouncedFilterLoad.cancel();
      applyFiltersAndLoad();
    },
    { signal: ctx.signal },
  );

  container.querySelector("#reset-filters").addEventListener(
    "click",
    () => {
      debouncedFilterLoad.cancel();
      filters.service = "";
      filters.status = "";
      filters.minDuration = "";
      filters.includeIncomplete = false;
      form.querySelector('[name="service"]').value = "";
      form.querySelector('[name="min_duration_ms"]').value = "";
      for (const radio of form.querySelectorAll('[name="status"]')) {
        radio.checked = radio.value === "";
      }
      form.querySelector('[name="include_incomplete"]').checked = false;
      showFilterError("");
      syncURL();
      load({ mode: "replace" });
    },
    { signal: ctx.signal },
  );

  refreshBtn.addEventListener(
    "click",
    () => {
      refreshBtn.classList.add("is-spinning");
      setTimeout(() => refreshBtn.classList.remove("is-spinning"), 700);
      load({ mode: "replace" });
    },
    { signal: ctx.signal },
  );

  loadMoreBtn.addEventListener("click", () => load({ mode: "append" }), { signal: ctx.signal });

  listWrap.addEventListener(
    "click",
    (event) => {
      if (event.target.closest("[data-clear-filters]")) {
        container.querySelector("#reset-filters").click();
      } else if (event.target.closest("[data-retry-load]")) {
        load({ mode: "replace" });
      }
    },
    { signal: ctx.signal },
  );

  function startAutoRefresh() {
    stopAutoRefresh();
    viewState.timer = setInterval(() => {
      if (document.hidden) return;
      load({ mode: "refresh" });
    }, 5000);
  }
  function stopAutoRefresh() {
    if (viewState.timer) {
      clearInterval(viewState.timer);
      viewState.timer = null;
    }
  }

  autoInput.addEventListener(
    "change",
    () => {
      autoRefresh = autoInput.checked;
      sessionStorage.setItem("traced.autoRefresh", autoRefresh ? "1" : "0");
      if (autoRefresh) startAutoRefresh();
      else stopAutoRefresh();
    },
    { signal: ctx.signal },
  );

  ctx.onCleanup(() => {
    debouncedFilterLoad.cancel();
    stopAutoRefresh();
  });

  if (autoRefresh) startAutoRefresh();
  load({ mode: "replace" });
}
