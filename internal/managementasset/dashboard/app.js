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
// Fractional shares can add up to just below a half point, such as 63.49999999999999.
const percent = (value, digits = 0) => (value + 1e-9).toLocaleString([], { maximumFractionDigits: digits }) + "%";
const compact = new Intl.NumberFormat([], { notation: "compact", maximumFractionDigits: 1 });
const money = (value, digits = value < 100 ? 2 : 0) =>
  value.toLocaleString([], { style: "currency", currency: "USD", minimumFractionDigits: digits, maximumFractionDigits: digits });
const HOUR = 36e5, DAY = 24 * HOUR, WEEK = 7 * DAY;
const providers = { claude: "Claude", codex: "Codex" };
// Usage also counts Antigravity where Prxy reads Lithium, which counted it. Prxy holds no account of it.
const counted = () => spending.lithium ? { ...providers, antigravity: "Antigravity" } : providers;
const accountName = file => file.note || file.email || file.name;
const dialog = $("dialog");
const content = $("#content");
let managementKey = "";
let accounts = [];
let readings = {};
const antigravityPath = "observability/usage/antigravity";
let antigravity = { enabled: false };
let checkingAntigravity = false;
let chartGroup = "gemini";
let spending = { recording: true, usage: [] };
let period = "week";
let perAccount = new Map();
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
    const since = Math.floor(spans(Date.now())[0] / HOUR) * 3600;
    const previous = antigravity;
    const [flight, history, tokens, limits] = await Promise.all(["observability/requests/in-flight", "credentials/usage/history",
      "observability/usage/tokens?since=" + since, antigravityPath].map(path => request(path).catch(() => null)));
    if (id !== update) return;
    accounts = data.files.map(file => ({ ...file, provider: (file.provider || file.type || "").toLowerCase() }))
      .filter(file => Object.hasOwn(providers, file.provider));
    if (history) readings = history.data;
    if (tokens) spending = tokens.data;
    // A manual check can finish while this local read is in flight.
    if (limits && previous === antigravity) antigravity = limits.data;
    // The pool chart fits its labels to its width, so it has to be on screen when drawn.
    if (connecting) {
      $("#secret").value = "";
      $("#signin").hidden = true;
      $("#dashboard").hidden = false;
    }
    redraw(() => {
      // Activity counts each account's attempts, which its row in the pool shows.
      showActivity(flight?.data);
      showPool();
      showUsage();
    });
    $("#updated").textContent = "Updated " + clock(new Date());
    $("#warning").textContent = "";
    $("header .host").classList.remove("offline");
    if (connecting && new URLSearchParams(location.search).get("safe-mode") === "configure") editKeys();
  } catch (error) {
    if (id !== update) return;
    if (connecting || [401, 403, 404].includes(error.status)) {
      managementKey = "";
      dialog.close();
      accounts = [];
      readings = {};
      antigravity = { enabled: false };
      spending = { recording: true, usage: [] };
      usageErrors.clear();
      $("#chart").replaceChildren();
      for (const name of Object.keys(measures)) $("#" + name + "-chart").replaceChildren();
      showModels([], 0);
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
  $("#period").textContent = history.length ? "attempts since " + history[0].time.slice(0, 5) : "recent attempts";
  $("#success").textContent = count(success);
  $("#failed").textContent = count(failed);
  $("#failed").classList.toggle("bad", failed > 0);
  $("#flight").textContent = flight ? count(flight.in_flight) : "Unknown";
  for (const provider of Object.keys(providers)) {
    $("#" + provider + "-count").textContent = count(history.reduce((sum, b) => sum + b[provider], 0));
  }
  showBars($("#chart"), history.map((b, i) => {
    const last = i === history.length - 1;
    const range = b.time.replace("-", "–");
    return {
      ...b, mark: b.time, title: range,
      tick: last ? "Now" : i % 5 === 0 ? range.slice(0, 5) : "", edge: last || i === 0 || i === 10,
    };
  }), { least: 2, format: count, empty: accounts.length ? "No recent attempts" : "Activity will appear after your first request." });
}

// One bar for each bucket, stacked by provider. A bucket is { mark, title, tick, edge } with a value for each of the series.
// The axis may round its labels to suit its top value, where a bar states its own in full.
function showBars(chart, buckets, { series = providers, least, format, axis = format, empty }) {
  chart.replaceChildren();
  const peak = Math.max(0, ...buckets.map(b => Object.keys(series).reduce((sum, provider) => sum + b[provider], 0)));
  if (!peak) {
    chart.append(element("p", empty, "empty"));
    return;
  }
  const step = 10 ** Math.floor(Math.log10(peak / 2));
  const max = Math.max(least, 2 * Math.ceil(peak / (step * 2)) * step);
  for (const ratio of [0, .5, 1]) {
    const guide = element("div", "", "guide");
    guide.style.bottom = ratio * 100 + "%";
    guide.append(element("span", axis(max * ratio, max)));
    chart.append(guide);
  }
  buckets.forEach((b, i) => {
    const bar = element("div", "", "bucket");
    bar.tabIndex = i === buckets.length - 1 ? 0 : -1;
    bar.dataset.mark = b.mark;
    bar.setAttribute("role", "img");
    const tip = element("span", b.title, "tip");
    tip.style.setProperty("--at", i / (buckets.length - 1) * 100 + "%");
    let label = b.title;
    for (const [provider, name] of Object.entries(series)) {
      tip.append(element("br"), name + "  " + format(b[provider]));
      label += ", " + name + " " + format(b[provider]);
      if (!b[provider]) continue;
      const segment = element("i", "", provider);
      segment.style.height = b[provider] / max * 100 + "%";
      bar.append(segment);
    }
    bar.append(tip);
    bar.setAttribute("aria-label", label);
    if (b.tick) bar.append(element("time", b.tick, b.edge ? "edge" : ""));
    chart.append(bar);
  });
}

const periods = { day: "24 hours", week: "7 days", month: "30 days" };

// When each bar of the chosen period begins, oldest first: its hours, or its days in local time.
function spans(now) {
  const days = { week: 7, month: 30 }[period];
  const last = new Date(now);
  if (days) last.setHours(0, 0, 0, 0);
  else last.setMinutes(0, 0, 0);
  const length = days || 24;
  return Array.from({ length }, (_, i) => {
    const at = new Date(last);
    if (days) at.setDate(at.getDate() - (length - 1 - i));
    else at.setHours(at.getHours() - (length - 1 - i));
    return at.getTime();
  });
}

// The kinds of token Usage tells apart, for an entry's tokens or what each kind of them cost.
// A cache write is input the provider read in full, so it counts as input here.
const kinds = (of = {}) => ({
  input: (of.input || 0) + (of.cache_write || 0) + (of.cache_write_long || 0), cached: of.cache_read || 0, output: of.output || 0,
});

// Every token a sum counted, whatever its kind.
const processed = sum => sum.tokens.input + sum.tokens.cached + sum.tokens.output;
const tokenUnit = value => value === 1 ? "token" : "tokens";

// Usage has a card for each way to measure the chosen period: what its tokens
// would cost at the providers' API prices, and how many they were.
const measures = {
  cost: {
    unit: "at API prices", least: .02, of: sum => sum.cost, parts: sum => sum.costs,
    format: money, axis: (value, max) => money(value, max < 2 ? 2 : 0), exact: () => "",
  },
  tokens: {
    unit: "processed", least: 2, of: processed, parts: sum => sum.tokens,
    format: compact.format, exact: value => count(value) + " " + tokenUnit(value),
  },
};

function showUsage() {
  const hourly = period === "day";
  const starts = spans(Date.now());
  const sum = () => ({ tokens: kinds(), costs: kinds(), cost: 0, priced: true });
  const series = counted();
  const buckets = starts.map(at => ({ at, ...Object.fromEntries(Object.keys(series).map(provider => [provider, sum()])) }));
  const total = sum(), models = new Map();
  perAccount = new Map();
  for (const entry of spending.usage || []) {
    const bucket = buckets[starts.findLastIndex(at => at <= entry.at * 1000)];
    if (!bucket || !Object.hasOwn(series, entry.provider)) continue;
    // Antigravity serves Claude's models too, and its use of one is a row of its own.
    const model = entry.provider + " " + entry.model;
    if (!models.has(model)) models.set(model, { ...sum(), mark: model, model: entry.model, provider: entry.provider });
    const rows = [total, models.get(model), bucket[entry.provider]];
    if (Object.hasOwn(providers, entry.provider)) {
      if (!perAccount.has(entry.auth_index)) perAccount.set(entry.auth_index, sum());
      rows.push(perAccount.get(entry.auth_index));
    }
    const tokens = kinds(entry), costs = kinds(entry.cost_by_kind);
    for (const row of rows) {
      for (const kind in tokens) {
        row.tokens[kind] += tokens[kind];
        row.costs[kind] += costs[kind];
      }
      row.cost += entry.cost || 0;
      row.priced &&= entry.cost !== undefined;
    }
  }
  $("#counting").hidden = spending.recording;
  $("#lithium-warning").textContent = spending.lithium?.warning || "";
  const day = { month: "short", day: "numeric" };
  // The two charts share their bars' times, so a day reads straight across the cards.
  const bars = buckets.map((b, i) => {
    const date = new Date(b.at), last = i === buckets.length - 1;
    const tick = hourly ? dayTime(date) : period === "week" ? weekday(date) : date.toLocaleDateString([], day);
    return {
      mark: b.at,
      title: hourly ? dayTime(date, true) : date.toLocaleDateString([], { weekday: "short", ...day }),
      tick: last ? (hourly ? "Now" : "Today") : period === "week" || i % 6 === (buckets.length - 1) % 6 ? tick : "",
      edge: last || i === 0,
    };
  });
  const empty = models.size ? "Prxy has no price for the tokens counted in the last " + periods[period] + "."
    : spending.recording ? "Token counts will appear after your next request." : "No tokens counted in the last " + periods[period] + ".";
  for (const [name, { unit, least, of, parts, format, axis, exact }] of Object.entries(measures)) {
    const card = $("#" + name);
    card.querySelector(".hero").textContent = format(of(total));
    card.querySelector(".hero").title = exact(of(total));
    for (const [kind, value] of Object.entries(parts(total))) {
      const part = card.querySelector("[data-kind=" + kind + "]");
      part.textContent = format(value);
      part.title = exact(value);
    }
    card.querySelector(".unit").textContent = unit + " · last " + periods[period];
    card.querySelector(".legend .antigravity").hidden = !spending.lithium;
    for (const provider of Object.keys(series)) {
      card.querySelector(".legend ." + provider + " b").textContent = format(buckets.reduce((n, b) => n + of(b[provider]), 0));
    }
    card.querySelector(".aside").textContent = (hourly ? "By hour" : "By day") + " · local time";
    showBars(card.querySelector(".bars"),
      bars.map((bar, i) => ({ ...bar, ...Object.fromEntries(Object.keys(series).map(provider => [provider, of(buckets[i][provider])])) })),
      { series, least, format, axis, empty });
  }
  showModels([...models.values()], processed(total), series);
  $("#unpriced").textContent = total.priced ? "" : "The estimate leaves out the tokens Prxy has no price for.";
}

// The pie follows the table's cost order clockwise from twelve o'clock.
function showModels(rows, total, series) {
  const pie = $("#model-pie"), tip = $(".breakdown .tip");
  const slices = [];
  pie.replaceChildren();
  tip.hidden = true;
  tip.replaceChildren();
  $(".models").hidden = !rows.length;
  rows.sort((a, b) => b.cost - a.cost || processed(b) - processed(a));
  let start = 0;
  $("#models tbody").replaceChildren(...rows.map((row, i) => {
    const line = clone("#model-row");
    line.querySelector("use").setAttribute("href", "#" + row.provider);
    line.querySelector("b").textContent = row.model;
    // Prxy carried none of Antigravity's requests, so its rows say who counted them.
    if (row.provider === "antigravity") line.querySelector("b").append(" ", element("small", "via Lithium"));
    const tokens = processed(row);
    const [share, ...cells] = line.querySelectorAll("td");
    [tokens, ...Object.values(row.tokens)].forEach((value, i) => {
      cells[i].textContent = compact.format(value);
      cells[i].title = measures.tokens.exact(value);
    });
    cells[0].append(element("small", tokenUnit(tokens), "mobile"));
    const cost = line.lastElementChild;
    cost.textContent = price(row);
    cost.classList.toggle("unpriced", !row.priced && !row.cost);
    const fraction = total ? tokens / total : 0;
    share.textContent = tokenShare(fraction);
    if (!tokens) return line;
    const slice = pieSlice(pie, start / total, fraction);
    start += tokens;
    const shade = 100 - 72 * i / Math.max(1, rows.length - 1) + "%";
    share.style.setProperty("--shade", shade);
    slice.style.setProperty("--shade", shade);
    slice.dataset.mark = row.mark;
    slice.tabIndex = pie.childElementCount ? -1 : 0;
    slice.setAttribute("role", "img");
    const label = series[row.provider] + " · " + row.model;
    const detail = cells[0].title + " · " + share.textContent;
    slice.setAttribute("aria-label", label + ", " + detail);
    const pair = { slice, line, label, detail };
    slices.push(pair);
    slice.onfocus = slice.onmouseenter = line.onmouseenter = () => inspect(pair);
    slice.onmouseleave = line.onmouseleave = () => inspect(slices.find(item => item.slice.matches(":focus-visible")));
    slice.onblur = () => {
      if (slice.classList.contains("active")) inspect();
    };
    pie.append(slice);
    return line;
  }));

  // Hover can temporarily point to a different model than the keyboard.
  function inspect(selected) {
    for (const pair of slices) {
      pair.line.classList.toggle("active", pair === selected);
      pair.slice.classList.toggle("active", pair === selected);
    }
    tip.hidden = !selected;
    if (selected) tip.replaceChildren(element("b", selected.label), element("br"), selected.detail);
  }
}

// Rounding must not make a small slice disappear or give another the whole pie.
function tokenShare(fraction) {
  if (fraction > 0 && fraction < .001) return "<" + percent(.1, 1);
  if (fraction > .999 && fraction < 1) return ">" + percent(99.9, 1);
  return percent(fraction * 100, 1);
}

function pieSlice(pie, start, fraction) {
  // A single arc with coincident ends draws nothing, so a full pie is a circle.
  if (fraction === 1) {
    const circle = document.createElementNS(pie.namespaceURI, "circle");
    circle.setAttribute("r", 1);
    return circle;
  }
  const wedge = document.createElementNS(pie.namespaceURI, "path");
  const angle = fraction * 2 * Math.PI;
  wedge.setAttribute("d", `M0 0 V-1 A1 1 0 ${fraction > .5 ? 1 : 0} 1 ${Math.sin(angle)} ${-Math.cos(angle)} Z`);
  wedge.setAttribute("transform", `rotate(${start * 360})`);
  return wedge;
}

// A sum that left some tokens out, for want of a price, is a floor.
function price(sum) {
  return sum.priced ? money(sum.cost) : sum.cost ? "Over " + money(sum.cost) : "No price";
}

for (const name of Object.keys(measures)) $("#" + name + "-chart").onkeydown = arrows;
$("#model-pie").onkeydown = arrows;

$("#range").onclick = event => {
  const selected = event.target.closest("button");
  if (!selected) return;
  period = selected.dataset.period;
  for (const button of $("#range").children) button.setAttribute("aria-pressed", button === selected);
  refresh();
};

// Counting follows the usage statistics setting, which starts off.
$("#counting button").onclick = async event => {
  const button = event.currentTarget;
  button.disabled = true;
  $("#counting-error").textContent = "";
  try {
    const { etag } = await request("config/server/server-id");
    await request("config/observability/usage/usage-statistics-enabled", "PATCH", true, etag);
    // Prxy applies a saved setting a moment after it answers.
    const applied = async () => (await request("observability/usage/tokens?since=" + Math.ceil(Date.now() / 1000))).data.recording;
    for (let tries = 0; tries < 20 && !await applied(); tries++) await new Promise(done => setTimeout(done, 100));
    await refresh();
  } catch (error) {
    $("#counting-error").textContent = errorText(error);
  } finally {
    button.disabled = false;
  }
};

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
  return { used, reset };
}

// A limit as the server stores it, in the figures a meter shows.
function storedWindow(limit) {
  return { used: limit?.used, reset: resetTime(limit?.resets_at) };
}

// The limits a row can show, in the order of their columns.
const accountLimits = [
  { title: "5-hour usage", read: file => quotaWindow(file, false) },
  { title: "Weekly usage", weekly: true, always: true, read: file => quotaWindow(file, true) },
  // Claude can leave Fable out of a response, so the account's last reading of it comes from its history.
  { title: "Fable usage", weekly: true, read: file => storedWindow(readings.fable?.[file.auth_index]?.at(-1)?.weekly) },
];
const groupLimits = [
  { title: "5-hour usage", read: group => storedWindow(group.five_hour) },
  { title: "Weekly usage", weekly: true, always: true, read: group => storedWindow(group.weekly) },
];

// A table gives a limit a column while one of its rows has a reading for it. The weekly limit always has one.
function showLimits(table, limits, items) {
  const columns = limits.filter(({ read, always }) => always || items.some(item => {
    const { used, reset } = read(item);
    return Number.isFinite(used) || reset;
  }));
  table.querySelector(".labels .usage").replaceChildren(...columns.map(({ title }) => element("span", title)));
  return columns;
}

function quotaCell({ title, read, weekly }, item) {
  const cell = element("span", "", "quota");
  // A phone has no row of labels, so each meter carries its limit's name.
  cell.append(element("span", title, "mobile"));
  showQuota(cell, read(item), weekly);
  return cell;
}

function showQuota(node, { used, reset }, weekly) {
  // A window that has ended holds no usage until a request starts the next one.
  const elapsed = reset <= Date.now();
  if (elapsed) used = 0;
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

// The account row or batch button the keyboard is on, so a redraw can return to it.
function focusedControl() {
  const focused = document.activeElement;
  return {
    id: focused.closest(".account-row")?.dataset.id,
    refresh: focused.matches(".refresh-usage"),
    batch: focused.closest(".refresh-all") && focused.closest(".pool").dataset.provider,
    group: focused.matches(".model-group input"),
  };
}

function poolPanel(provider, name) {
  const panel = clone("#pool-panel");
  panel.classList.add(provider);
  panel.dataset.provider = provider;
  panel.querySelector("use").setAttribute("href", "#" + provider);
  panel.querySelector("strong").textContent = name;
  $("#pool").append(panel);
  return panel;
}

async function refreshAntigravity() {
  checkingAntigravity = true;
  const { batch } = focusedControl();
  redraw(showPool);
  try {
    const { data } = await request(antigravityPath, "POST");
    if (managementKey) antigravity = data;
  } catch (error) {
    antigravity = { ...antigravity, error: errorText(error) };
  } finally {
    checkingAntigravity = false;
    if (managementKey) redraw(showPool);
    if (batch && document.activeElement === document.body) $(".antigravity .refresh-all")?.focus({ preventScroll: true });
  }
}

// The two model groups have independent limits. Chart only the selected one.
function showAntigravity(panel, focused) {
  const names = { gemini: "Gemini", "3p": "Claude & GPT" };
  const groups = antigravity.groups || [];
  const active = groups.find(group => group.id === chartGroup) || groups[0];
  const members = panel.querySelector(".members");
  members.querySelector("h3").textContent = "Limits";
  const button = members.querySelector(".refresh-all");
  button.disabled = checkingAntigravity;
  button.onclick = refreshAntigravity;
  button.querySelector("span").textContent = checkingAntigravity ? "Checking usage…" : "Refresh Antigravity";
  if (focused.batch === "antigravity") button.focus({ preventScroll: true });
  if (active) {
    panel.querySelector(".identity small").textContent = names[active.id];
    const list = clone("#model-groups");
    const limits = showLimits(list, groupLimits, groups);
    for (const group of groups) {
      const row = clone("#group-row");
      row.querySelector("strong").textContent = names[group.id];
      const input = row.querySelector("input");
      input.checked = group === active;
      input.hidden = groups.length === 1;
      input.onchange = () => {
        chartGroup = group.id;
        showPool();
      };
      row.querySelector(".usage").append(...limits.map(limit => quotaCell(limit, group)));
      list.append(row);
    }
    members.append(list);
    if (focused.group) list.querySelector(":checked").focus({ preventScroll: true });
  }
  if (antigravity.updated_at) members.append(element("small", "Last reading " + localTime(new Date(antigravity.updated_at * 1000))));
  if (antigravity.error) {
    const message = element("p", antigravity.error, "error");
    message.setAttribute("role", "alert");
    members.append(message);
  }
  if (active?.weekly && active.history?.length) return { id: active.id, name: names[active.id], series: active.history };
  panel.querySelectorAll(".verdict, .strip").forEach(node => node.remove());
  const message = active ? "No weekly reading for this model group." : antigravity.error ? "No reading yet." : "Checking usage…";
  panel.querySelector(".plot").replaceWith(element("p", message, "empty"));
}

// A provider's panel sets the weekly pool beside its accounts.
function showPool() {
  const now = Date.now();
  const pool = $("#pool");
  const charts = [];
  // Drawing replaces every account row with its panel.
  const focused = focusedControl();
  pool.replaceChildren();
  for (const [provider, name] of Object.entries(providers)) {
    const listed = accounts.filter(file => file.provider === provider);
    if (!listed.length) continue;
    const members = listed.filter(pooled);
    const sources = history => members.filter(file => history?.[file.auth_index]?.length).map(file => ({
      id: file.auth_index, name: accountName(file), series: history[file.auth_index],
    }));
    const reporting = sources(readings.accounts);
    const fable = provider === "claude" ? sources(readings.fable) : [];
    const panel = poolPanel(provider, name);
    panel.querySelector(".members").append($("#account-list").content.cloneNode(true));
    const tally = panel.querySelector(".identity small");
    const plot = panel.querySelector(".plot");
    if (!members.length) {
      // Accounts outside the pool, such as API keys, have no weekly window to chart.
      tally.textContent = listed.length === 1 ? "1 account" : listed.length + " accounts";
      panel.querySelectorAll(".verdict, .strip, .plot").forEach(node => node.remove());
      continue;
    }
    // One limited model marks an account quota_blocked. It is unavailable only when none can run.
    const able = members.filter(file => file.status === "active" && !file.unavailable && !file.requires_sign_in).length;
    const notes = [able < members.length ? able + " of " + members.length + " available" : members.length === 1 ? "1 account" : members.length + " accounts"];
    if (reporting.length && reporting.length < members.length) notes.push(reporting.length + " reporting");
    tally.textContent = notes.join(" · ");
    if (!reporting.length && !fable.length) {
      panel.querySelectorAll(".verdict, .strip").forEach(node => node.remove());
      plot.replaceWith(element("p", "No usage readings yet. They arrive with the next request, or use Refresh " + name + ".", "empty"));
      continue;
    }
    addChart(panel, name, reporting, fable);
  }
  if (antigravity.enabled) {
    const panel = poolPanel("antigravity", "Antigravity");
    const group = showAntigravity(panel, focused);
    if (group) addChart(panel, "Antigravity " + group.name, [group]);
  }

  function addChart(panel, name, sources, fable = []) {
    const plot = panel.querySelector(".plot");
    const lines = [];
    if (sources.length) lines.push(weeklyPool(sources, now, fable.length ? "Overall" : ""));
    if (fable.length) lines.push(weeklyPool(fable, now, "Fable", "fable"));
    panel.querySelector(".strip").prepend(...lines.map(line => {
      const cell = element("div", "", line.style);
      const title = element("dt", line.label ? line.label + " left" : "Left", line.label ? "key" : "");
      cell.append(title, element("dd", percent(line.left), "left"));
      return cell;
    }));
    // The headline, pace and next reset describe the overall allowance when available.
    const { measured, since, pace, ahead, left } = lines[0];
    const speed = panel.querySelector(".pace");
    // The verdict says in words what the dashed line shows, so it reads before the chart does.
    const verdict = panel.querySelector(".verdict");
    if (!measured) {
      speed.append("Not enough history", element("small", "Under an hour so far"));
      verdict.remove();
    } else {
      const daily = pace * DAY;
      const hours = Math.round((now - since) / HOUR);
      speed.append(percent(daily, daily < 10 ? 1 : 0) + " a day",
        element("small", hours > 1 ? "Last " + hours + " hours" : "Last hour"));
      verdict.append("At this pace, ");
      if (ahead.empty) {
        const dry = ahead.empty - now < 6e4;
        verdict.append(element("b", dry ? "empty now" : "empty " + dayTime(new Date(ahead.empty), true), dry ? "bad" : "busy"));
      } else {
        verdict.append(element("b", "lasts the week", "good"));
        // How far a pool that lasts will dip, and when, sits with the other figures.
        if (ahead.lowest[1] < left - .5) {
          const cell = element("div"), low = element("dd", percent(ahead.lowest[1]));
          low.append(element("small", dayTime(new Date(ahead.lowest[0]), true)));
          cell.append(element("dt", "Lowest"), low);
          panel.querySelector(".strip").append(cell);
        }
      }
    }
    const next = panel.querySelector(".next");
    if (ahead.resets[0]) next.append(dayTime(new Date(ahead.resets[0].at), true), element("small", "Returns " + percent(ahead.resets[0].gain)));
    else next.textContent = "Unknown";
    plot.id = panel.dataset.provider + "-pool";
    if (fable.length) name += sources.length ? " overall and Fable" : " Fable";
    plot.setAttribute("aria-label", name + " weekly quota left: the provider’s readings up to now" + (lines.some(line => line.measured)
      ? ", then projected over the next seven days at the current pace. Use left and right arrows to inspect resets." : "."));
    plot.onkeydown = arrows;
    charts.push({ plot, lines, known: Math.min(...lines.map(line => line.known)) });
  }

  // The charts share one span of time so their days line up.
  // Show as much of the past week as every account is known for, and at least a day.
  const from = Math.max(now - WEEK, Math.min(now - DAY, ...charts.map(chart => chart.known)));
  // A chart fits its labels to its width and reads the pointer resting on it.
  // Both need the page as it will stand, with every panel in place and its rows filled.
  showAccounts(focused);
  charts.forEach(chart => showLevels(chart, from, now));
  if (!pool.childElementCount) {
    const empty = element("div", "", "panel empty");
    empty.append(element("p", "Quota appears here after you add a Claude or Codex account."));
    pool.append(empty);
  }
}

// Each allowance splits 100% equally among the accounts that report it.
// Use pool percentage points throughout, including for pace and resets.
function weeklyPool(sources, now, label, style = "") {
  const share = 100 / sources.length;
  const members = sources.map(({ id, name, series }) => {
    const path = usage(series, now, sources.length);
    const reset = series.at(-1).weekly.resets_at * 1000;
    return { id, name, path, share, left: share - path.at(-1)[1], reset: reset > now ? reset : Infinity };
  });
  // Pace is what the pool spent over the last day, or over as much of it as is known.
  const starts = members.map(member => member.path[0][0]);
  const since = Math.max(now - DAY, Math.min(...starts));
  const measured = now - since >= HOUR;
  const pace = measured ? members.reduce((sum, member) => sum + spent(member.path, since, now), 0) / (now - since) : 0;
  const ahead = project(members, pace, now);
  return { label, style, members, known: Math.max(...starts), since, measured, pace, ahead, left: ahead.points[0][1] };
}

// An account's weekly usage over time, as [time, percent of pool used] points joined by
// straight lines. A window starts empty a week before it resets, so one reading
// already gives a slope. Two points at one time are a window ending.
function usage(series, now, poolSize) {
  const path = [];
  let reset = 0;
  const end = at => path.push([at, path.at(-1)[1]], [at, 0]);
  for (const reading of series) {
    const at = Math.min(now, reading.at * 1000);
    // A check can arrive just after its window ended. As in the row,
    // count that window as reset, keeping an unknown reset distinct.
    const reported = resetTime(reading.weekly.resets_at);
    const next = reported > at ? reported : 0;
    const start = next && next - WEEK;
    const over = reset && reset <= at;
    if (over) end(reset);
    // A window that began after the last reading, while the old one still ran, is one the provider reset early.
    else if (path.length && start > path.at(-1)[0] && start <= at) end(start);
    if ((over || !path.length) && start > reset && start < at) path.push([start, 0]);
    path.push([at, reported <= at ? 0 : Math.min(100, reading.weekly.used) / poolSize]);
    reset = next;
  }
  // A window that has ended holds no usage until a request starts the next one.
  if (reset && reset <= now) end(reset);
  path.push([now, path.at(-1)[1]]);
  return path;
}

// The value of a line of [time, value] points at one moment, or undefined before it begins.
function valueAt(points, time) {
  const next = points.findIndex(point => point[0] > time);
  if (!next || !points.length) return undefined;
  if (next < 0) return points.at(-1)[1];
  const [a, before] = points[next - 1], [b, after] = points[next];
  return before + (after - before) * (time - a) / (b - a);
}

// What an account spent between two moments: the net rise inside each window, so
// a reading that wobbles up a point and back counts for nothing.
function spent(path, from, to) {
  let total = 0, entered, last;
  const close = () => {
    if (entered !== undefined) total += Math.max(0, last - entered);
    entered = undefined;
  };
  for (let i = 1; i < path.length; i++) {
    const [a, x] = path[i - 1], [b, y] = path[i];
    if (a === b) close();
    if (a === b || b <= from || a >= to) continue;
    const at = time => x + (y - x) * (time - a) / (b - a);
    entered ??= at(Math.max(a, from));
    last = at(Math.min(b, to));
  }
  close();
  return total;
}

// The pool's level over the time every account is known for, as [time, percent left] points.
function level(members, from, now) {
  const start = Math.max(from, ...members.map(member => member.path[0][0]));
  const times = [...new Set([start, now, ...members.flatMap(member => member.path.map(point => point[0]))])]
    .filter(time => time >= start && time <= now).sort((a, b) => a - b);
  const points = [];
  for (let i = 1; i < times.length; i++) {
    // Every account's line is straight between two neighbouring times. Read it from inside the stretch, so a jump at either end stays a jump.
    const ends = [times[i - 1], times[i]].map(time => members.reduce((sum, { path, share }) => {
      const next = path.findIndex(point => point[0] > (times[i - 1] + times[i]) / 2);
      const [a, x] = path[next - 1], [b, y] = path[next];
      return sum + share - (x + (y - x) * (time - a) / (b - a));
    }, 0));
    points.push([times[i - 1], ends[0]], [times[i], ends[1]]);
  }
  return points;
}

// Spends at the given pace from the account that resets soonest, as the
// router does, and refills each account when its window resets.
function project(members, pace, now) {
  const end = now + WEEK;
  const order = members.map(member => ({ ...member })).sort((a, b) => a.reset - b.reset);
  const level = () => order.reduce((sum, account) => sum + account.left, 0);
  const points = [[now, level()]], resets = [];
  let at = now, lowest = points[0], empty = lowest[1] < 1e-9 ? now : 0;
  const spend = until => {
    let budget = pace * (until - at);
    for (const account of order) {
      const use = Math.min(account.left, budget);
      account.left -= use;
      budget -= use;
    }
    // Pace that found nothing left to spend marks when the pool ran dry.
    const dry = budget > 1e-9 && until - budget / pace;
    if (dry) {
      empty ||= dry;
      points.push([dry, 0]);
    }
    points.push([at = until, level()]);
    const low = points.at(dry ? -2 : -1);
    if (low[1] < lowest[1] - 1e-9) lowest = low;
  };
  while (order[0].reset < end) {
    const account = order[0];
    spend(account.reset);
    resets.push({ id: account.id, name: account.name, at, gain: account.share - account.left, unused: account.left });
    account.left = account.share;
    account.reset = Infinity;
    order.push(order.shift());
    points.push([at, resets.at(-1).level = level()]);
  }
  spend(end);
  return { points, resets, empty, lowest };
}

// Where the pointer rests on a pool chart, in window coordinates.
let pointer;

// The known level is a solid line up to now. The projection continues it dashed.
function showLevels({ plot, lines }, from, now) {
  for (const value of [0, 50, 100]) {
    const guide = element("div", "", "guide");
    guide.style.bottom = value + "%";
    guide.append(element("span", percent(value)));
    plot.prepend(guide);
  }
  const span = now + WEEK - from;
  const width = plot.clientWidth;
  const round = value => Math.round(value * 100) / 100;
  const x = time => round(Math.min(100, (time - from) / span * 100));
  const draw = points => "M" + points.map(([at, value]) => x(at) + "," + round(100 - value)).join("L");
  for (const line of lines) {
    const trace = clone("#pool-trace");
    if (line.style) trace.classList.add(line.style);
    const past = line.past = level(line.members, from, now);
    if (past.length) {
      trace.querySelector(".line").setAttribute("d", draw(past));
      if (line === lines[0]) trace.querySelector(".area").setAttribute("d", draw(past) + "V100H" + x(past[0][0]) + "Z");
    }
    line.future = line.measured ? line.ahead.points : [];
    if (line.measured) trace.querySelector(".ahead").setAttribute("d", draw(line.future));
    plot.append(trace);
  }
  const rule = plot.appendChild(element("div", "", "now"));
  rule.style.left = x(now) + "%";
  rule.append(element("span", "Now"));
  const frame = plot.getBoundingClientRect();
  const taken = [rule, rule.firstChild].map(node => ({ ...node.getBoundingClientRect().toJSON(), owners: [] }));
  const labels = [], marks = [];
  for (const line of lines) {
    if (!line.measured) continue;
    let cluster = [], sum = 0;
    const resets = line.ahead.resets;
    resets.forEach((reset, i) => {
      const at = x(reset.at);
      const height = round(reset.level);
      // When both allowances refill to the same level together, one mark
      // needs to explain both. Otherwise the front mark hides the other.
      let point = marks.find(point => point.time === reset.at && point.height === height && point.readings[0].line !== line);
      if (!point) {
        point = { time: reset.at, height, mark: element("div", "", "reset"), readings: [] };
        marks.push(point);
      }
      point.readings.push({ line, reset });
      const mark = point.mark;
      // Resets too close to tell apart draw one rise, so they share one figure.
      cluster.push(mark);
      sum += reset.gain;
      // A mark and the rise beneath it are off limits to every name but its own cluster's.
      const center = frame.left + at / 100 * frame.width;
      const top = frame.bottom - height / 100 * frame.height;
      taken.push({ left: center - 7, right: center + 7, top: top - 7, bottom: top + reset.gain / 100 * frame.height, owners: cluster });
      if (((resets[i + 1] ? x(resets[i + 1].at) : 100) - at) * width / 100 < 6) return;
      labels.push({ mark, gain: sum });
      cluster = [];
      sum = 0;
    });
  }
  // Arrow keys follow time across both lines. Gains only add up within one line.
  marks.sort((a, b) => a.time - b.time).forEach(({ time, height, mark, readings }, i) => {
    const at = x(time);
    const when = dayTime(new Date(time), true);
    const { line, reset } = readings[0];
    mark.style.left = at + "%";
    mark.style.bottom = height + "%";
    mark.tabIndex = i ? -1 : 0;
    if (readings.length > 1) mark.classList.add("shared");
    else if (line.style) mark.classList.add(line.style);
    mark.dataset.mark = line.style ? line.style + "-" + reset.id : reset.id;
    mark.setAttribute("role", "img");
    // The callout slides along the plot with its mark, so it cannot leave the plot.
    const callout = element("div", "", "callout");
    callout.setAttribute("aria-hidden", "true");
    callout.style.setProperty("--at", at);
    callout.style[height > 50 ? "top" : "bottom"] = "calc(" + (height > 50 ? 100 - height : height) + "% + 1rem)";
    const tip = element("span", "", "tip");
    const descriptions = [];
    for (const { line, reset } of readings) {
      const who = line.label ? line.label + " · " + reset.name : reset.name;
      const gain = percent(reset.gain) + " returns" + (reset.unused >= .5 ? " · " + percent(reset.unused) + " unused" : "");
      descriptions.push(who + " resets " + when + ", " + gain);
      if (tip.childElementCount) tip.append(element("br"));
      tip.append(element("b", who), element("br"), gain);
    }
    tip.append(element("br"), "Resets " + when);
    mark.setAttribute("aria-label", descriptions.join(". "));
    callout.append(tip);
    plot.append(mark, callout);
  });
  // Name the largest gains first, each above its mark, wherever the name touches nothing else.
  for (const { mark, gain } of labels.sort((a, b) => b.gain - a.gain)) {
    if (gain < .5 || mark.classList.contains("shared")) continue;
    const label = mark.appendChild(element("span", "+" + percent(gain), "gain"));
    const box = label.getBoundingClientRect();
    const clear = other => other.owners.includes(mark) || box.left > other.right + 4 || other.left > box.right + 4 || box.top > other.bottom || other.top > box.bottom;
    if (box.right <= frame.right + 8 && taken.every(clear)) taken.push({ ...box.toJSON(), owners: [] });
    else label.remove();
  }
  // Name as many days as fit, each under the middle of its own span.
  const day = DAY / span * width;
  const every = Math.ceil(parseFloat(getComputedStyle(plot).fontSize) * 3.25 / day);
  const midnight = new Date(from);
  midnight.setHours(24, 0, 0, 0);
  for (let left = 0, n = 0; left < 100; midnight.setDate(midnight.getDate() + 1), n++) {
    const right = x(midnight);
    if (right < 100) plot.appendChild(element("i")).style.left = right + "%";
    // Leave out the part of a day at either end when it is too short for its name.
    if (n % every === 0 && (right - left) * width / 100 > day * .8) {
      plot.appendChild(element("time", weekday(new Date(midnight - 1)))).style.left = (left + right) / 2 + "%";
    }
    left = right;
  }
  // The pointer reads the level at any moment along the line.
  const cursor = plot.appendChild(element("div", "", "cursor"));
  for (const line of lines) line.dot = cursor.appendChild(element("i", "", line.style));
  const readout = cursor.appendChild(element("span", "", "tip"));
  cursor.hidden = true;
  const read = (clientX, target) => {
    const box = plot.getBoundingClientRect();
    const ratio = (clientX - box.left) / box.width;
    cursor.hidden = ratio < 0 || ratio > 1 || Boolean(target.closest(".reset"));
    if (cursor.hidden) return;
    const time = from + ratio * span;
    cursor.style.setProperty("--at", ratio * 100 + "%");
    cursor.classList.toggle("flip", ratio > .5);
    readout.replaceChildren();
    let forecast = false;
    for (const line of lines) {
      const value = valueAt(time > now ? line.future : line.past, time);
      line.dot.hidden = value === undefined;
      if (value !== undefined) line.dot.style.bottom = value + "%";
      const level = value === undefined ? (time > now ? "No forecast" : "No reading") : percent(value) + " left";
      if (line.label) readout.append(line.label + " ");
      readout.append(element("b", level), element("br"));
      if (time > now && value !== undefined) forecast = true;
    }
    readout.append(dayTime(new Date(time), true) + (forecast ? " · at this pace" : ""));
  };
  plot.onpointermove = event => {
    pointer = { x: event.clientX, y: event.clientY };
    read(event.clientX, event.target);
  };
  plot.onpointerleave = () => {
    pointer = undefined;
    cursor.hidden = true;
  };
  // A redraw replaces the chart under a resting pointer, so read that spot again.
  const under = pointer && document.elementFromPoint(pointer.x, pointer.y);
  if (plot.contains(under)) read(pointer.x, under);
}

// Phones resize the window's height while scrolling. Only a new width moves the labels.
let wide = innerWidth;
addEventListener("resize", () => {
  if (wide === (wide = innerWidth) || $("#dashboard").hidden) return;
  redraw(showPool);
});

// Only an explicit action checks routed accounts. The activity timer reads local state.
async function refreshUsage(files) {
  // A panel's button is disabled while its check runs, and a disabled button gives up the keyboard.
  const { batch } = focusedControl();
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
      showAccounts();
    }
  }));
  // Hand it back, unless the keyboard has moved on.
  if (batch && document.activeElement === document.body) $(".pool." + batch + " .refresh-all")?.focus({ preventScroll: true });
  // The pool reads the server's record, which now ends with the new readings.
  if (managementKey) await refresh();
}

function showAccounts({ id, refresh: onRefresh, batch: onBatch } = focusedControl()) {
  for (const panel of document.querySelectorAll(".pool:has(.accounts)")) {
    const provider = panel.dataset.provider;
    const listed = accounts.filter(file => file.provider === provider);
    const targets = listed.filter(canRefreshUsage);
    const batch = panel.querySelector(".refresh-all");
    batch.disabled = !targets.length || targets.some(file => refreshingUsage.has(file.auth_index));
    batch.querySelector("span").textContent = "Refresh " + providers[provider];
    batch.onclick = () => refreshUsage(targets);
    if (onBatch === provider && !batch.disabled) batch.focus({ preventScroll: true });
    const limits = showLimits(panel, accountLimits, listed);
    const list = panel.querySelector(".accounts");
    list.replaceChildren();
    for (const file of listed) {
      const row = clone("#row");
      row.dataset.id = file.auth_index || file.name;
      row.querySelector(".provider use").setAttribute("href", "#" + file.provider);
      row.querySelector("strong").textContent = accountName(file);
      const tier = (file.id_token?.plan_type || file.organization_type || "").replace(/^claude_/, "").replaceAll("_", " ");
      const plan = file.account_type === "api_key" ? "API key" : tier.charAt(0).toUpperCase() + tier.slice(1);
      row.querySelector("small").textContent = providers[file.provider] + (plan ? " · " + plan : "");
      const [label, color] = status(file);
      const state = row.querySelector(".status");
      state.className = "status " + color;
      state.textContent = label;
      row.querySelector(".usage").append(...limits.map(limit => quotaCell(limit, file)));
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
      if (row.dataset.id === id) {
        const target = onRefresh && !button.hidden && !button.disabled ? button : details;
        target.focus({ preventScroll: true });
      }
    }
  }
}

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
  const use = perAccount.get(file.auth_index);
  if (use) {
    fact("Tokens, last " + periods[period], compact.format(processed(use)));
    fact("At API prices", price(use));
  }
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
