// Settings app. Plain JavaScript, no libraries. All text goes into the page
// with textContent, never as HTML.

const CATEGORIES = ["status", "settings", "logs", "security"];
const CATEGORY_NAMES = { status: "Status", settings: "Settings", logs: "Logs", security: "Security" };
const NARROW = window.matchMedia("(max-width: 699px)");

const $ = (id) => document.getElementById(id);
const app = $("app");
const main = $("main");

const state = {
  csrf: "",
  connectors: [],
  id: "",
  cat: "status",
  detail: null,
  timers: [],
  dirty: false,
  dirtyGroups: new Set(),
  logService: "",
  logLines: 200,
  logPaused: false,
};

// ---- small helpers ----------------------------------------------------

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") node.className = v;
    else if (k === "text") node.textContent = v;
    else if (k.startsWith("on")) node.addEventListener(k.slice(2), v);
    else if (k in node && typeof v !== "string") node[k] = v;
    else node.setAttribute(k, v === true ? "" : v);
  }
  for (const child of children.flat()) {
    if (child === null || child === undefined || child === false) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return node;
}

function toast(text, isError = false) {
  const t = $("toast");
  t.textContent = text;
  t.classList.toggle("error", isError);
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => { t.hidden = true; }, isError ? 6000 : 3000);
}

function duration(seconds) {
  if (seconds < 60) return `${seconds} s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min`;
  if (seconds < 172800) return `${Math.floor(seconds / 3600)} h`;
  return `${Math.floor(seconds / 86400)} days`;
}

function every(ms, fn) {
  const id = setInterval(() => { if (!document.hidden) fn(); }, ms);
  state.timers.push(id);
}

function stopTimers() {
  state.timers.forEach(clearInterval);
  state.timers = [];
}

function storageGet(key) {
  try { return localStorage.getItem(key); } catch { return null; }
}

function storageSet(key, value) {
  try { localStorage.setItem(key, value); } catch { /* private mode */ }
}

// ---- server calls -----------------------------------------------------

class ApiError extends Error {
  constructor(status, body) {
    super(body.error || `Error ${status}`);
    this.status = status;
    this.body = body;
  }
}

async function api(method, path, body, retried = false) {
  const opts = { method, headers: { Accept: "application/json" }, credentials: "same-origin" };
  if (method !== "GET") {
    opts.headers["X-CSRF-Token"] = state.csrf;
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body ?? {});
  }
  let res;
  try {
    res = await fetch(path, opts);
  } catch {
    throw new ApiError(0, { error: "The settings app isn't answering. Is its service running?" });
  }
  const data = await res.json().catch(() => ({}));
  if (res.ok) return data;
  if (data.login) {
    location.href = "/login";
    throw new ApiError(res.status, data);
  }
  if (data.reauth && !retried) {
    const ok = await askPassword(data.error);
    if (!ok) throw new ApiError(res.status, { error: "Cancelled." });
    return api(method, path, body, true);
  }
  throw new ApiError(res.status, data);
}

// The password prompt: a normal login form, so password managers can fill it.
function askPassword(text) {
  const dialog = $("confirm");
  const form = $("confirm-form");
  const input = $("confirm-password");
  const error = $("confirm-error");
  $("confirm-text").textContent = text || "Enter your password to confirm.";
  error.hidden = true;
  input.value = "";
  return new Promise((resolve) => {
    const finish = (ok) => {
      form.removeEventListener("submit", onSubmit);
      $("confirm-cancel").removeEventListener("click", onCancel);
      dialog.removeEventListener("cancel", onCancel);
      dialog.close();
      resolve(ok);
    };
    const onCancel = (e) => { e.preventDefault(); finish(false); };
    const onSubmit = async (e) => {
      e.preventDefault();
      try {
        await api("POST", "/api/reauth", { password: input.value }, true);
        finish(true);
      } catch (err) {
        error.textContent = err.message;
        error.hidden = false;
        input.select();
      }
    };
    form.addEventListener("submit", onSubmit);
    $("confirm-cancel").addEventListener("click", onCancel);
    dialog.addEventListener("cancel", onCancel);
    dialog.showModal();
    input.focus();
  });
}

// ---- sidebar ----------------------------------------------------------

function isOpen() {
  return NARROW.matches ? app.classList.contains("open") : !app.classList.contains("collapsed");
}

function setSidebar(open, remember = true) {
  if (NARROW.matches) {
    app.classList.toggle("open", open);
    $("scrim").hidden = !open;
    main.inert = open;
    document.querySelector(".topbar").inert = false;
    if (open) $("sidebar").querySelector("button")?.focus();
  } else {
    app.classList.toggle("collapsed", !open);
    if (remember) storageSet("sidebar", open ? "expanded" : "collapsed");
  }
  $("toggle").setAttribute("aria-expanded", String(open));
}

function layoutChanged() {
  app.classList.remove("open");
  $("scrim").hidden = true;
  main.inert = false;
  if (NARROW.matches) {
    $("toggle").setAttribute("aria-expanded", "false");
  } else {
    setSidebar(storageGet("sidebar") !== "collapsed", false);
  }
}

$("toggle").addEventListener("click", () => setSidebar(!isOpen()));
$("scrim").addEventListener("click", () => { setSidebar(false); $("toggle").focus(); });
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && NARROW.matches && app.classList.contains("open")) {
    setSidebar(false);
    $("toggle").focus();
  }
});
NARROW.addEventListener("change", layoutChanged);

$("logout").addEventListener("click", async () => {
  try { await api("POST", "/api/logout"); } catch { /* signed out anyway */ }
  location.href = "/login";
});

function renderSidebar() {
  const list = $("connectors");
  list.replaceChildren();
  for (const c of state.connectors) {
    const notes = { new: "New – review", changed: "Changed – review", broken: "Problem" };
    const btn = el("button", {
      type: "button",
      title: c.name,
      "aria-current": c.id === state.id ? "true" : "false",
      onclick: () => {
        go(c.id, state.cat);
        if (NARROW.matches) setSidebar(false);
      },
    },
    el("span", { class: "badge", text: c.short }),
    el("span", { class: "name", text: c.name }),
    notes[c.state] ? el("span", { class: `note ${c.state}`, text: notes[c.state] }) : null);
    list.append(el("li", {}, btn));
  }
}

async function loadConnectors() {
  state.connectors = await api("GET", "/api/connectors");
  renderSidebar();
}

// ---- routing: #/<connector>/<category> ---------------------------------

function go(id, cat) {
  location.hash = `#/${encodeURIComponent(id)}/${cat}`;
}

function parseHash() {
  const [, id = "", cat = ""] = location.hash.split("/");
  return { id: decodeURIComponent(id), cat: CATEGORIES.includes(cat) ? cat : "status" };
}

window.addEventListener("hashchange", () => route());

let lastHash = "";

async function route() {
  if (state.dirty && location.hash !== lastHash) {
    if (!confirm("You have unsaved changes. Leave without saving?")) {
      history.replaceState(null, "", lastHash);
      return;
    }
  }
  state.dirty = false;
  state.dirtyGroups.clear();
  stopTimers();

  let { id, cat } = parseHash();
  if (!state.connectors.some((c) => c.id === id)) {
    id = storageGet("connector") || "";
    if (!state.connectors.some((c) => c.id === id)) id = state.connectors[0]?.id || "";
    if (id) {
      history.replaceState(null, "", `#/${encodeURIComponent(id)}/${cat}`);
    }
  }
  lastHash = location.hash;
  state.id = id;
  state.cat = cat;
  storageSet("connector", id);

  document.querySelectorAll("#tabs a").forEach((a) => {
    a.href = id ? `#/${encodeURIComponent(id)}/${a.dataset.cat}` : "#";
    if (a.dataset.cat === cat) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
  renderSidebar();

  if (!id) {
    main.replaceChildren(el("div", { class: "page" },
      el("h1", { text: "No connectors yet" }),
      el("p", { class: "muted", text: "Add one in Termux with: mcp-settings add <connector.json>" })));
    return;
  }

  try {
    state.detail = await api("GET", `/api/connectors/${encodeURIComponent(id)}`);
  } catch (err) {
    main.replaceChildren(el("p", { class: "error", text: err.message }));
    return;
  }
  render();
}

function render() {
  const d = state.detail;
  const page = el("div", { class: "page" });
  const title = el("h1", {}, el("span", { class: "badge", text: d.short }), d.name);
  page.append(el("div", { class: "header" }, title,
    d.description ? el("p", { class: "muted", text: d.description }) : null));
  document.title = `${d.name} · ${CATEGORY_NAMES[state.cat]}`;

  if (d.state === "broken") {
    page.append(el("div", { class: "section" },
      el("h2", { text: "This connector file has a problem" }),
      el("p", { class: "error", text: d.error }),
      el("p", { class: "muted", text: "Fix the file, then add it again in Termux: mcp-settings add <file>. To see every problem: mcp-settings check" })));
  } else if (d.state !== "ready") {
    page.append(renderReview(d));
  } else {
    ({ status: renderStatus, settings: renderSettings, logs: renderLogs, security: renderSecurity })[state.cat](page, d);
  }
  main.replaceChildren(page);
  main.scrollTop = 0;
}

// ---- review of a new or changed connector -------------------------------

function renderReview(d) {
  const section = el("div", { class: "section review" });
  section.append(el("h2", { text: d.state === "new" ? "New connector – review it first" : "This connector file changed – review it again" }));
  section.append(el("p", { class: "muted", text: "Until you approve it, the app won't read its settings, show its logs or run its buttons. This is what the file allows:" }));

  const dl = el("dl");
  dl.append(el("dt", { text: "Services it controls" }),
    el("dd", {}, d.services.length ? el("ul", {}, d.services.map((s) => el("li", {}, el("code", { text: s.name }), s.label ? ` – ${s.label}` : ""))) : "none"));
  dl.append(el("dt", { text: "Settings it can change" }),
    el("dd", {}, d.settings.length ? el("ul", {}, d.settings.map((g) => el("li", {},
      el("code", { text: g.file }), ": ",
      g.fields.map((f) => f.key + (f.type === "secret" ? " (secret)" : "") + (f.readonly ? " (read only)" : "")).join(", ")))) : "none"));
  dl.append(el("dt", { text: "Buttons and the commands they run" }),
    el("dd", {}, d.actions.length ? el("ul", {}, d.actions.map((a) => el("li", {}, `${a.label}: `, el("code", { text: a.command })))) : "none"));
  section.append(dl);

  const approve = el("button", {
    type: "button", class: "primary", text: "Approve",
    onclick: async () => {
      approve.disabled = true;
      try {
        await api("POST", `/api/connectors/${encodeURIComponent(d.id)}/approve`, { hash: d.hash });
        toast(`${d.name} approved.`);
        await loadConnectors();
        await route();
      } catch (err) {
        toast(err.message, true);
        approve.disabled = false;
      }
    },
  });
  section.append(el("div", { class: "row end" }, el("span", { class: "muted small", text: `File ${d.hash.slice(0, 12)}` }), el("span", { class: "spacer" }), approve));
  return section;
}

// ---- status -------------------------------------------------------------

function renderStatus(page, d) {
  const section = el("div", { class: "section" }, el("h2", { text: "Services" }));
  const list = el("ul", { class: "services" });
  section.append(list);
  page.append(section);

  async function refresh() {
    let statuses;
    try {
      statuses = await api("GET", `/api/connectors/${encodeURIComponent(d.id)}/status`);
    } catch (err) {
      list.replaceChildren(el("li", { class: "error", text: err.message }));
      return;
    }
    list.replaceChildren(...statuses.map((s) => serviceRow(d, s, refresh)));
  }
  if (d.services.length) {
    refresh();
    every(5000, refresh);
  } else {
    list.append(el("li", { class: "muted", text: "This connector has no services." }));
  }

  renderActions(page, d, "status", "Checks");
}

function serviceRow(d, s, refresh) {
  const words = { run: "running", down: "stopped", finish: "stopping", missing: "not installed", unknown: "unknown" };
  let text = words[s.state] || s.state;
  if (s.state === "run" || s.state === "down") text += ` · ${duration(s.seconds)}`;
  if (s.disabled) text += " · doesn't start by itself";
  if (s.detail) text += ` · ${s.detail}`;

  const op = (name) => async (e) => {
    const btn = e.currentTarget;
    btn.disabled = true;
    try {
      const res = await api("POST", `/api/connectors/${encodeURIComponent(d.id)}/services/${encodeURIComponent(s.name)}/${name}`);
      if (res.self) {
        toast("Restarting the settings app…");
        setTimeout(() => location.reload(), 3000);
        return;
      }
      toast(`${s.label}: ${name === "stop" ? "stopped" : name === "start" ? "started" : "restarted"}.`);
    } catch (err) {
      toast(err.message, true);
    }
    btn.disabled = false;
    refresh();
  };

  const running = s.state === "run";
  const missing = s.state === "missing";
  return el("li", {},
    el("div", { class: "what" },
      el("strong", { text: s.label }),
      el("span", { class: `state ${s.state} small`, text: text }),
      el("div", { class: "muted small mono", text: s.name })),
    el("div", { class: "row" },
      !running ? el("button", { type: "button", text: "Start", disabled: missing, onclick: op("start") }) : null,
      running && !s.self ? el("button", { type: "button", text: "Stop", onclick: op("stop") }) : null,
      el("button", { type: "button", text: "Restart", disabled: missing, onclick: op("restart") })));
}

// ---- buttons (actions) ----------------------------------------------------

function renderActions(page, d, category, heading) {
  const actions = d.actions.filter((a) => a.category === category && !a.hidden);
  if (!actions.length) return;
  const section = el("div", { class: "section" }, el("h2", { text: heading }));
  const list = el("ul", { class: "actions" });
  const jobBox = el("div", { class: "job", hidden: true });
  for (const a of actions) {
    const btn = el("button", {
      type: "button", class: a.confirm ? "danger" : "", text: "Run",
      onclick: async () => {
        // Buttons with inputs ask for their numbers first.
        let inputs;
        if (a.inputs && a.inputs.length) {
          inputs = await askInputs(a);
          if (!inputs) return;
        }
        // Buttons that change something ask for the password every time.
        if (a.confirm && !(await askPassword(`${a.label}? ${a.help || ""}`.trim()))) return;
        btn.disabled = true;
        try {
          const job = await api("POST", `/api/connectors/${encodeURIComponent(d.id)}/actions/${encodeURIComponent(a.id)}`, inputs ? { inputs } : {});
          for (const inp of a.inputs || []) inp.value = inputs[inp.name];
          followJob(job, jobBox);
        } catch (err) {
          toast(err.message, true);
        }
        btn.disabled = false;
      },
    });
    list.append(el("li", {},
      el("div", { class: "what" },
        el("strong", { text: a.label }),
        a.help ? el("span", { class: "muted small", text: a.help }) : null),
      btn));
  }
  section.append(list, jobBox);
  page.append(section);
}

// A small form with one number field per input. Resolves to {name: number}
// or null when cancelled. The server checks the values again.
function askInputs(a) {
  const fields = a.inputs.map((inp) => {
    // An empty field counts as 0 (or the minimum, if that is above 0).
    const input = el("input", { type: "number", inputmode: "numeric", min: String(inp.min), max: String(inp.max), step: "1", placeholder: String(Math.max(0, inp.min)), value: String(inp.value), id: `in-${inp.name}` });
    return { inp, input, row: el("label", { class: "input-row", for: `in-${inp.name}` }, el("span", { text: inp.label }), input) };
  });
  const error = el("p", { class: "error", hidden: true });
  const cancel = el("button", { type: "button", text: "Cancel" });
  const ok = el("button", { type: "submit", class: "danger", text: "Continue" });
  const form = el("form", { method: "dialog" },
    el("h2", { text: a.label }),
    a.help ? el("p", { class: "muted small", text: a.help }) : null,
    fields.map((f) => f.row), error, el("div", { class: "row" }, cancel, ok));
  const dialog = el("dialog", { class: "inputs" }, form);
  document.body.append(dialog);
  return new Promise((resolve) => {
    const finish = (v) => { dialog.close(); dialog.remove(); resolve(v); };
    cancel.addEventListener("click", () => finish(null));
    dialog.addEventListener("cancel", (e) => { e.preventDefault(); finish(null); });
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      const out = {};
      for (const { inp, input } of fields) {
        const raw = input.value.trim();
        const n = raw === "" ? Math.max(0, inp.min) : Number(raw);
        if (!Number.isInteger(n) || n < inp.min || n > inp.max) {
          error.textContent = `${inp.label}: ${inp.min}–${inp.max}`;
          error.hidden = false;
          input.focus();
          return;
        }
        out[inp.name] = n;
      }
      finish(out);
    });
    dialog.showModal();
    fields[0]?.input.focus();
  });
}

function followJob(job, box) {
  const head = el("h3");
  const out = el("pre", { class: "output" });
  box.replaceChildren(head, out);
  box.hidden = false;

  const show = (j) => {
    head.textContent = j.running
      ? `${j.label} – running (${duration(j.seconds)})…`
      : `${j.label} – ${j.error ? j.error : j.exit_code === 0 ? "done" : `failed (exit code ${j.exit_code})`}`;
    const atEnd = out.scrollTop + out.clientHeight >= out.scrollHeight - 8;
    out.textContent = j.output || (j.running ? "" : "(no output)");
    if (atEnd) out.scrollTop = out.scrollHeight;
  };
  show(job);
  if (!job.running) return;

  const id = setInterval(async () => {
    try {
      const j = await api("GET", `/api/jobs/${encodeURIComponent(job.id)}`);
      show(j);
      if (!j.running) clearInterval(id);
    } catch (err) {
      head.textContent = err.message;
      clearInterval(id);
    }
  }, 1000);
  state.timers.push(id);
}

// ---- settings ------------------------------------------------------------

function renderSettings(page, d) {
  state.versions = {};
  for (const g of d.settings) state.versions[g.file] = g.version;
  if (!d.settings.length) {
    page.append(el("p", { class: "muted", text: "This connector has no settings." }));
    return;
  }
  for (const g of d.settings) page.append(settingsGroup(d, g));
}

function settingsGroup(d, g) {
  const form = el("form", { class: "section", novalidate: true });
  form.append(el("h2", { text: g.title }), el("p", { class: "muted small mono", text: g.file }));
  if (g.error) {
    form.append(el("p", { class: "error", text: g.error }));
    return form;
  }
  if (g.missing) form.append(el("p", { class: "muted", text: "This file doesn't exist yet; saving creates it." }));

  const inputs = {};
  const errors = {};
  const peers = []; // list fields of this group, for moving items between them
  for (const f of g.fields) {
    const { wrap, input, error } = f.type === "list" ? listInput(f, d, g, peers) : fieldInput(f);
    inputs[f.key] = input;
    errors[f.key] = error;
    form.append(wrap);
  }

  const dirtyNote = el("span", { class: "dirty", text: "Unsaved changes", hidden: true });
  const save = el("button", { type: "submit", class: "primary", text: "Save", disabled: true });
  const restartBox = el("input", { type: "checkbox", checked: true });
  const foot = el("div", { class: "form-foot" });
  if (g.restart.length) {
    foot.append(el("label", {}, restartBox, `Restart ${g.restart.join(", ")} after saving`));
  }
  foot.append(el("span", { class: "spacer" }), dirtyNote, save);
  form.append(foot);

  const values = () => {
    const out = {};
    for (const f of g.fields) {
      if (f.readonly || f.complex) continue;
      const input = inputs[f.key];
      let v = f.type === "bool" ? (input.checked ? "true" : "false") : input.value;
      if (f.type === "text") v = v.replace(/\s*\n\s*/g, " ").trim();
      out[f.key] = v;
    }
    return out;
  };
  let initial = JSON.stringify(values());
  const changed = () => {
    const dirty = JSON.stringify(values()) !== initial;
    dirtyNote.hidden = !dirty;
    save.disabled = !dirty;
    if (dirty) state.dirtyGroups.add(g.index);
    else state.dirtyGroups.delete(g.index);
    state.dirty = state.dirtyGroups.size > 0;
  };
  form.addEventListener("input", changed);
  form.addEventListener("change", changed);

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    Object.values(errors).forEach((x) => { x.hidden = true; });
    save.disabled = true;
    try {
      const res = await api("POST", `/api/connectors/${encodeURIComponent(d.id)}/settings`, {
        group: g.index, version: state.versions[g.file], values: values(), restart: restartBox.checked,
      });
      if (!res.ok) {
        for (const [key, msg] of Object.entries(res.errors || {})) {
          if (errors[key]) { errors[key].textContent = msg; errors[key].hidden = false; }
        }
        toast("Please check the marked settings.", true);
        save.disabled = false;
        return;
      }
      let text = res.changed.length ? `Saved ${res.changed.length} setting${res.changed.length > 1 ? "s" : ""}.` : "Nothing changed.";
      if (res.restarted.length) text += ` Restarted ${res.restarted.join(", ")}.`;
      const failed = Object.keys(res.restart_failed || {});
      if (failed.length) text += ` Restart failed: ${failed.join(", ")}.`;
      toast(text, failed.length > 0);
      state.detail = await api("GET", `/api/connectors/${encodeURIComponent(d.id)}`);
      for (const fresh of state.detail.settings) state.versions[fresh.file] = fresh.version;
      state.dirtyGroups.delete(g.index);
      if (state.dirtyGroups.size === 0) {
        state.dirty = false;
        render();
        return;
      }
      // Other groups have unsaved edits: keep them, just mark this one saved.
      for (const f of g.fields) {
        if (f.type === "secret" && inputs[f.key].value) {
          inputs[f.key].value = "";
          inputs[f.key].placeholder = "set – leave empty to keep it";
        }
      }
      initial = JSON.stringify(values());
      changed();
    } catch (err) {
      toast(err.message, true);
      save.disabled = false;
    }
  });
  return form;
}

function fieldInput(f) {
  const id = `f-${f.key}`;
  const disabled = f.readonly || f.complex;
  let input;
  switch (f.type) {
    case "text":
      input = el("textarea", { id, rows: 4, spellcheck: "false" });
      input.value = f.value;
      break;
    case "int":
      input = el("input", { id, type: "number", inputmode: "numeric", step: "1", min: f.min ?? undefined, max: f.max ?? undefined });
      input.value = f.value;
      break;
    case "bool":
      input = el("input", { id, type: "checkbox" });
      input.checked = f.value === "true";
      break;
    case "enum": {
      input = el("select", { id });
      const options = f.options.includes(f.value) ? f.options : [f.value, ...f.options];
      for (const o of options) input.append(el("option", { value: o, text: o === "" ? "(not set – default)" : o }));
      input.value = f.value;
      break;
    }
    case "secret":
      input = el("input", {
        id, type: "password", autocomplete: "off", spellcheck: "false",
        placeholder: f.set ? "set – leave empty to keep it" : "not set",
      });
      break;
    default:
      input = el("input", { id, type: "text", autocomplete: "off", autocapitalize: "none", spellcheck: "false", placeholder: f.placeholder || undefined });
      input.value = f.value;
  }
  input.disabled = disabled;

  const tags = [];
  if (f.type === "secret") tags.push("secret");
  if (f.readonly) tags.push("read only");
  if (f.security && f.type !== "secret") tags.push("asks for password");

  const label = el("span", { class: "label" }, f.label, tags.map((t) => el("span", { class: "tag", text: t })));
  const error = el("p", { class: "error", hidden: true });
  let wrap;
  if (f.type === "bool") {
    wrap = el("div", { class: "field check" }, el("label", { for: id }, input, label));
  } else {
    wrap = el("div", { class: "field" }, el("label", { for: id }, label, input));
  }
  if (f.help) wrap.append(el("p", { class: "help", text: f.help }));
  if (f.complex) wrap.append(el("p", { class: "help", text: "This value uses shell features; change it in Termux." }));
  wrap.append(error);
  return { wrap, input, error };
}

// A list field: the items as rows with a remove button, and a search box
// that finds names in the connector's choices ("mike" → Mike Tyler, Mike
// Work). The value is the items joined with commas, kept in a hidden input
// so the form treats it like any other field.
//
// List fields of the same group that search the same choices exclude each
// other: adding an item to one removes it from the other (it moves), and
// search results leave out what this list already has.
function listInput(f, d, g, peers = []) {
  const id = `f-${f.key}`;
  const disabled = f.readonly || f.complex;
  const hidden = el("input", { type: "hidden" });
  let items = (f.items || []).map((x) => ({ ...x }));
  hidden.value = items.map((x) => x.value).join(",");

  const rows = el("ul", { class: "list-items" });
  const search = el("input", {
    id, type: "search", autocomplete: "off", autocapitalize: "none", spellcheck: "false",
    placeholder: f.choices ? "Search a name or number…" : "Add…", disabled,
  });
  const results = el("ul", { class: "list-results", hidden: true });
  const note = el("p", { class: "help", hidden: true });

  // Same item written two ways: "123" and "123@something".
  const norm = (v) => String(v).trim().replace(/^\+/, "").replace(/@[^@]*$/, "");
  const has = (v) => items.some((x) => norm(x.value) === norm(v));
  const others = () => peers.filter((p) => p.f !== f && f.choices && p.f.choices === f.choices);
  const me = {
    f,
    has,
    remove: (v) => {
      const before = items.length;
      items = items.filter((x) => norm(x.value) !== norm(v));
      if (items.length !== before) update();
    },
  };
  peers.push(me);

  const update = () => {
    hidden.value = items.map((x) => x.value).join(",");
    hidden.dispatchEvent(new Event("input", { bubbles: true }));
    drawRows();
  };
  const add = (c) => {
    for (const p of others()) {
      if (p.has(c.value)) p.remove(c.value);
    }
    if (!has(c.value)) items.push(c);
    search.value = "";
    results.hidden = true;
    note.hidden = true;
    update();
    search.focus();
  };
  const drawRows = () => {
    rows.replaceChildren(...items.map((x) => el("li", {},
      el("span", { class: "what" },
        el("span", { class: "name", text: x.label }),
        x.detail ? el("span", { class: "muted small", text: x.detail }) : null),
      el("button", {
        type: "button", class: "remove", text: "✕", "aria-label": `Remove ${x.label}`, disabled,
        onclick: () => { items = items.filter((y) => y.value !== x.value); update(); },
      }))));
    if (!items.length) rows.append(el("li", { class: "muted", text: "Nothing added yet." }));
  };

  // A list without a names file (paths, words, commands): whatever is typed can
  // be added, if it fits the field's format and the env file can hold it.
  const plain = (q) => {
    const v = q.trim();
    if (!v || /["',\\$`\s]/.test(v)) return null;
    if (f.pattern && !new RegExp(`^(?:${f.pattern})$`).test(v)) return null;
    return { value: v, label: v, detail: "typed in" };
  };

  // Something typed that isn't in the list can still be added: a phone
  // number (digits) or an ID that fits the field's format.
  const typed = (q) => {
    if (!f.choices) return plain(q);
    const digits = q.replace(/[\s()\/-]/g, "");
    // International only: +43 664 …, 0043 664 … or 43664 …; a national
    // 0664 … can't be told apart from other countries.
    const intl = digits.match(/^(?:\+|00)(\d{7,20})$/) || digits.match(/^([1-9]\d{9,19})$/);
    if (intl) return { value: intl[1], label: "+" + intl[1], detail: "number typed in" };
    if (q.includes("@") && f.pattern && new RegExp(`^(?:${f.pattern})$`).test(q.trim())) {
      return { value: q.trim(), label: q.trim(), detail: "ID typed in" };
    }
    return null;
  };

  let timer = null;
  let seq = 0;
  let shown = [];
  const draw = (list, total, status, q) => {
    shown = list.slice();
    const extra = typed(q);
    if (extra && !list.some((c) => norm(c.value) === norm(extra.value))) shown.push(extra);
    const hiddenCount = shown.filter((c) => has(c.value)).length;
    shown = shown.filter((c) => !has(c.value)); // already in this list: not offered again
    results.replaceChildren(...shown.map((c) => {
      const elsewhere = others().find((p) => p.has(c.value));
      const detail = elsewhere ? `in "${elsewhere.f.label}" – moves here` : (c.detail || "");
      return el("li", {}, el("button", {
        type: "button",
        onclick: () => add(c),
      }, el("span", { class: "name", text: c.label }),
         el("span", { class: "muted small", text: detail })));
    }));
    results.hidden = shown.length === 0;
    let msg = "";
    if (status === "missing") msg = "The list of names isn't there yet. It appears once the connector has started and connected.";
    else if (status) msg = `Can't search: ${status}`;
    else if (!shown.length && /^0\d{6,}$/.test(q.replace(/[\s()\/-]/g, ""))) msg = "Nothing found. To add a number, type it with the country code, like +43 664 1234567.";
    else if (!shown.length && hiddenCount) msg = "Already in this list.";
    else if (!shown.length && !f.choices) msg = "Can't add this: no spaces, commas, quotes, \\ $ or `" + (f.pattern ? ", and it must fit the field's format." : ".");
    else if (!shown.length) msg = "Nothing found.";
    else if (total > list.length) msg = `${total} found; showing ${list.length}. Type more of the name.`;
    note.textContent = msg;
    note.hidden = msg === "";
  };
  const find = async () => {
    const q = search.value.trim();
    const mine = ++seq;
    if (!q) { results.hidden = true; note.hidden = true; shown = []; return; }
    if (!f.choices) { draw([], 0, "", q); return; }
    try {
      const r = await api("GET", `/api/connectors/${encodeURIComponent(d.id)}/choices?group=${g.index}&key=${encodeURIComponent(f.key)}&q=${encodeURIComponent(q)}`);
      if (mine === seq) draw(r.results, r.total, r.status || "", q);
    } catch (e) {
      if (mine === seq) { note.textContent = e.message; note.hidden = false; }
    }
  };
  search.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(find, 150); });
  search.addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    e.preventDefault(); // never submit the form from here
    const first = shown.find((c) => !has(c.value));
    if (first) add(first);
  });
  drawRows();

  const tags = [];
  if (f.readonly) tags.push("read only");
  if (f.security) tags.push("asks for password");
  const label = el("span", { class: "label" }, f.label, tags.map((t) => el("span", { class: "tag", text: t })));
  const error = el("p", { class: "error", hidden: true });
  const wrap = el("div", { class: "field list-field" }, el("label", { for: id }, label), rows, search, results, note, hidden);
  if (f.help) wrap.append(el("p", { class: "help", text: f.help }));
  if (f.complex) wrap.append(el("p", { class: "help", text: "This value uses shell features; change it in Termux." }));
  if (f.choices_status === "missing") {
    wrap.append(el("p", { class: "help", text: "Names can't be shown yet: the list of names isn't there. It appears once the connector has started and connected." }));
  }
  wrap.append(error);
  return { wrap, input: hidden, error };
}

// ---- logs ----------------------------------------------------------------

function renderLogs(page, d) {
  if (!d.services.length) {
    page.append(el("p", { class: "muted", text: "This connector has no services, so there are no logs." }));
    return;
  }
  if (!d.services.some((s) => s.name === state.logService)) state.logService = d.services[0].name;

  const pre = el("pre", { class: "output log", tabindex: "0" });
  const buttons = el("div", { class: "segmented", role: "group", "aria-label": "Service" });
  const lines = el("select", { "aria-label": "Lines" }, [100, 200, 500, 1000].map((n) => el("option", { value: String(n), text: `${n} lines` })));
  lines.value = String(state.logLines);
  const pause = el("button", { type: "button", text: state.logPaused ? "Resume" : "Pause" });
  const stamp = el("span", { class: "muted small" });

  const drawButtons = () => {
    buttons.replaceChildren(...d.services.map((s) => el("button", {
      type: "button", text: s.label || s.name, "aria-pressed": String(s.name === state.logService),
      onclick: () => { state.logService = s.name; drawButtons(); pre.textContent = ""; load(true); },
    })));
  };

  async function load(force = false) {
    if (state.logPaused && !force) return;
    try {
      const res = await api("GET", `/api/connectors/${encodeURIComponent(d.id)}/logs?service=${encodeURIComponent(state.logService)}&lines=${state.logLines}`);
      const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 8 || pre.textContent === "";
      pre.textContent = res.lines.length ? res.lines.join("\n") : "(empty)";
      if (atEnd) pre.scrollTop = pre.scrollHeight;
      stamp.textContent = `updated ${new Date().toLocaleTimeString()}`;
    } catch (err) {
      stamp.textContent = err.message;
    }
  }

  lines.addEventListener("change", () => { state.logLines = Number(lines.value); load(true); });
  pause.addEventListener("click", () => {
    state.logPaused = !state.logPaused;
    pause.textContent = state.logPaused ? "Resume" : "Pause";
    if (!state.logPaused) load(true);
  });

  drawButtons();
  page.append(buttons, el("div", { class: "logbar" }, lines, pause, stamp), pre);
  load(true);
  every(3000, load);
}

// ---- security -------------------------------------------------------------

function renderSecurity(page, d) {
  const before = page.childElementCount;
  renderActions(page, d, "security", "Security and updates");
  if (page.childElementCount === before) {
    page.append(el("p", { class: "muted", text: "This connector has no security buttons." }));
  }
  page.append(el("div", { class: "section" },
    el("h2", { text: "Connector file" }),
    el("p", { class: "muted small", text: `Approved version ${d.hash.slice(0, 12)}. If the file changes, the connector stops until you review it again.` })));
}

// ---- start ----------------------------------------------------------------

async function start() {
  try {
    const s = await api("GET", "/api/session");
    state.csrf = s.csrf;
    layoutChanged();
    await loadConnectors();
    await route();
    setInterval(() => { if (!document.hidden) loadConnectors().catch(() => {}); }, 15000);
  } catch (err) {
    main.replaceChildren(el("p", { class: "error", text: err.message }));
  }
}

start();
