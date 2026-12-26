// Small formatting and DOM helpers shared across the console views.

const HTML_ESCAPES = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  '"': "&quot;",
  "'": "&#39;",
};

export function escapeHTML(value) {
  return String(value ?? "").replace(/[&<>"']/g, (char) => HTML_ESCAPES[char]);
}

export function shortId(id, head = 10, tail = 4) {
  if (!id) return "";
  if (id.length <= head + tail + 1) return id;
  return `${id.slice(0, head)}…${id.slice(-tail)}`;
}

const integerFormatter = new Intl.NumberFormat();

export function formatCount(value) {
  return integerFormatter.format(Number(value) || 0);
}

export function formatDurationMs(ms) {
  const value = Number(ms) || 0;
  if (value >= 1000) {
    const seconds = value / 1000;
    const decimals = seconds >= 100 ? 0 : seconds >= 10 ? 1 : 2;
    return `${seconds.toFixed(decimals).replace(/\.?0+$/, "")} s`;
  }
  if (value < 1 && value > 0) return `${value} ms`;
  return `${formatCount(Math.round(value))} ms`;
}

// Formats nanoseconds for trace durations, ruler labels and the span inspector.
export function formatDurationNs(ns) {
  const value = Number(ns) || 0;
  if (value >= 1_000_000_000) {
    return `${trimNumber(value / 1_000_000_000, 2)} s`;
  }
  if (value >= 1_000_000) {
    return `${trimNumber(value / 1_000_000, value >= 100_000_000 ? 0 : value >= 10_000_000 ? 1 : 2)} ms`;
  }
  if (value >= 1_000) {
    return `${trimNumber(value / 1_000, value >= 100_000 ? 0 : 1)} µs`;
  }
  return `${Math.round(value)} ns`;
}

export function formatTickNs(ns) {
  const value = Number(ns) || 0;
  if (value === 0) return "0";
  if (value >= 1_000_000_000) return `${trimNumber(value / 1_000_000_000, 2)} s`;
  if (value >= 1_000_000) return `${trimNumber(value / 1_000_000, 2)} ms`;
  if (value >= 1_000) return `${trimNumber(value / 1_000, 1)} µs`;
  return `${Math.round(value)} ns`;
}

function trimNumber(value, decimals) {
  const fixed = value.toFixed(decimals);
  return fixed.replace(/\.?0+$/, "");
}

function pad2(value) {
  return String(value).padStart(2, "0");
}

function pad3(value) {
  return String(value).padStart(3, "0");
}

export function toDate(ns) {
  return new Date(Number(ns) / 1_000_000);
}

export function formatClock(ns) {
  const date = toDate(ns);
  if (Number.isNaN(date.getTime())) return "—";
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}.${pad3(date.getMilliseconds())}`;
}

export function formatClockShort(ns) {
  const date = toDate(ns);
  if (Number.isNaN(date.getTime())) return "—";
  return `${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

const monthNames = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

export function formatDate(ns) {
  const date = toDate(ns);
  if (Number.isNaN(date.getTime())) return "—";
  const year = date.getFullYear();
  const now = new Date();
  const yearSuffix = year === now.getFullYear() ? "" : `, ${year}`;
  return `${monthNames[date.getMonth()]} ${date.getDate()}${yearSuffix}`;
}

export function formatDateTime(ns) {
  const date = toDate(ns);
  if (Number.isNaN(date.getTime())) return "—";
  const year = date.getFullYear();
  return `${monthNames[date.getMonth()]} ${date.getDate()}, ${year} ${formatClock(ns)}`;
}

export function formatUtcDateTime(ns) {
  const date = toDate(ns);
  if (Number.isNaN(date.getTime())) return "—";
  return `${date.toISOString().slice(0, 23).replace("T", " ")} UTC`;
}

export function formatDateTimeFromISO(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return formatDateTime(date.getTime() * 1_000_000);
}

export function formatRetention(seconds) {
  if (seconds === null || seconds === undefined) return "Keep forever";
  const value = Number(seconds);
  if (!Number.isFinite(value) || value <= 0) return "Keep forever";
  if (value % 86400 === 0) {
    const days = value / 86400;
    return `Keep ${days} ${days === 1 ? "day" : "days"}`;
  }
  if (value % 3600 === 0) {
    const hours = value / 3600;
    return `Keep ${hours} ${hours === 1 ? "hour" : "hours"}`;
  }
  if (value % 60 === 0) {
    const minutes = value / 60;
    return `Keep ${minutes} ${minutes === 1 ? "minute" : "minutes"}`;
  }
  return `Keep ${formatCount(value)} seconds`;
}

export function retentionSentence(seconds) {
  if (seconds === null || seconds === undefined) {
    return "Traces in this project are kept forever.";
  }
  const formatted = formatRetention(seconds).replace(/^Keep /, "");
  return `Traces older than ${formatted} are removed automatically.`;
}

export function retentionFormFromSeconds(seconds) {
  if (seconds === null || seconds === undefined) {
    return { mode: "forever", customSeconds: "" };
  }
  const value = Number(seconds);
  const presets = { 3600: "1h", 86400: "24h", 604800: "7d", 2592000: "30d" };
  if (presets[value]) return { mode: presets[value], customSeconds: "" };
  return { mode: "custom", customSeconds: String(value) };
}

export function parseRetentionForm(mode, customValue) {
  if (mode === "forever") return { ok: true, seconds: null };
  const presetSeconds = { "1h": 3600, "24h": 86400, "7d": 604800, "30d": 2592000 };
  if (mode in presetSeconds) return { ok: true, seconds: presetSeconds[mode] };
  const text = String(customValue ?? "").trim();
  if (!text || !/^\d+$/.test(text)) {
    return { ok: false, error: "Enter a whole number of seconds." };
  }
  const value = Number(text);
  if (value < 1) return { ok: false, error: "Retention must be at least 1 second." };
  if (value > 9_000_000_000) return { ok: false, error: "Retention is too large." };
  return { ok: true, seconds: value };
}

export function slugify(name) {
  return String(name ?? "")
    .toLowerCase()
    .trim()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 63);
}

const SERVICE_VARS = [
  "--svc-1",
  "--svc-2",
  "--svc-3",
  "--svc-4",
  "--svc-5",
  "--svc-6",
  "--svc-7",
  "--svc-8",
];

export function serviceColor(service) {
  const text = String(service ?? "");
  let hash = 0;
  for (let index = 0; index < text.length; index += 1) {
    hash = (hash * 31 + text.charCodeAt(index)) >>> 0;
  }
  return `var(${SERVICE_VARS[hash % SERVICE_VARS.length]})`;
}

export function roleCanAdminister(role) {
  return role === "owner" || role === "admin";
}

export function roleCanManage(role) {
  return role === "owner" || role === "admin" || role === "member";
}

export function debounce(fn, delay) {
  let timer = null;
  const wrapped = (...args) => {
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      fn(...args);
    }, delay);
  };
  wrapped.cancel = () => {
    if (timer) clearTimeout(timer);
    timer = null;
  };
  return wrapped;
}

export async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to the legacy path below.
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.setAttribute("readonly", "");
    textarea.style.position = "fixed";
    textarea.style.opacity = "0";
    document.body.appendChild(textarea);
    textarea.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}

export function formatVersion(version) {
  const value = String(version || "").trim();
  if (!value || value === "dev") return "dev build";
  return value.startsWith("v") ? value : `v${value}`;
}
