// The slk browser bridge extension reads Slack's `d` session cookie and the
// xoxc workspace tokens Slack's web client keeps in localStorage
// (localConfig_v2), and sends them to slk's loopback listener only after slk
// proves it knows the pairing secret. It never drives Slack and has no
// persistent content scripts.
const api = globalThis.browser ?? globalThis.chrome;
const BRIDGE_PORT = 38917;
const TEAM_ID_RE = /^[A-Za-z0-9_-]{1,64}$/;
const TOKEN_RE = /^xoxc-[A-Za-z0-9_-]+$/;
const MAX_TOKENS = 100;
const MAX_TOKEN_LEN = 4096;

function toHex(bytes) {
  let out = "";
  for (const b of bytes) out += b.toString(16).padStart(2, "0");
  return out;
}

async function hmacHex(secret, message) {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey(
    "raw", enc.encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]
  );
  const sig = await crypto.subtle.sign("HMAC", key, enc.encode(message));
  return toHex(new Uint8Array(sig));
}

function makeNonce() {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return toHex(b);
}

function isSlackHost(host) {
  const h = String(host || "").replace(/^\./, "").toLowerCase();
  return h === "slack.com" || h.endsWith(".slack.com");
}

function isSlackURL(url) {
  if (typeof url !== "string") return false;
  try {
    const u = new URL(url);
    return u.protocol === "https:" && isSlackHost(u.hostname);
  } catch (_) {
    return false;
  }
}

// Slack sets its `d` cookie on .slack.com, but a few flows scope it to a
// workspace or app host. Ask for every cookie named d the extension has host
// access to and prefer the widest-domain one so the launcher and every
// workspace page accept it.
async function slackCookie() {
  const cookies = (await api.cookies.getAll({ name: "d" })) || [];
  const usable = cookies.filter((c) =>
    c && typeof c.value === "string" && c.value.startsWith("xoxd-") && isSlackHost(c.domain)
  );
  if (!usable.length) return null;
  const rank = (c) => {
    const d = String(c.domain || "").replace(/^\./, "").toLowerCase();
    if (d === "slack.com") return 0;
    if (d === "app.slack.com") return 1;
    return 2;
  };
  usable.sort((a, b) => rank(a) - rank(b));
  return usable[0];
}

async function pairingSecret() {
  const got = await api.storage.local.get("slkBridgeSecret");
  return (got.slkBridgeSecret || "").trim();
}

// readLocalConfig is injected into a Slack tab by scripting.executeScript.
// Slack's web client keeps its xoxc tokens under localConfig_v2 in the page's
// localStorage; only that one key is read.
function readLocalConfig() {
  try {
    return window.localStorage.getItem("localConfig_v2") || "";
  } catch (_) {
    return "";
  }
}

function parseTokens(raw, out) {
  if (!raw) return;
  let cfg;
  try {
    cfg = JSON.parse(raw);
  } catch (_) {
    return;
  }
  const teams = cfg && cfg.teams;
  if (!teams || typeof teams !== "object") return;
  for (const [id, team] of Object.entries(teams)) {
    if (Object.keys(out).length >= MAX_TOKENS) return;
    if (!TEAM_ID_RE.test(id) || !team || typeof team !== "object") continue;
    const tok = team.token;
    if (typeof tok !== "string" || tok.length > MAX_TOKEN_LEN || !TOKEN_RE.test(tok)) continue;
    out[id] = tok;
  }
}

async function readTabConfig(tabId) {
  const attempts = [
    { target: { tabId }, func: readLocalConfig },
    // Fallback for browsers/versions where an isolated world's localStorage is
    // not the page's own.
    { target: { tabId }, func: readLocalConfig, world: "MAIN" },
  ];
  for (const opts of attempts) {
    try {
      const results = await api.scripting.executeScript(opts);
      for (const r of results || []) {
        if (r && typeof r.result === "string" && r.result) return r.result;
      }
    } catch (_) {}
  }
  return "";
}

// slackTokens reads xoxc tokens from every open Slack tab. Slack may keep
// localConfig_v2 under app.slack.com or a workspace origin, and only an origin
// with an open tab can be read through scripting.
async function slackTokens() {
  const out = {};
  let tabs = [];
  try {
    tabs = (await api.tabs.query({})) || [];
  } catch (_) {
    return out;
  }
  for (const tab of tabs) {
    if (!tab || typeof tab.id !== "number" || !isSlackURL(tab.url)) continue;
    const raw = await readTabConfig(tab.id);
    if (raw) parseTokens(raw, out);
  }
  return out;
}

function sortedTokenIDs(tokens) {
  return Object.keys(tokens).sort();
}

// sessionMessage mirrors browserbridge.sessionProofMessage: the nonce, the
// cookie and the sorted team ID=token lines, separated by newlines.
function sessionMessage(nonce, cookie, tokens) {
  let msg = "slk-bridge-session:" + nonce + "\n" + cookie;
  for (const id of sortedTokenIDs(tokens)) {
    msg += "\n" + id + "=" + tokens[id];
  }
  return msg;
}

async function pushSession() {
  const secret = await pairingSecret();
  if (!secret) return { ok: false, error: "Not paired with slk yet." };

  const cookie = await slackCookie();
  if (!cookie) {
    return { ok: false, error: "No Slack session found. Sign in to Slack in this browser first." };
  }
  const tokens = await slackTokens();

  const nonce = makeNonce();
  const base = `http://127.0.0.1:${BRIDGE_PORT}`;
  let hello;
  try {
    hello = await fetch(`${base}/hello?nonce=${encodeURIComponent(nonce)}`, { cache: "no-store" });
  } catch (_) {
    return { ok: false, error: "slk is not waiting for a browser session." };
  }
  if (!hello.ok) return { ok: false, error: "slk refused the bridge handshake." };

  const serverProof = (await hello.text()).trim();
  if (serverProof !== await hmacHex(secret, "slk-bridge-server:" + nonce)) {
    return { ok: false, error: "The local listener could not prove it is slk." };
  }

  const proof = await hmacHex(secret, sessionMessage(nonce, cookie.value, tokens));
  let res;
  try {
    res = await fetch(`${base}/session`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cookie: cookie.value, tokens, nonce, proof }),
    });
  } catch (_) {
    return { ok: false, error: "Could not reach slk." };
  }
  if (!res.ok) return { ok: false, error: "slk rejected the session." };
  return { ok: true, hadTokens: Object.keys(tokens).length > 0 };
}

// When Slack has the cookie before its client has written localConfig_v2, slk
// is reachable but the session carries no workspace tokens yet. Retry briefly
// so a workspace that finishes loading hands its token over without the user
// clicking anything. A later trigger supersedes an earlier retry loop.
let pushGeneration = 0;
async function pushWithRetries() {
  const gen = ++pushGeneration;
  const delays = [0, 1200, 2500, 5000, 8000];
  for (const delay of delays) {
    if (gen !== pushGeneration) return;
    if (delay) await new Promise((resolve) => setTimeout(resolve, delay));
    if (gen !== pushGeneration) return;
    const res = await pushSession();
    if (!res || !res.ok || res.hadTokens) return;
  }
}

api.cookies.onChanged.addListener((change) => {
  const c = change.cookie;
  if (c && c.name === "d" && isSlackHost(c.domain) && !change.removed) {
    pushWithRetries();
  }
});

api.tabs.onUpdated.addListener((_tabId, changeInfo, tab) => {
  if (!tab || !isSlackURL(tab.url)) return;
  if (changeInfo.status === "complete" || (changeInfo.url && isSlackURL(changeInfo.url))) {
    pushWithRetries();
  }
});

api.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  if (message && message.type === "slk-send-session") {
    pushSession().then(sendResponse).catch((err) => sendResponse({ ok: false, error: String(err) }));
    return true;
  }
});
