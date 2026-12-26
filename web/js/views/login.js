// Login screen and auth-disabled explanation. Rendered without the application shell.

import { codeBlock, brandMark, icon } from "../ui.js";

function brandPanelHTML() {
  return `
    <div class="login-brand-panel">
      <a class="login-brand" href="/" data-link>
        ${brandMark()}
        <span>Traced</span>
      </a>
      <div class="login-pitch">
        <h2>Follow a request across every service.</h2>
        <p>Traced assembles spans from polyglot applications into one timeline — whether they arrive over OTLP, HTTP, or the Python SDK.</p>
      </div>
      <div class="login-art" aria-hidden="true">
        <svg viewBox="0 0 560 236" fill="none" xmlns="http://www.w3.org/2000/svg">
          <g stroke="currentColor" stroke-opacity="0.12" stroke-width="1">
            <path d="M40 20v196M170 20v196M300 20v196M430 20v196"/>
          </g>
          <g fill="#8fa6ff">
            <rect x="40" y="34" width="212" height="12" rx="2" fill-opacity="0.92"/>
            <rect x="292" y="64" width="112" height="12" rx="2" fill-opacity="0.55"/>
            <rect x="128" y="94" width="86" height="12" rx="2" fill-opacity="0.72"/>
            <rect x="248" y="124" width="142" height="12" rx="2" fill="#ef6a52"/>
            <rect x="72" y="154" width="170" height="12" rx="2" fill-opacity="0.48"/>
            <rect x="352" y="184" width="128" height="12" rx="2" fill="#f1f5f0" fill-opacity="0.78"/>
            <rect x="430" y="214" width="94" height="6" rx="2" fill-opacity="0.34"/>
          </g>
          <path d="M40 110h72l18-34 30 62 22-42 14 20h56" stroke="#f1f5f0" stroke-width="2" stroke-opacity="0.55" stroke-linecap="square"/>
          <circle cx="252" cy="116" r="4" fill="#ef6a52"/>
        </svg>
      </div>
      <p class="login-brand-foot">Open source · self-hosted on your own infrastructure</p>
    </div>`;
}

export function renderLogin(container, ctx) {
  if (!ctx.state.meta?.auth_enabled) {
    container.innerHTML = `
      <div class="login-layout">
        ${brandPanelHTML()}
        <div class="login-form-panel">
          <div class="login-card">
            <h1>Sign-in is off</h1>
            <p class="login-sub">This instance runs in single-project compatibility mode, so the console opens straight into the default project.</p>
            <a class="btn btn-primary btn-block" href="/" data-link>Open the console</a>
            <div class="login-divider"><span>To enable accounts, workspaces, and scoped API keys</span></div>
            ${codeBlock(`AUTH_ENABLED=true\nDATABASE_URL=postgres://traced:change-me@db:5432/traced?sslmode=disable\nBOOTSTRAP_EMAIL=you@example.com\nBOOTSTRAP_PASSWORD=change-me-now`)}
            <p class="login-footnote">Restart the API after updating the environment. <a href="/docs/" target="_blank" rel="noopener">Read the setup docs</a>.</p>
          </div>
        </div>
      </div>`;
    return;
  }

  const notice = ctx.state.loginReason
    ? `<div class="notice notice-warn" role="status">${icon("alert")}<div>${ctx.state.loginReason}</div></div>`
    : "";

  container.innerHTML = `
    <div class="login-layout">
      ${brandPanelHTML()}
      <div class="login-form-panel">
        <div class="login-card">
          <h1>Sign in</h1>
          <p class="login-sub">Use the account created with <code>traced admin</code> or by your workspace owner.</p>
          ${notice}
          <form id="login-form" class="form-stack" novalidate>
            <div class="field">
              <label for="login-email">Email</label>
              <input id="login-email" name="email" type="email" autocomplete="username" placeholder="you@example.com" required autofocus>
            </div>
            <div class="field">
              <label for="login-password">Password</label>
              <input id="login-password" name="password" type="password" autocomplete="current-password" required>
            </div>
            <p class="form-error" id="login-error" role="alert" hidden></p>
            <button type="submit" class="btn btn-primary btn-block" id="login-submit">Sign in</button>
          </form>
          <p class="login-footnote">Lost access? Ask a workspace owner or run <code>traced admin bootstrap</code> from the API container.</p>
        </div>
      </div>
    </div>`;

  ctx.state.loginReason = "";
  const form = container.querySelector("#login-form");
  const emailInput = container.querySelector("#login-email");
  const passwordInput = container.querySelector("#login-password");
  const errorEl = container.querySelector("#login-error");
  const submit = container.querySelector("#login-submit");

  const showError = (message) => {
    errorEl.textContent = message;
    errorEl.hidden = !message;
  };

  form.addEventListener(
    "submit",
    async (event) => {
      event.preventDefault();
      showError("");
      const email = emailInput.value.trim();
      const password = passwordInput.value;
      if (!email) {
        showError("Enter your email address.");
        emailInput.focus();
        return;
      }
      if (!password) {
        showError("Enter your password.");
        passwordInput.focus();
        return;
      }
      submit.disabled = true;
      submit.textContent = "Signing in…";
      try {
        await ctx.completeLogin(email, password);
      } catch (error) {
        if (error?.name === "AbortError") return;
        submit.disabled = false;
        submit.textContent = "Sign in";
        let message;
        if (error?.status === 401) message = "Email or password is incorrect.";
        else if (error?.status === 403) message = error.message || "Sign-in is disabled on this server.";
        else message = error?.message || "Could not sign in.";
        showError(message);
        passwordInput.focus();
        passwordInput.select();
      }
    },
    { signal: ctx.signal },
  );
  emailInput.focus();
}
