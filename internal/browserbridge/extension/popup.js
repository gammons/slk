const api = globalThis.browser ?? globalThis.chrome;
const secretInput = document.getElementById("secret");
const statusEl = document.getElementById("status");

function setStatus(text) {
  statusEl.textContent = text;
}

async function init() {
  const got = await api.storage.local.get("slkBridgeSecret");
  if (got.slkBridgeSecret) {
    secretInput.value = got.slkBridgeSecret;
    setStatus("Paired with slk.");
  } else {
    setStatus("Not paired yet. Run slk --browser-extension for a pairing code.");
  }
}

document.getElementById("save").addEventListener("click", async () => {
  const secret = secretInput.value.trim();
  if (!secret) {
    setStatus("Paste the pairing code first.");
    return;
  }
  await api.storage.local.set({ slkBridgeSecret: secret });
  setStatus("Saved. Sign in to Slack in this browser, then send the session.");
});

document.getElementById("send").addEventListener("click", async () => {
  const secret = secretInput.value.trim();
  if (secret) await api.storage.local.set({ slkBridgeSecret: secret });
  setStatus("Sending...");
  try {
    const res = await api.runtime.sendMessage({ type: "slk-send-session" });
    if (res && res.ok) {
      setStatus(res.hadTokens
        ? "Session sent to slk."
        : "Session cookie sent, but no workspace token yet. Open a workspace in Slack, then send again.");
    } else {
      setStatus((res && res.error) || "Could not send the session.");
    }
  } catch (err) {
    setStatus("Could not send the session: " + err);
  }
});

init();
