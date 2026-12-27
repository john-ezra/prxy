"use strict";

const $ = selector => document.querySelector(selector);
const clone = selector => $(selector).content.firstElementChild.cloneNode(true);
const count = value => value.toLocaleString();
const clock = date => date.toLocaleTimeString([], { hour12: false });
const localTime = date => date.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
const weekday = date => date.toLocaleDateString([], { weekday: "short" });
// Six days out or more, a weekday could be read as the same day this week.
function dayTime(date, day) {
  const time = date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  if (!day) return time;
  const near = Math.abs(date - Date.now()) < 6 * 864e5;
  return (near ? weekday(date) : date.toLocaleDateString([], { month: "short", day: "numeric" })) + " " + time;
}
const percent = value => count(Math.round(value)) + "%";
const WEEK = 7 * 864e5;
const providers = { claude: "Claude", codex: "Codex" };
const accountName = file => file.note || file.email || file.name;
const dialog = $("dialog");
const content = $("#content");
let managementKey = "";
let accounts = [];
let filter = "";
let update = 0;
const refreshingUsage = new Set();
const usageErrors = new Map();

function element(tag, text = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

async function request(path, method = "GET", body, etag) {
  const headers = { Authorization: "Bearer " + managementKey };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (etag) headers["If-Match"] = etag;
  const response = await fetch("/v8/management/" + path, {
    method, headers, body: JSON.stringify(body), cache: "no-store", redirect: "error", mode: "same-origin",
  });
  if (!response.ok) {
    if (path === "credentials/usage" && [409, 502].includes(response.status)) {
      const error = await response.json().catch(() => null);
      if (error?.error) throw new Error(error.error);
    }
    const messages = {
      401: "Check your management key and try again.",
      403: "Access denied. Check local access settings or wait if sign-in is temporarily blocked.",
      409: "The configuration changed. Reopen this panel to load the latest version.",
      412: "The configuration changed. Reopen this panel to load the latest version.",
    };
    throw Object.assign(new Error(messages[response.status] || "Request failed (HTTP " + response.status + ")."), { status: response.status });
  }
  return { data: await response.json(), etag: response.headers.get("ETag") };
}

function errorText(error) {
  return error instanceof TypeError ? "Couldn’t reach Prxy. Check your connection and try again." : error.message;
}

document.querySelectorAll(".host").forEach(node => node.textContent = location.host);
$("#connect").onsubmit = event => {
  event.preventDefault();
  managementKey = $("#secret").value.trim();
  if (managementKey) refresh();
  else $("#connect .error").textContent = "Enter a management key.";
};
$("#disconnect").onclick = () => location.reload();
$("#reload").onclick = refresh;

async function refresh() {
  const id = ++update;
  const connecting = $("#dashboard").hidden;
  $("#connect button").disabled = $("#reload").disabled = true;
  $("#connect .error").textContent = "";
  try {
    // Authenticate once before making other requests. Bad keys count toward a lockout.
    const { data } = await request("credentials");
    if (!Array.isArray(data.files)) throw new Error("Unexpected account data from Prxy.");
    const flight = await request("observability/requests/in-flight").catch(() => null);
    if (id !== update) return;
    accounts = data.files.map(file => ({ ...file, provider: (file.provider || file.type || "").toLowerCase() }))
      .filter(file => Object.hasOwn(providers, file.provider));
    redraw(() => {
      showPool();
      showActivity(flight?.data);
    });
    showAccounts();
    $("#updated").textContent = "Updated " + clock(new Date());
    $("#warning").textContent = "";
    $("header .host").classList.remove("offline");
    if (connecting) {
      $("#secret").value = "";
      $("#signin").hidden = true;
      $("#dashboard").hidden = false;
      if (new URLSearchParams(location.search).get("safe-mode") === "configure") editKeys();
    }
  } catch (error) {
    if (id !== update) return;
    if (connecting || [401, 403, 404].includes(error.status)) {
      managementKey = "";
      dialog.close();
      accounts = [];
      usageErrors.clear();
      $("#accounts").replaceChildren();
      $("#chart").replaceChildren();
      $("#pool").replaceChildren();
      $("#dashboard").hidden = true;
      $("#signin").hidden = false;
      $("#connect .error").textContent = error.status === 404
        ? "Management is disabled. Set management.secret-key in config.yaml and restart Prxy."
        : errorText(error);
      $("#secret").select();
    } else {
      $("header .host").classList.add("offline");
      $("#warning").textContent = "Showing the last update. " + errorText(error);
    }
  } finally {
    if (id === update) $("#connect button").disabled = $("#reload").disabled = false;
  }
}

setInterval(() => {
  if (!document.hidden && !dialog.open && !$("#dashboard").hidden && !$("#reload").disabled) refresh();
}, 30000);

// Use the same server-time buckets for the chart, totals and each account.
function showActivity(flight) {
  const buckets = new Map();
  let success = 0, failed = 0;
  for (const file of accounts) {
    file.attempts = file.failures = 0;
    for (const item of file.recent_requests || []) {
      if (!buckets.has(item.time)) buckets.set(item.time, { time: item.time, claude: 0, codex: 0 });
      const n = item.success + item.failed;
      buckets.get(item.time)[file.provider] += n;
      file.attempts += n;
      file.failures += item.failed;
      success += item.success;
      failed += item.failed;
    }
  }
  const history = [...buckets.values()];
  $("#total").textContent = count(success + failed);
  $("#period").textContent = history.length ? "Attempts since " + history[0].time.slice(0, 5) : "Recent attempts";
  $("#success").textContent = count(success);
  $("#failed").textContent = count(failed);
  $("#failed").classList.toggle("bad", failed > 0);
  $("#flight").textContent = flight ? count(flight.in_flight) : "Unknown";
  for (const provider of Object.keys(providers)) {
    $("#" + provider + "-count").textContent = count(history.reduce((sum, b) => sum + b[provider], 0));
  }
  const chart = $("#chart");
  chart.replaceChildren();
  const peak = Math.max(0, ...history.map(b => b.claude + b.codex));
  if (!peak) {
    chart.append(element("p", accounts.length ? "No recent attempts" : "Activity will appear after your first request.", "empty"));
    return;
  }
  const step = 10 ** Math.floor(Math.log10(peak / 2));
  const max = Math.max(2, 2 * Math.ceil(peak / (step * 2)) * step);
  for (const ratio of [0, .5, 1]) {
    const guide = element("div", "", "guide");
    guide.style.bottom = ratio * 100 + "%";
    guide.append(element("span", count(max * ratio)));
    chart.append(guide);
  }
  history.forEach((b, i) => {
    const last = i === history.length - 1;
    const bar = element("div", "", "bucket");
    bar.tabIndex = last ? 0 : -1;
    bar.dataset.mark = b.time;
    bar.setAttribute("role", "img");
    const range = b.time.replace("-", "–");
    const tip = element("span", range, "tip");
    for (const [provider, name] of Object.entries(providers)) {
      tip.append(element("br"), name + "  " + count(b[provider]));
      if (!b[provider]) continue;
      const segment = element("i", "", provider);
      segment.style.height = b[provider] / max * 100 + "%";
      bar.append(segment);
    }
    bar.append(tip);
    bar.setAttribute("aria-label", range + ", Claude " + b.claude + ", Codex " + b.codex);
    if (last || i % 5 === 0) {
      bar.append(element("time", last ? "Now" : range.slice(0, 5), last || i === 0 || i === 10 ? "edge" : ""));
    }
    chart.append(bar);
  });
}

// Each chart is one tab stop. Arrow keys move between its marks.
function focusMark(mark) {
  const current = mark.parentElement.querySelector("[tabindex='0']");
  if (current) current.tabIndex = -1;
  mark.tabIndex = 0;
  mark.focus({ preventScroll: true });
}

function arrows(event) {
  const marks = [...event.currentTarget.querySelectorAll("[data-mark]")];
  const next = marks[marks.indexOf(event.target) + ({ ArrowRight: 1, ArrowLeft: -1 }[event.key] || NaN)];
  if (next) {
    event.preventDefault();
    focusMark(next);
  }
}

$("#chart").onkeydown = arrows;

// Drawing replaces every mark. Return the keyboard to the one it was reading.
function redraw(draw) {
  const mark = document.activeElement.closest("[data-mark]");
  const chart = mark?.parentElement.id;
  draw();
  if (!mark) return;
  const marks = [...document.querySelectorAll("#" + chart + " [data-mark]")];
  const next = marks.find(node => node.dataset.mark === mark.dataset.mark) || marks.at(-1);
  if (next) focusMark(next);
}

function resetTime(raw) {
  if (!raw) return NaN;
  const n = Number(raw);
  return Number.isFinite(n) ? (n > 1e12 ? n : n * 1000) : Date.parse(raw);
}

function quotaWindow(file, weekly) {
  const signals = file.quota?.signals || {};
  let used, reset;
  if (file.provider === "claude") {
    const base = "Anthropic-Ratelimit-Unified-";
    const prefix = base + (weekly ? "7d-" : "5h-");
    const claim = weekly ? "seven_day" : "five_hour";
    const representative = signals[base + "Representative-Claim"] === claim;
    used = Number(signals[prefix + "Utilization"]) * 100;
    reset = resetTime(signals[prefix + "Reset"] || (representative && signals[base + "Reset"]));
  } else {
    const minutes = weekly ? 10080 : 300;
    for (const prefix of ["X-Codex-Primary-", "X-Codex-Secondary-"]) {
      if (Number(signals[prefix + "Window-Minutes"]) !== minutes) continue;
      used = Number(signals[prefix + "Used-Percent"]);
      reset = resetTime(signals[prefix + "Reset-At"]);
      const seconds = Number(signals[prefix + "Reset-After-Seconds"]);
      if (!reset && seconds > 0 && seconds <= minutes * 60) {
        reset = (Math.floor(Date.parse(file.quota.observed_at) / 1000) + seconds) * 1000;
      }
      break;
    }
  }
  // A window that has ended holds no usage until a request starts the next one.
  if (reset <= Date.now()) return { used: 0, reset, elapsed: true };
  return { used, reset };
}

function showQuota(node, file, weekly) {
  const { used, reset, elapsed } = quotaWindow(file, weekly);
  if (Number.isFinite(used) && used >= 0) {
    const track = element("span", "", "meter");
    if (used >= 90) track.classList.add(used >= 100 ? "full" : "high");
    const fill = element("i");
    fill.style.width = Math.min(100, used) + "%";
    track.append(fill);
    node.append(track, element("span", count(Math.round(used * 10) / 10) + "%"));
  }
  if (reset) {
    const date = new Date(reset);
    node.append(element("small", (elapsed ? "Reset " : "Resets ") + dayTime(date, weekly)));
    node.title = elapsed ? "No reading since this window reset on " + localTime(date) + "." : localTime(date);
  } else {
    node.append(element("small", node.querySelector(".meter") ? "Reset unknown" : "No reading"));
  }
}

function status(file) {
  if (file.disabled || file.status === "disabled") return ["Disabled", ""];
  if (file.requires_sign_in) return ["Sign in", "bad"];
  if (file.quota_blocked) return ["Quota limit", "busy"];
  if (file.unavailable) return ["Unavailable", "busy"];
  switch (file.status) {
    case "active": return ["Active", "good"];
    case "error": return ["Error", "bad"];
    case "refreshing": return ["Refreshing", "busy"];
    case "pending": return ["Pending", "busy"];
    default: return ["Unknown", ""];
  }
}

function pooled(file) {
  return file.account_type === "oauth" && !file.disabled && file.status !== "disabled";
}

function canRefreshUsage(file) {
  return file.auth_index && pooled(file) && !file.requires_sign_in;
}

// Each weekly window holds 100%. The pool is what the windows have left.
function showPool() {
  const now = Date.now();
  const pool = $("#pool");
  pool.replaceChildren();
  for (const [provider, name] of Object.entries(providers)) {
    const members = accounts.filter(file => file.provider === provider && pooled(file));
    if (!members.length) continue;
    const windows = members.map(file => ({ file, ...quotaWindow(file, true) })).filter(w => w.used >= 0)
      .map(w => ({ ...w, used: Math.min(100, w.used) }));
    const resets = windows.filter(w => w.reset > now).sort((a, b) => a.reset - b.reset);
    const panel = clone("#pool-panel");
    panel.classList.add(provider);
    panel.querySelector("use").setAttribute("href", "#" + provider);
    panel.querySelector("strong").textContent = name;
    panel.querySelector(".identity small").textContent = windows.length < members.length
      ? windows.length + " of " + members.length + " accounts reporting"
      : members.length === 1 ? "1 account" : members.length + " accounts";
    // One limited model marks an account quota_blocked. It is unavailable only when none can run.
    panel.querySelector(".available").textContent =
      members.filter(file => file.status === "active" && !file.unavailable && !file.requires_sign_in).length + " of " + members.length;
    const next = panel.querySelector(".next");
    if (resets[0]) next.append(dayTime(new Date(resets[0].reset), true), element("small", "Returns " + percent(resets[0].used)));
    else next.textContent = "Unknown";
    pool.append(panel);
    const plot = panel.querySelector(".plot");
    if (!windows.length) {
      panel.querySelector(".figure").remove();
      plot.replaceWith(element("p", "No usage readings yet. They arrive with the next request, or use Refresh all.", "empty"));
      continue;
    }
    const capacity = windows.length * 100;
    const left = windows.reduce((sum, w) => sum + 100 - w.used, 0);
    panel.querySelector(".hero").textContent = percent(left);
    panel.querySelector(".unit").textContent = "left of " + percent(capacity);
    plot.id = provider + "-pool";
    plot.setAttribute("aria-label", name + " weekly quota left over the next seven days if nothing more is used. Use left and right arrows to inspect resets.");
    plot.onkeydown = arrows;
    showRefill(plot, left, capacity, resets, now);
  }
  $("#pool-note").hidden = !pool.querySelector(".plot");
  if (!pool.childElementCount) pool.append(element("p", "Quota appears here after you add a Claude or Codex account.", "empty"));
}

// A reset returns what its window used. The line assumes nothing more is spent.
function showRefill(plot, level, capacity, resets, now) {
  // Leave room beside the plot for its widest scale label.
  plot.style.marginLeft = percent(capacity).length + 2.5 + "ch";
  for (const ratio of [0, .5, 1]) {
    const guide = element("div", "", "guide");
    guide.style.bottom = ratio * 100 + "%";
    guide.append(element("span", percent(capacity * ratio)));
    plot.prepend(guide);
  }
  const x = time => Math.min(100, (time - now) / WEEK * 100);
  let line = "M0," + (100 - level / capacity * 100);
  let merged = 0;
  resets.forEach((w, i) => {
    const at = x(w.reset);
    level += w.used;
    const height = level / capacity * 100;
    line += "H" + at + "V" + (100 - height);
    const who = accountName(w.file);
    const when = dayTime(new Date(w.reset), true);
    const unused = w.used < 99.5 ? percent(100 - w.used) + " still unused" : "";
    const mark = element("div", "", "reset");
    mark.style.left = at + "%";
    mark.style.bottom = height + "%";
    mark.tabIndex = i ? -1 : 0;
    mark.dataset.mark = w.file.auth_index || w.file.name;
    mark.setAttribute("role", "img");
    mark.setAttribute("aria-label", who + " resets " + when + ", " + percent(w.used) + " returns" + (unused && ", " + unused));
    // Name the gain where the level it reaches runs long enough to carry it.
    // Resets too close to tell apart draw one rise, so they share one figure.
    const room = (resets[i + 1] ? x(resets[i + 1].reset) : 100) - at;
    const gain = merged + w.used;
    merged = room < 1.5 ? gain : 0;
    if (gain >= .5 && room >= 14) mark.append(element("span", "+" + percent(gain), "gain"));
    // The callout slides along the plot with its mark, so it cannot leave the plot.
    const callout = element("div", "", "callout");
    callout.setAttribute("aria-hidden", "true");
    callout.style.setProperty("--at", at);
    callout.style[height > 50 ? "top" : "bottom"] = "calc(" + (height > 50 ? 100 - height : height) + "% + 1rem)";
    const tip = element("span", who, "tip");
    tip.append(element("br"), "Resets " + when, element("br"), percent(w.used) + " returns" + (unused && " · " + unused));
    callout.append(tip);
    plot.append(mark, callout);
  });
  plot.querySelector(".line").setAttribute("d", line + "H100");
  plot.querySelector(".area").setAttribute("d", line + "H100V100H0Z");
  plot.append(element("time", "Now", "now"));
  const midnight = new Date(now);
  midnight.setHours(24, 0, 0, 0);
  for (let from = 0; from < 100; midnight.setDate(midnight.getDate() + 1)) {
    const to = x(midnight);
    if (to < 100) plot.appendChild(element("i")).style.left = to + "%";
    // Leave out a day too short for its name, or one that would crowd "Now".
    if (to - from >= 7 && from + to >= 32) {
      plot.appendChild(element("time", weekday(new Date(midnight - 1)))).style.left = (from + to) / 2 + "%";
    }
    from = to;
  }
}

// Only an explicit action contacts providers. The activity timer reads local state.
async function refreshUsage(files) {
  for (const file of files) {
    refreshingUsage.add(file.auth_index);
    usageErrors.delete(file.auth_index);
  }
  showAccounts();
  await Promise.all(files.map(async file => {
    const id = file.auth_index;
    try {
      const { data } = await request("credentials/usage", "POST", { auth_index: id });
      const current = accounts.find(item => item.auth_index === id);
      if (current) current.quota = data.quota;
    } catch (error) {
      usageErrors.set(id, errorText(error));
    } finally {
      refreshingUsage.delete(id);
      redraw(showPool);
      showAccounts();
    }
  }));
}

function showAccounts() {
  const list = $("#accounts");
  const focused = document.activeElement;
  const account = focused.closest(".account-row")?.dataset.id;
  const visible = accounts.filter(file => !filter || filter === file.provider);
  const targets = visible.filter(canRefreshUsage);
  const batch = $("#refresh-all");
  batch.disabled = !targets.length || targets.some(file => refreshingUsage.has(file.auth_index));
  batch.querySelector("span").textContent = filter ? "Refresh " + providers[filter] : "Refresh all";
  batch.onclick = () => refreshUsage(targets);
  list.replaceChildren();
  for (const file of visible) {
    const row = clone("#row");
    row.dataset.id = file.auth_index || file.name;
    const provider = row.querySelector(".provider");
    provider.classList.add(file.provider);
    provider.querySelector("use").setAttribute("href", "#" + file.provider);
    row.querySelector("strong").textContent = accountName(file);
    const tier = (file.id_token?.plan_type || file.organization_type || "").replace(/^claude_/, "").replaceAll("_", " ");
    const plan = file.account_type === "api_key" ? "API key" : tier.charAt(0).toUpperCase() + tier.slice(1);
    row.querySelector("small").textContent = providers[file.provider] + (plan ? " · " + plan : "");
    const [label, color] = status(file);
    const state = row.querySelector(".status");
    state.className = "status " + color;
    state.textContent = label;
    row.querySelectorAll(".quota").forEach((node, i) => showQuota(node, file, i === 1));
    const attempts = row.querySelector(".attempts");
    attempts.append(count(file.attempts));
    if (file.failures) attempts.append(element("small", count(file.failures) + " failed", "bad"));
    const details = row.querySelector(".account");
    details.onclick = () => accountDetails(file, row);
    const button = row.querySelector(".refresh-usage");
    button.hidden = !canRefreshUsage(file);
    button.disabled = refreshingUsage.has(file.auth_index);
    button.title = button.disabled ? "Refreshing usage…" : "Refresh usage";
    button.setAttribute("aria-label", button.title + " for " + accountName(file));
    button.onclick = () => refreshUsage([file]);
    const error = usageErrors.get(file.auth_index);
    if (error && !button.hidden) {
      const message = element("small", "Usage refresh failed. " + error, "bad");
      message.setAttribute("role", "alert");
      row.append(message);
    }
    list.append(row);
    if (row.dataset.id === account) {
      const target = focused.matches(".refresh-usage") && !button.hidden && !button.disabled ? button : details;
      target.focus({ preventScroll: true });
    }
  }
  $("#account-note").hidden = !list.childElementCount;
  if (!list.childElementCount) {
    const message = filter ? "No " + providers[filter] + " accounts." : "Add a Claude or Codex account to get started.";
    list.append(element("p", message, "empty"));
  }
}

$("#filter").onclick = event => {
  const selected = event.target.closest("button");
  if (!selected) return;
  filter = selected.dataset.provider;
  for (const button of $("#filter").children) button.setAttribute("aria-pressed", button === selected);
  showAccounts();
};

function openPanel(title) {
  $("#dialog-title").textContent = title;
  $("dialog .error").textContent = "";
  content.replaceChildren();
  if (!dialog.open) dialog.showModal();
}

$("#dismiss").onclick = () => dialog.close();
dialog.addEventListener("close", () => content.replaceChildren());

async function perform(control, action) {
  $("dialog .error").textContent = "";
  control.disabled = true;
  try {
    await action();
  } catch (error) {
    if (control.isConnected) $("dialog .error").textContent = errorText(error);
  } finally {
    control.disabled = false;
  }
}

function accountDetails(file, row) {
  openPanel("Account details");
  content.append(row.querySelector(".identity").cloneNode(true));
  const editable = !file.runtime_only && file.account_type !== "api_key" && file.name;
  if (editable) {
    const form = clone("#name-form");
    const input = form.querySelector("input");
    input.value = file.note || "";
    input.placeholder = file.email || file.name;
    form.onsubmit = event => {
      event.preventDefault();
      perform(form.querySelector("button"), async () => {
        await request("credentials/fields", "PATCH", { name: file.name, note: input.value.trim() });
        if (form.isConnected) dialog.close();
        refresh();
      });
    };
    content.append(form);
  }
  const facts = element("dl");
  function fact(label, value) {
    const pair = element("div");
    pair.append(element("dt", label), element("dd", value));
    facts.append(pair);
  }
  fact("Status", status(file)[0]);
  if (file.note && file.email) fact("Email", file.email);
  if (file.name !== file.email) fact("Credential", file.name);
  if (file.next_retry_after) fact("Next retry", localTime(new Date(file.next_retry_after)));
  if (file.quota?.observed_at) fact("Usage observed", localTime(new Date(file.quota.observed_at)));
  fact("Priority", file.priority ?? 0);
  fact("Weight", file.weight ?? 1);
  content.append(facts);

  const models = element("details");
  models.append(element("summary", "Available models"));
  models.ontoggle = async () => {
    if (!models.open || models.childElementCount > 1) return;
    const text = element("p", "Loading…");
    models.append(text);
    try {
      const { data } = await request("credentials/models?" + new URLSearchParams({ name: file.name }));
      text.textContent = data.models.map(item => item.id).join(" · ") || "No models available.";
    } catch (error) {
      text.textContent = errorText(error);
    }
  };
  content.append(models);
  if (!editable) return;

  const actions = element("div", "", "actions");
  const disabled = file.disabled || file.status === "disabled";
  const toggle = element("button", disabled ? "Enable account" : "Disable account");
  toggle.onclick = () => perform(toggle, async () => {
    await request("credentials/status", "PATCH", { name: file.name, auth_index: file.auth_index, disabled: !disabled });
    if (toggle.isConnected) dialog.close();
    refresh();
  });
  actions.append(toggle);
  if (!disabled) {
    const reconnect = element("button", "Sign in again", "primary");
    reconnect.onclick = () => authorize(file.provider, file);
    actions.append(reconnect);
  }
  content.append(actions);
}

$("#add").onclick = () => {
  openPanel("Add account");
  content.append($("#providers").content.cloneNode(true));
  for (const button of content.querySelectorAll("button")) {
    button.onclick = () => authorize(button.dataset.provider);
  }
};

async function authorize(provider, file) {
  openPanel("Connect " + providers[provider]);
  const message = element("p", "Preparing sign-in…");
  content.append(message);
  let state, timer;
  const cancel = () => {
    clearTimeout(timer);
    if (state) request("oauth/session?state=" + encodeURIComponent(state), "DELETE").catch(() => {});
  };
  dialog.addEventListener("close", cancel, { once: true });
  try {
    const { data } = await request("oauth/auth-url", "POST", {
      provider, is_webui: true, name: file?.name, auth_index: file?.auth_index,
    });
    state = data.state;
    if (!message.isConnected) return cancel();
    const url = new URL(data.url);
    if (!state || url.protocol !== "https:") throw new Error("Invalid sign-in response.");
    message.textContent = file ? "Sign in again with " + (file.email || file.name) + "." : "Complete sign-in in a new tab, then return here.";
    const link = element("a", "Continue to " + providers[provider] + " ↗", "primary");
    link.href = url.href;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    const progress = element("p", "Waiting for sign-in…", "note");
    const manual = clone("#manual");
    const callback = manual.querySelector("input");
    manual.querySelector("form").onsubmit = event => {
      event.preventDefault();
      perform(manual.querySelector("button"), async () => {
        const redirect = callback.value.trim();
        if (URL.parse(redirect)?.searchParams.get("state") !== state) {
          throw new Error("Use the callback URL for this sign-in.");
        }
        await request("oauth/callback", "POST", { provider, redirect_url: redirect });
        manual.remove();
        progress.textContent = "Callback received. Waiting for Prxy…";
      });
    };
    content.append(link, progress, manual);
    link.focus();

    async function poll() {
      try {
        const { data } = await request("oauth/status?state=" + encodeURIComponent(state));
        if (!progress.isConnected) return;
        if (data.status === "wait") {
          timer = setTimeout(poll, 2000);
          return;
        }
        state = null;
        if (data.status !== "ok") throw new Error("Sign-in failed or expired. Close this panel and try again.");
        if (data.saved && data.adopted === false) {
          link.remove();
          manual.remove();
          progress.textContent = "Prxy saved the account but hasn’t loaded it yet. Refresh the dashboard to check its status.";
        } else {
          dialog.close();
        }
        $("#filter button").click();
        refresh();
      } catch (error) {
        link.remove();
        manual.remove();
        progress.textContent = errorText(error);
      }
    }
    timer = setTimeout(poll, 2000);
  } catch (error) {
    message.textContent = errorText(error);
  }
}

// Use the file revision from the read to keep a save from overwriting concurrent edits.
async function editConfig(title, path, template, setup) {
  openPanel(title);
  const loading = element("p", "Loading…");
  content.append(loading);
  try {
    // An omitted section returns 404 without an ETag. Read a guaranteed field first.
    const { etag } = await request("config/server/server-id");
    if (!etag) throw new Error("Couldn’t check the configuration version.");
    const section = await request("config/" + path).catch(error => {
      if (error.status !== 404) throw error;
      return {};
    });
    if (!loading.isConnected) return;
    const form = clone(template);
    const save = setup(form, section.data);
    form.onsubmit = event => {
      event.preventDefault();
      perform(form.querySelector(".primary"), async () => {
        const changes = save();
        if (changes) await request("config/" + path, "PATCH", changes, section.etag || etag);
        if (form.isConnected) dialog.close();
        if (path === "access/api-keys") {
          $("#setup").hidden = true;
          history.replaceState(null, "", location.pathname);
        }
        refresh();
      });
    };
    loading.replaceWith(form);
  } catch (error) {
    loading.textContent = errorText(error);
  }
}

$("#routing").onclick = () => editConfig("Routing", "routing", "#routing-form", (form, config = {}) => {
  const fields = form.elements;
  const raw = (config.strategy || "round-robin").toLowerCase().trim();
  const aliases = {
    rr: "round-robin", roundrobin: "round-robin", wrr: "weighted-round-robin",
    weightedroundrobin: "weighted-round-robin", ff: "fill-first", fillfirst: "fill-first",
  };
  const strategy = aliases[raw] || raw;
  const affinity = Boolean(config["session-affinity"]);
  fields.strategy.value = strategy;
  fields.affinity.checked = affinity;
  return () => {
    const patch = {};
    if (!fields.strategy.value) throw new Error("Choose a routing strategy.");
    if (fields.strategy.value !== strategy) patch.strategy = fields.strategy.value;
    if (fields.affinity.checked !== affinity) patch["session-affinity"] = fields.affinity.checked;
    return Object.keys(patch).length ? patch : null;
  };
});

function editKeys() {
  editConfig("Client keys", "access/api-keys", "#key-form", (form, keys = []) => {
    const list = form.querySelector(".keys");
    const example = key => ["your-api-key-1", "your-api-key-2", "your-api-key-3"].includes(key.trim());
    function add(key, index) {
      const row = element("div", "", "bar");
      const input = element("input");
      input.type = "password";
      input.autocomplete = "new-password";
      const label = key ? "Key " + (index + 1) : "New client key";
      input.placeholder = key ? label + "  ·  ••••" + (key.length > 12 ? key.slice(-4) : "") : label;
      input.setAttribute("aria-label", label);
      input.required = !key;
      if (key) input.dataset.index = index;
      const remove = element("button", "Remove");
      remove.type = "button";
      remove.onclick = () => {
        if (!key) return row.remove();
        input.disabled = !input.disabled;
        remove.textContent = input.disabled ? "Undo" : "Remove";
      };
      row.append(input, remove);
      list.append(row);
      return input;
    }
    if (!Array.isArray(keys) || keys.some(key => typeof key !== "string")) {
      throw new Error("Check access.api-keys in config.yaml before editing.");
    }
    if (keys.some(example)) {
      $("#setup").hidden = false;
      list.before(element("p", "Saving removes all example keys. Keep at least one private key.", "note"));
    }
    keys.forEach((key, index) => {
      if (key.trim() && !example(key)) add(key, index);
    });
    if (!list.childElementCount) add("");
    form.querySelector(".add-key").onclick = () => add("").focus();
    return () => {
      const values = Array.from(list.querySelectorAll("input:enabled"), input =>
        input.value ? input.value.trim() : keys[input.dataset.index]);
      if (!values.length || values.some(key => !key || example(key))) throw new Error("Enter at least one private key and remove any blank or example entries.");
      if (new Set(values).size !== values.length) throw new Error("Each client key must be unique.");
      return values.length === keys.length && values.every((value, i) => value === keys[i]) ? null : values;
    };
  });
}

$("#keys").onclick = $("#setup button").onclick = editKeys;
