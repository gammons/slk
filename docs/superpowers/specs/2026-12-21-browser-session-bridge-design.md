# Browser-session sign-in bridge (`slk --add-workspace --login`)

## Problem

slk authenticates with the web client's credential pair, an `xoxc-` token and
the `d` cookie. It gets them from the Slack desktop app or, through
`slk --add-workspace --browser`, from a pasted browser session: DevTools
"Copy as cURL", or an `xoxc-` token plus the HttpOnly `d` cookie extracted by
hand. On workspaces whose session policy signs users out often, both paths
mean repeating the whole dance; the manual `--browser` flow is also error-prone
and awkward on a machine without a local desktop browser.

Real OAuth is not an option: it issues `xoxp-`/`xoxb-` tokens, which cannot
drive the browser-protocol engine, and managed orgs gate app installs.

## Design: the browser holds the session, slk reuses it

Modern Slack no longer embeds `api_token` (the `xoxc-` token) in workspace
page HTML, so a `d` cookie alone is not enough for a fresh sign-in. The
browser's own Slack client already holds both credentials:

- the HttpOnly `d` cookie, readable by an extension with `cookies`;
- `localConfig_v2` in a Slack tab's `localStorage`, whose `teams[teamID].token`
  entries are the workspace `xoxc-` tokens, readable from open Slack tabs
  with `scripting` (no persistent content scripts).

The extension reads those two values from the user's normal browser and hands
them to slk over an HMAC-authenticated loopback listener. slk validates the
pair with `auth.test` and saves it. The extension is self-built and loaded
locally, not published to a browser store. No browser window is opened or
driven, no Go browser automation dependency is needed, and the user's normal
browser keeps SSO/2FA where they already live.

`slackclient.WorkspaceDomains` is still used to check that the `d` cookie is a
live session (a dead cookie gets an empty launcher page), but the extension
flow does not scrape `MintToken` from workspace HTML. That path remains only
as a best-effort fallback for older workspaces.

### Pairing and transfer (`internal/browserbridge`)

- slk keeps a random 32-byte pairing secret in
  `~/.local/share/slk/browser-bridge.json` (`0600`), created by
  `Ensure`/`prepareBrowserBridge`.
- The extension is embedded in the slk binary and written by
  `InstallExtension` to `~/.local/share/slk/browser-extension/{chrome,firefox}`
  by `slk --browser-extension` (and on first `--login`). The Chrome and
  Firefox manifests differ only in the background declaration (MV3 service
  worker vs event-page scripts).
- The extension requests only `cookies` + `storage` + `scripting` and host
  access to `*.slack.com` and `127.0.0.1`. It has no persistent content
  scripts. Its popup stores the pairing code; its background reads the `d`
  cookie with `cookies.getAll({name: "d"})` (works for HttpOnly cookies) and
  reads `localStorage.getItem("localConfig_v2")` from open Slack tabs with
  `scripting.executeScript`, parsing only valid `{teamID: xoxcToken}` entries.
- While waiting, slk listens on `127.0.0.1:38917` (`browserbridge.Listen`).
  Handshake:
  1. extension → `GET /hello?nonce=<random>`; slk returns
     `HMAC-SHA256(secret, "slk-bridge-server:"+nonce)`;
  2. extension verifies that proof before revealing anything;
  3. extension → `POST /session` with `{cookie, tokens, nonce, proof}` where
     `proof` is `HMAC-SHA256(secret, message)` and `message` is
     `"slk-bridge-session:"+nonce+"\n"+cookie` followed by
     `"\n"+teamID+"="+token` for every token in sorted team-ID order;
  4. slk verifies the proof, validates the `xoxd-…` cookie and each
     `xoxc-…` token, and delivers the newest `Session` to the waiting flow.
- A local process without the secret cannot make the extension send the
  session, and cannot feed slk a session. The listener only exists during a
  login/renewal wait.
- The listener is loopback-only on the slk host. For a remote slk host (SSH or
  a container) with the browser on another machine, the user copies the
  generated extension directory to the browser machine and forwards port
  `38917` while signing in or renewing (`ssh -L 38917:127.0.0.1:38917`, or a
  loopback port publish for a container, combining both for a remote
  container). A container keeps slk's data directory on a persistent volume
  so the pairing secret survives restarts.
- Extension triggers: `cookies.onChanged` for Slack's `d` cookie, Slack tab
  updates (`tabs.onUpdated` on completion or URL change), and the popup's
  "Send Slack session now". If slk is reachable but the session has the
  cookie and no workspace tokens yet (the Slack client is still starting),
  the extension retries briefly so a workspace that finishes loading hands
  its token over without the user clicking anything.

### Onboarding (`slk --add-workspace --login`)

Runs `loginFlow`: ensure config/extensions, show install/pairing instructions
on first setup, start listener, open `https://app.slack.com/` in the default
browser, and feed each received session to `WorkspaceDomains` until the cookie
is live. If the cookie is live but the extension has no workspace token yet,
the flow keeps waiting and tells the user to open a workspace in the browser
(so Slack boots its client and writes `localConfig_v2`) or click the
extension's send button. Tokens from the session are validated with
`auth.test`; only workspaces with accepted tokens reach the picker, and only
the selected workspaces are saved, with `Source = "login"`. Stale pushes from
before sign-in are ignored and the flow keeps waiting (five-minute timeout).

A pasted cURL or `xoxc` + `d` cookie in `--browser` still works. A bare `d`
cookie paste in `--browser` is a legacy fallback that tries `WorkspaceDomains`
and `MintToken`; when modern Slack yields no token it reports that clearly and
points at cURL/`xoxc` or the browser extension.

### Renewal at startup (`healLoginTokens`)

1. Check each self-managed token (`Source` browser or login) with `auth.test`.
   Only Slack auth refusals count as signed out; network errors do not.
2. Try minting from the token's saved `d` cookie and validating. This is
   silent and browser-free; on modern Slack it is best-effort and usually
   fails because the workspace page no longer embeds `api_token`.
3. If the saved cookie does not renew it and the bridge config is paired, on a
   terminal ask once, then open the browser and wait for a session from the
   extension. Each expired workspace is renewed from the session's token for
   its team ID plus the session cookie (or, for older workspaces, from a
   genuinely new cookie through `MintToken`). A renewed token must match the
   old team ID and user ID (from `auth.test`) and keeps its source; a saved
   token without a recorded user ID requires explicit confirmation before a
   renewal replaces it. Stale or token-less pushes leave the flow waiting;
   nothing renewed is left unchanged.
4. Each session check is bounded by a context deadline on `auth.test` (15s),
   so a proxy that accepts the connection and never answers cannot stall
   startup.

## Non-goals

Automating IdP credentials/MFA (the browser's SSO session is reused instead);
publishing the extension to browser stores (it is self-built and loaded
unpacked or as a temporary add-on); reading other browser cookies; reading
Slack message content or any localStorage key other than `localConfig_v2`;
re-auth inside the running TUI.

## Tests

- `internal/browserbridge`: config creation/permissions/corruption, HMAC
  handshake accept/reject/tampered tokens, newest-session delivery, map-order
  independent proof, embedded manifests and files for Chrome and Firefox
  (least-privilege permissions, no content scripts).
- `cmd/slk`: healer order (saved cookie first, one browser request for all
  workspaces, extension token map by team ID, retries on stale/token-less
  pushes, no/network/team-mismatch cases, source preserved),
  `workspaceTokensFromSession`, `mintWorkspaceTokens` legacy fallback,
  `loginFlow` (waiting past dead cookies and missing/refused tokens, selecting
  only chosen workspaces), `waitForBridgeSession` against a real loopback
  listener, `prepareBrowserBridge` idempotence, `--browser` cURL/token parsing
  and bare-cookie path.
