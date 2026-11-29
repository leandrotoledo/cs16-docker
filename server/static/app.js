// cs16-web front end. No framework, no build step.
"use strict";

const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => Array.from(el.querySelectorAll(s));

let state = null;
let shownPhase = null;
let events = null;
let selectedPlayer = null;
let selectedBan = null;
let selectedCvar = null;
let lastBotsKey = null;
let history = [];
let histPos = 0;

// ---- API --------------------------------------------------------------------

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", "X-CS16Web": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  let data = {};
  try { data = await res.json(); } catch (_) { /* empty */ }
  if (res.status === 401 && path !== "/api/login") {
    showLogin();
    throw new Error(data.error || "Please log in.");
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

async function act(fn) {
  try { return await fn(); } catch (e) { await msgbox("Error", e.message); }
}

// ---- windows ------------------------------------------------------------------

function show(id) {
  for (const w of ["login", "start", "running"]) $("#" + w).hidden = w !== id;
}

function showLogin() {
  if (events) { events.close(); events = null; }
  state = null; shownPhase = null;
  show("login");
  $("#l-pass").value = "";
  $("#l-pass").focus();
}

// A modal message box in the same chrome. Resolves with the button label.
function msgbox(title, body, buttons = ["OK"]) {
  return new Promise((resolve) => {
    const overlay = document.createElement("div");
    overlay.className = "overlay";
    const win = document.createElement("div");
    win.className = "window msgbox";
    win.setAttribute("role", "dialog");
    const bar = document.createElement("div");
    bar.className = "title-bar";
    const t = document.createElement("div");
    t.className = "title-bar-text";
    const icon = document.createElement("span");
    icon.className = "title-icon";
    t.append(icon, document.createTextNode(title));
    const ctr = document.createElement("div");
    ctr.className = "title-bar-controls";
    const x = document.createElement("button");
    x.setAttribute("aria-label", "Close");
    ctr.append(x);
    bar.append(t, ctr);
    const wb = document.createElement("div");
    wb.className = "window-body";
    if (typeof body === "string") {
      const p = document.createElement("p");
      p.textContent = body;
      wb.append(p);
    } else {
      wb.append(body);
    }
    const bb = document.createElement("div");
    bb.className = "buttonbar";
    const done = (v) => { overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(v); };
    buttons.forEach((label, i) => {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = label;
      if (i === 0) b.className = "default";
      b.onclick = () => done(label);
      bb.append(b);
    });
    x.onclick = () => done(buttons[buttons.length - 1] === "OK" ? "OK" : "Cancel");
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); x.onclick(); }
      if (e.key === "Enter" && !(e.target instanceof HTMLButtonElement)) { e.preventDefault(); done(buttons[0]); }
    };
    document.addEventListener("keydown", onKey, true);
    wb.append(bb);
    win.append(bar, wb);
    overlay.append(win);
    document.body.append(overlay);
    (wb.querySelector("input") || bb.querySelector("button")).focus();
  });
}

// ---- login ----------------------------------------------------------------------

$("#login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("#login-err").textContent = "";
  try {
    await api("POST", "/api/login", { password: $("#l-pass").value });
    connect();
  } catch (err) {
    $("#login-err").textContent = err.message;
    $("#l-pass").select();
  }
});

async function logout() {
  if (await msgbox("Log Out", "Log out of the server console?\nThe server keeps running.", ["OK", "Cancel"]) !== "OK") return;
  await api("POST", "/api/logout").catch(() => {});
  showLogin();
}

// ---- live connection ------------------------------------------------------------

function connect() {
  api("GET", "/api/state").then(render).catch(() => {});
  if (events) events.close();
  events = new EventSource("/api/events");
  events.addEventListener("backlog", (e) => {
    $("#console").textContent = "";
    for (const l of JSON.parse(e.data) || []) appendConsole(l);
  });
  events.addEventListener("console", (e) => appendConsole(JSON.parse(e.data)));
  events.addEventListener("state", (e) => render(JSON.parse(e.data)));
  events.addEventListener("message", (e) => {
    const m = JSON.parse(e.data);
    msgbox(m.title, m.text);
  });
  events.onerror = async () => {
    // EventSource retries on its own; just make sure we are still logged in.
    try { await api("GET", "/api/session"); } catch (_) { /* showLogin ran */ }
  };
}

// ---- rendering --------------------------------------------------------------------

function isBot(p) {
  return String((p && p.authid) || "").toUpperCase() === "BOT";
}

function render(s) {
  s.players = s.players || []; s.bans = s.bans || []; s.stats = s.stats || []; s.maps = s.maps || [];
  state = s;
  const up = s.phase !== "stopped";
  if (!up) {
    lastBotsKey = null;
    if (shownPhase !== "stopped") fillStartForm(s);
    show("start");
    $("#start-status").textContent = s.error || "";
    $("#start-status").classList.toggle("err", !!s.error);
    $("#start-btn").disabled = false;
  } else {
    if (shownPhase === "stopped" || shownPhase === null) selectTab(savedTab());
    show("running");
    renderMain(s);
    renderBots(s, false);
    renderPlayers(s);
    renderBans(s);
    renderStats(s);
  }
  shownPhase = s.phase;
}

function option(value, label) {
  const o = document.createElement("option");
  o.value = value;
  o.textContent = label ?? value;
  return o;
}

function mapList(s) {
  const maps = (s.maps && s.maps.length) ? s.maps.slice() : ["de_dust2"];
  for (const m of [s.settings.map, s.map]) if (m && !maps.includes(m)) maps.unshift(m);
  return maps;
}

function syncStartBotUI() {
  const on = $("#f-bots").checked;
  for (const el of $$("[data-start-bot]")) el.hidden = !on;
  $("#f-bot-quota-label").textContent = $("#f-bot-mode").value === "normal" ? "Bot count" : "Target players";
}

function fillStartForm(s) {
  const st = s.settings;
  $("#f-name").value = st.name;
  const sel = $("#f-map");
  sel.replaceChildren(...mapList(s).map((m) => option(m)));
  sel.value = st.map;
  $("#f-network").value = st.network;
  const max = $("#f-max");
  if (!max.options.length) for (let i = 2; i <= 32; i++) max.append(option(String(i)));
  max.value = String(st.maxPlayers);
  $("#f-port").value = String(st.port);
  $("#f-rcon").value = "";
  $("#f-secure").checked = !!st.secure;

  const quota = $("#f-bot-quota");
  if (!quota.options.length) for (let i = 1; i <= 32; i++) quota.append(option(String(i)));
  $("#f-bots").checked = !!st.botsEnabled;
  $("#f-bot-mode").value = st.botQuotaMode === "normal" ? "normal" : "fill";
  quota.value = String(st.botQuota || 8);
  $("#f-bot-diff").value = String(st.botDifficulty ?? 2);
  $("#f-bot-wait").checked = st.botWaitForPlayer !== false;
  syncStartBotUI();
}

function syncBotsTabUI() {
  const on = $("#b-enabled").checked;
  for (const el of ["#b-mode", "#b-quota", "#b-diff", "#b-wait"]) $(el).disabled = !on;
  $("#b-quota-label").textContent = $("#b-mode").value === "normal" ? "Bot count" : "Target players";
}

function renderBots(s, force) {
  const st = s.settings;
  const quota = $("#b-quota");
  if (!quota.options.length) for (let i = 1; i <= 32; i++) quota.append(option(String(i)));
  const key = JSON.stringify([!!st.botsEnabled, st.botQuotaMode, st.botQuota, st.botDifficulty, st.botWaitForPlayer]);
  if (force || key !== lastBotsKey) {
    lastBotsKey = key;
    $("#b-enabled").checked = !!st.botsEnabled;
    $("#b-mode").value = st.botQuotaMode === "normal" ? "normal" : "fill";
    quota.value = String(st.botQuota || 8);
    $("#b-diff").value = String(st.botDifficulty ?? 2);
    $("#b-wait").checked = st.botWaitForPlayer !== false;
    syncBotsTabUI();
  }
}

function renderMain(s) {
  const label = { starting: "Starting server...", stopping: "Stopping server...", running: s.ready ? "Server is running." : "Waiting for the server..." };
  $("#win-title").textContent = s.hostname || s.settings.name || "Counter-Strike";
  $("#m-name").value = s.hostname || s.settings.name;
  $("#m-network").value = s.settings.network === "internet" ? "Internet" : "LAN";
  const active = s.players.filter((p) => p.state === "active");
  const activeBots = active.filter(isBot).length;
  const maxP = s.maxPlayers || s.settings.maxPlayers;
  $("#m-players").value = activeBots > 0
    ? `${active.length} / ${maxP} (${activeBots} bot${activeBots === 1 ? "" : "s"})`
    : `${active.length} / ${maxP}`;
  $("#m-address").value = `${location.hostname}:${s.settings.port}`;
  const sel = $("#m-map");
  if (document.activeElement !== sel) {
    const maps = mapList(s);
    if (sel.options.length !== maps.length || sel.dataset.cur !== s.map) {
      sel.replaceChildren(...maps.map((m) => option(m)));
      sel.value = s.map || s.settings.map;
      sel.dataset.cur = s.map;
    }
  }
  const status = $("#main-status");
  status.textContent = s.error || label[s.phase] || "";
  status.classList.toggle("err", !!s.error);
  for (const b of $$("#running button[data-action=changelevel], #running button[data-action=kick], #running button[data-action=ban], #running button[data-action=apply-bots], #console-form button"))
    b.disabled = !s.ready;
  tickUptime();
}

function tickUptime() {
  if (!state || !state.startedAt || state.phase === "stopped") { $("#m-uptime").value = ""; return; }
  const secs = Math.max(0, Math.floor((Date.now() - Date.parse(state.startedAt)) / 1000));
  const h = Math.floor(secs / 3600), m = Math.floor(secs / 60) % 60, sec = secs % 60;
  $("#m-uptime").value = `${h}:${String(m).padStart(2, "0")}:${String(sec).padStart(2, "0")}`;
}
setInterval(tickUptime, 1000);

function cell(text, cls) {
  const td = document.createElement("td");
  td.textContent = text;
  if (cls) td.className = cls;
  return td;
}

function renderPlayers(s) {
  const tb = $("#players tbody");
  const rows = s.players.map((p) => {
    const tr = document.createElement("tr");
    tr.dataset.uid = p.userid;
    tr.append(cell(p.name), cell(p.authid, "dim"),
      cell(p.state === "active" ? p.ping : "", "num"), cell(p.state === "active" ? p.loss : "", "num"),
      cell(p.state === "active" ? p.frags : "", "num"), cell(p.state === "active" ? p.time : "connecting", "num"),
      cell(p.address, "dim"));
    if (p.userid === selectedPlayer) tr.classList.add("highlighted");
    tr.onclick = () => { selectedPlayer = p.userid; renderPlayers(state); };
    return tr;
  });
  tb.replaceChildren(...rows);
  if (!s.players.some((p) => p.userid === selectedPlayer)) selectedPlayer = null;
  const totalBots = s.players.filter(isBot).length;
  const baseCount = `${s.players.length} player${s.players.length === 1 ? "" : "s"}`;
  $("#players-count").textContent = totalBots > 0 ? `${baseCount} (${totalBots} bot${totalBots === 1 ? "" : "s"})` : baseCount;
  const selP = playerByUid(selectedPlayer);
  $("button[data-action=ban]").disabled = !s.ready || (!!selP && isBot(selP));
}

function renderBans(s) {
  const tb = $("#bans tbody");
  tb.replaceChildren(...s.bans.map((b) => {
    const tr = document.createElement("tr");
    tr.append(cell(b.value), cell(b.kind === "ip" ? "IP address" : "SteamID", "dim"), cell(b.name || ""),
      cell(new Date(b.added).toLocaleString(), "dim"));
    if (b.value === selectedBan) tr.classList.add("highlighted");
    tr.onclick = () => { selectedBan = b.value; renderBans(state); };
    return tr;
  }));
}

function renderStats(s) {
  const last = s.stats.length ? s.stats[s.stats.length - 1] : null;
  const f = (v, d = 2) => (last ? Number(v).toFixed(d) : "");
  $("#s-cpu").value = last ? f(last.cpu) + " %" : "";
  $("#s-fps").value = f(last && last.fps);
  $("#s-in").value = last ? f(last.in) + " KB/s" : "";
  $("#s-out").value = last ? f(last.out) + " KB/s" : "";
  $("#s-players").value = last ? String(last.players) : "";
  $("#s-users").value = last ? String(last.users) : "";
  $("#s-uptime").value = last ? `${last.uptime} min` : "";
  drawGraph(s.stats);
}

function drawGraph(stats) {
  const cv = $("#graph");
  const ctx = cv.getContext("2d");
  const W = cv.width, H = cv.height;
  ctx.fillStyle = "#1f241a";
  ctx.fillRect(0, 0, W, H);
  ctx.strokeStyle = "#323a2b";
  ctx.lineWidth = 1;
  for (let y = 0.5; y < H; y += H / 5) { ctx.beginPath(); ctx.moveTo(0, Math.round(y) + 0.5); ctx.lineTo(W, Math.round(y) + 0.5); ctx.stroke(); }
  for (let x = W; x > 0; x -= W / 12) { ctx.beginPath(); ctx.moveTo(Math.round(x) + 0.5, 0); ctx.lineTo(Math.round(x) + 0.5, H); ctx.stroke(); }
  if (stats.length < 2) return;
  const maxOf = (k, min) => Math.max(min, ...stats.map((s) => s[k]));
  const series = [
    ["fps", "#c4b550", maxOf("fps", 100) * 1.1],
    ["players", "#d8ded3", Math.max(state ? state.maxPlayers : 0, maxOf("players", 1))],
    ["in", "#7fa36b", maxOf("in", 1) * 1.2],
    ["out", "#b07a52", maxOf("out", 1) * 1.2],
  ];
  const step = W / 119;
  for (const [k, color, top] of series) {
    ctx.strokeStyle = color;
    ctx.beginPath();
    stats.forEach((s, i) => {
      const x = W - (stats.length - 1 - i) * step;
      const y = H - 3 - (s[k] / top) * (H - 6);
      i ? ctx.lineTo(x, y) : ctx.moveTo(x, y);
    });
    ctx.stroke();
  }
}

// ---- console ----------------------------------------------------------------------

function appendConsole(line) {
  const el = $("#console");
  const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 20;
  const div = document.createElement("div");
  div.textContent = line;
  if (line.startsWith("] ")) div.className = "echo";
  else if (line.startsWith("cs16-web: ")) div.className = "note";
  el.append(div);
  while (el.childNodes.length > 1000) el.firstChild.remove();
  if (atBottom) el.scrollTop = el.scrollHeight;
}

$("#console-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const input = $("#console-cmd");
  const cmd = input.value.trim();
  if (!cmd) return;
  history.push(cmd);
  histPos = history.length;
  input.value = "";
  const el = $("#console");
  el.scrollTop = el.scrollHeight;
  await act(() => api("POST", "/api/command", { command: cmd }));
  input.focus();
});

$("#console-cmd").addEventListener("keydown", (e) => {
  if (e.key === "ArrowUp" && histPos > 0) { histPos--; e.target.value = history[histPos]; e.preventDefault(); }
  if (e.key === "ArrowDown") { histPos = Math.min(history.length, histPos + 1); e.target.value = history[histPos] || ""; e.preventDefault(); }
});

// ---- tabs ---------------------------------------------------------------------------

function savedTab() {
  try { return localStorage.getItem("cs16web.tab") || "main"; } catch (_) { return "main"; }
}

function selectTab(name) {
  for (const li of $$("#tabs li")) {
    const n = $("a", li).getAttribute("href").slice(1);
    li.setAttribute("aria-selected", String(n === name));
    $("#tab-" + n).hidden = n !== name;
  }
  try { localStorage.setItem("cs16web.tab", name); } catch (_) { /* ignore */ }
  if (name === "configure") loadCvars();
  if (name === "bots" && state) { $("#bots-status").textContent = ""; renderBots(state, true); }
  if (name === "console") { const el = $("#console"); el.scrollTop = el.scrollHeight; $("#console-cmd").focus(); }
  if (name === "statistics" && state) drawGraph(state.stats);
}

for (const a of $$("#tabs a")) {
  a.addEventListener("click", (e) => { e.preventDefault(); selectTab(a.getAttribute("href").slice(1)); });
}

// ---- configure ------------------------------------------------------------------------

async function loadCvars() {
  if (!state || !state.ready) return;
  const tb = $("#cvars tbody");
  try {
    const list = await api("GET", "/api/cvars");
    tb.replaceChildren(...list.map((c) => {
      const tr = document.createElement("tr");
      tr.append(cell(c.name), cell(c.value));
      if (c.name === selectedCvar) tr.classList.add("highlighted");
      tr.onclick = () => {
        selectedCvar = c.name;
        $$("#cvars tr.highlighted").forEach((r) => r.classList.remove("highlighted"));
        tr.classList.add("highlighted");
        $("#c-label").textContent = c.name;
        $("#c-value").value = c.value;
        $("#c-value").focus();
        $("#c-value").select();
      };
      return tr;
    }));
  } catch (e) { tb.replaceChildren(); }
}

$("#c-value").addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); actions["set-cvar"](); } });

// ---- actions --------------------------------------------------------------------------------

function playerByUid(uid) { return state && state.players.find((p) => p.userid === uid); }

function addBanForm() {
  const f = document.createElement("div");
  f.className = "form-grid";
  f.innerHTML = '<label for="b-value">ID or IP</label><input id="b-value" type="text" maxlength="64">' +
    '<label for="b-name">Name</label><input id="b-name" type="text" maxlength="63">' +
    '<div class="full status-line">SteamID (STEAM_0:1:12345) or IPv4 address.</div>';
  return f;
}

const actions = {
  logout,
  "reset-form": () => state && fillStartForm(state),
  async stop() {
    if (await msgbox("Stop Server", "Shut down the server? Connected players will be dropped.", ["OK", "Cancel"]) !== "OK") return;
    await act(() => api("POST", "/api/stop"));
  },
  async changelevel() {
    const m = $("#m-map").value;
    if (!m || m === state.map) return;
    await act(() => api("POST", "/api/changelevel", { map: m }));
  },
  async kick() {
    const p = playerByUid(selectedPlayer);
    if (!p) return msgbox("Kick", "Select a player first.");
    if (await msgbox("Kick Player", `Kick ${p.name} from the server?`, ["OK", "Cancel"]) !== "OK") return;
    await act(() => api("POST", "/api/kick", { userid: p.userid }));
  },
  async ban() {
    const p = playerByUid(selectedPlayer);
    if (!p) return msgbox("Ban", "Select a player first.");
    if (isBot(p)) return msgbox("Ban", "CPU bots cannot be banned. Disable bots on the Bots tab instead.");
    const byId = /^(STEAM|VALVE)_\d:\d:\d+$/i.test(p.authid);
    const ip = (p.address || "").split(":")[0];
    const how = byId
      ? `${p.name} will be banned by SteamID ${p.authid}.`
      : `${p.name}'s ID is ${p.authid}, which every player on a LAN server shares, so the ban will be on IP address ${ip || "(unknown)"} instead.`;
    if (await msgbox("Ban Player", how + "\n\nThe ban is permanent until removed on the Bans tab.", ["OK", "Cancel"]) !== "OK") return;
    await act(() => api("POST", "/api/ban", { userid: p.userid }));
  },
  async "add-ban"() {
    const form = addBanForm();
    if (await msgbox("Add Ban", form, ["OK", "Cancel"]) !== "OK") return;
    await act(() => api("POST", "/api/bans/add", { value: $("#b-value", form).value, name: $("#b-name", form).value }));
  },
  async "remove-ban"() {
    if (!selectedBan) return msgbox("Remove Ban", "Select a ban first.");
    if (await msgbox("Remove Ban", `Remove the ban on ${selectedBan}?`, ["OK", "Cancel"]) !== "OK") return;
    await act(() => api("POST", "/api/bans/remove", { value: selectedBan }));
    selectedBan = null;
  },
  async "set-cvar"() {
    if (!selectedCvar) return msgbox("Configure", "Select a variable first.");
    await act(async () => {
      await api("POST", "/api/cvars", { name: selectedCvar, value: $("#c-value").value });
      await loadCvars();
    });
  },
  "load-cvars": loadCvars,
  async "apply-bots"() {
    const status = $("#bots-status");
    status.textContent = "Applying...";
    await act(async () => {
      await api("POST", "/api/bots", {
        botsEnabled: $("#b-enabled").checked,
        botQuotaMode: $("#b-mode").value,
        botQuota: parseInt($("#b-quota").value, 10) || 8,
        botDifficulty: parseInt($("#b-diff").value, 10),
        botWaitForPlayer: $("#b-wait").checked,
      });
      status.textContent = $("#b-enabled").checked ? "Bot settings applied." : "Bots disabled.";
    });
    if (status.textContent === "Applying...") status.textContent = "";
  },
};

document.addEventListener("click", (e) => {
  const b = e.target.closest("[data-action]");
  if (b && !b.disabled && actions[b.dataset.action]) { e.preventDefault(); actions[b.dataset.action](); }
});

$("#f-bots").addEventListener("change", syncStartBotUI);
$("#f-bot-mode").addEventListener("change", syncStartBotUI);
$("#b-enabled").addEventListener("change", () => { $("#bots-status").textContent = ""; syncBotsTabUI(); });
$("#b-mode").addEventListener("change", () => { $("#bots-status").textContent = ""; syncBotsTabUI(); });
$("#b-quota").addEventListener("change", () => { $("#bots-status").textContent = ""; });
$("#b-diff").addEventListener("change", () => { $("#bots-status").textContent = ""; });
$("#b-wait").addEventListener("change", () => { $("#bots-status").textContent = ""; });

$("#start-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const body = {
    name: $("#f-name").value,
    map: $("#f-map").value,
    network: $("#f-network").value,
    maxPlayers: parseInt($("#f-max").value, 10),
    port: parseInt($("#f-port").value, 10) || 0,
    rconPassword: $("#f-rcon").value,
    secure: $("#f-secure").checked,
    botsEnabled: $("#f-bots").checked,
    botQuotaMode: $("#f-bot-mode").value,
    botQuota: parseInt($("#f-bot-quota").value, 10) || 8,
    botDifficulty: parseInt($("#f-bot-diff").value, 10),
    botWaitForPlayer: $("#f-bot-wait").checked,
  };
  $("#start-btn").disabled = true;
  $("#start-status").textContent = "Starting server...";
  $("#start-status").classList.remove("err");
  try {
    await api("POST", "/api/start", body);
  } catch (err) {
    $("#start-btn").disabled = false;
    $("#start-status").textContent = "";
    await msgbox("Start Dedicated Server", err.message);
  }
});

// ---- boot ----------------------------------------------------------------------------------------

api("GET", "/api/session").then((s) => {
  if (s && s.auth === false) {
    for (const el of document.querySelectorAll('[data-action="logout"]')) el.hidden = true;
  }
  connect();
}, () => {});
