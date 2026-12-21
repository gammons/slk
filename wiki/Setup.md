# Setup

slk reads your session directly from the **Slack desktop app** — no Slack App,
no admin approval, no OAuth flow, and no tokens to copy. If you don't use the
desktop app, the automated browser extension flow below works on a server, in
a container, or over SSH too (copy the extension to the browser machine and
forward the loopback port; see [Remote or container setup](#remote-or-container-setup)).

## 1. Sign in to the Slack desktop app

Install the Slack desktop app if you haven't already, and sign in to each
workspace you want to use in slk. Native packages, flatpak
(`com.slack.Slack`), and snap installs are all detected on Linux.

## 2. Add your workspaces

```bash
slk --add-workspace
```

Or just run `slk`. Onboarding launches automatically when no workspaces are
configured.

slk detects the workspaces you're signed in to in the desktop app and shows
them in a list. Select the ones you want (all are selected by default) and
you're done.

## Linux secret stores

Slack encrypts its session cookie with a key it keeps in your desktop's secret
store, and Electron picks that store from the desktop session: **KWallet** on
KDE Plasma, **gnome-keyring** (or any other Secret Service provider) elsewhere.
slk reads both, so either one works and there is nothing to configure.

Two cases still need you:

- **"Your system keyring is locked"** — unlock it. On Plasma this means opening
  your wallet in KWallet Manager; PAM normally unlocks it at login, so a locked
  wallet usually means you changed your login password without changing the
  wallet's.
- **"No Slack entry found in your keyring or KWallet"** — Slack stored no key
  at all. This happens when it was launched with `--password-store=basic`, which
  falls back to a hardcoded password instead of a real secret store. Relaunch
  Slack without that flag and sign in again.

The first time slk reads KWallet, KWallet may ask you to grant access to an
application called `slk`. Allow it once and it is remembered.

## Without the desktop app

On a machine without the Slack desktop app (a server, a container, an SSH
session), or without a system keyring to decrypt its session, slk can sign in
from your normal browser's Slack session instead. It offers this on its own
when it cannot read the desktop app. The recommended path is automated: no
DevTools copy/paste, no separate browser window, and no browser automation.

### Automated browser sign-in (recommended)

```bash
slk --browser-extension     # once: writes the extension and prints a pairing code
slk --add-workspace --login
```

`--browser-extension` writes a small self-built WebExtension for
Chrome/Chromium and Firefox into `~/.local/share/slk/browser-extension/`,
creates a pairing secret in `~/.local/share/slk/browser-bridge.json` (`0600`),
and prints install instructions plus the pairing code. The extension is loaded
locally and is not published to a browser store.

1. Load the extension once:

   - Chrome/Chromium: `chrome://extensions`, enable Developer mode, Load
     unpacked → `~/.local/share/slk/browser-extension/chrome`.
   - Firefox: `about:debugging` → This Firefox → Load Temporary Add-on →
     `~/.local/share/slk/browser-extension/firefox/manifest.json`. Firefox
     does not keep temporary add-ons across restarts; reload it after
     restarting Firefox.

2. Open the extension's popup, paste the pairing code, and click **Save**.

3. Run `slk --add-workspace --login`. It starts a loopback listener on
   `127.0.0.1` and opens `app.slack.com` in your default browser. Sign in
   there as usual — SSO and 2FA stay in your browser, so the existing SSO
   session often signs you in with no typing.

4. When the cookie and workspace tokens appear (or the Slack tab loads), the
   extension proves slk's identity with the pairing secret, hands over the `d`
   cookie and the `localConfig_v2` token map, and slk validates them with
   `auth.test`. Pick the workspaces to add.

The extension reads Slack's `d` cookie and the xoxc workspace tokens Slack's
web client keeps in localStorage (`localConfig_v2`) from open Slack tabs,
using `scripting` on demand rather than persistent content scripts. It does
not drive the page. If Slack has the cookie but has not written a workspace
token yet, slk keeps waiting; open a workspace in the browser (or click the
extension's "Send Slack session now") to make Slack write it.

The handshake is HMAC-authenticated in both directions: a local process
squatting on the port without the secret cannot make the extension send the
session and cannot submit a session to slk. The listener exists only while
slk is waiting for a session.

#### Remote or container setup

The bridge listens only on `127.0.0.1:38917` on the machine running `slk`, and
the extension always connects to `127.0.0.1:38917` on the browser's machine.
When those differ (slk on a server over SSH, or in a container):

1. Run `slk --browser-extension` on the slk host, copy its
   `~/.local/share/slk/browser-extension/` directory to the browser machine,
   and load the extension there. In a container, copy the directory out with
   `docker cp` (or a bind mount). Keep slk's data directory
   (`~/.local/share/slk`) on a persistent volume or mount; an ephemeral
   container generates a new pairing code each time it starts.
2. Paste the pairing code printed on the slk host into the extension popup.
3. Make the browser machine's `127.0.0.1:38917` reach the slk bridge while
   signing in or renewing:
   - **SSH:** from the browser machine, run
     `ssh -L 38917:127.0.0.1:38917 user@server` and keep the tunnel open
     while running `slk`.
   - **Container on the browser's machine:** start the container with the
     port published to loopback, e.g. `docker run -p 127.0.0.1:38917:38917 ...`.
   - **Remote container:** publish the port on the server, then open the SSH
     tunnel from the browser machine to the server.
4. Run `slk --add-workspace --login` on the slk host. If it cannot launch a
   browser over SSH, open `https://app.slack.com/` on the browser machine
   yourself.

Without copying the extension and forwarding the port, the extension cannot
reach the bridge and the flow times out.

At startup slk checks browser-sourced tokens with `auth.test`. Only Slack's
auth refusals count as signed out; network errors do not. An expired token is
first tried from its saved `d` cookie, silently and without a browser; modern
Slack usually no longer embeds that token in the workspace page, so if the
saved cookie does not renew it, slk asks once (on a terminal only) to open
your browser. The extension supplies the fresh cookie and each workspace's
token from `localConfig_v2`, and every signed-out workspace is renewed from
it. A renewed token must be for the same team ID and Slack user ID, so signing
the browser in as another member of the same workspace will not replace the
saved account.

The pairing secret and the browser extension files are as sensitive as the
token files: the secret lets the extension trust slk's listener, and the
extension can read Slack's session cookie and workspace tokens. `slk` never
gets access to your other browser cookies or passwords. After updating slk,
run `slk --browser-extension` again and reload the extension.

### Manual browser-session fallback

If you prefer not to load an extension, `slk --add-workspace --browser` signs
in from a pasted browser session:

```bash
slk --add-workspace --browser
```

1. Open https://app.slack.com in your browser and sign in.
2. Copy Slack's `d` cookie (DevTools > Application > Cookies >
   https://app.slack.com > `d`), or use DevTools > Network, filter on `api/`,
   click a channel, then right click one of the requests > Copy > Copy as
   cURL (the bash, cmd and PowerShell forms all work).
3. Paste it at the prompt and press Enter. Nothing is echoed.

The copied request carries both values slk needs: the `xoxc-` token and the
`d` cookie, which is HttpOnly and cannot be read from the DevTools console. A
bare `xoxc-` token also works; slk then asks for the `d` cookie. A bare `d`
cookie (DevTools > Application > Cookies > https://app.slack.com > `d`) is a
legacy fallback: slk finds the workspaces it serves and tries to mint their
tokens, but modern Slack no longer embeds the token in the workspace page, so
use a cURL paste or the extension above instead. The session is checked with
`auth.test` and saved like any other workspace.

Browser-session tokens keep `Source=browser`; desktop re-minting and the
desktop picker leave them alone, since the desktop app may be signed in to the
same workspace as someone else. At startup slk first tries to renew an expired
token from the saved `d` cookie over HTTP; modern Slack usually needs the
extension above to supply a fresh workspace token. If Slack ended the session
too, run `slk --add-workspace --browser` again or use the extension.

## Removing a workspace

```bash
slk --remove-workspace
```

Interactive picker. This deletes the saved token from
`~/.local/share/slk/tokens/`; your `config.toml` and SQLite cache are left
untouched.

## Multiple workspaces

You can add as many workspaces as you like by running `slk --add-workspace`
again. They all stay connected in parallel for live unread badges: a dot
left of a workspace's initials, in the rail and in the `:ws` picker. Use
`:ws` for the picker, or `1`–`9` to jump directly. Configure rail order
and per-workspace settings in [[Configuration]].

## Token expiry

You don't need to do anything when a token expires. slk re-mints desktop-app
tokens automatically on each launch (and mid-session if needed). Browser
tokens are first tried from their saved `d` cookie; modern Slack usually needs
the browser extension to re-supply the workspace token and cookie after you
sign in. See the auth caveat in [[Tradeoffs and Non-Goals|Tradeoffs-and-Non-Goals]].

## Enterprise Grid

slk reuses the **desktop app's** existing signed-in session (the same session
your admin already sanctioned) rather than a browser session, which avoids the
session-anomaly alerts that browser-token extraction can trigger. If you're on
Enterprise Grid and still hit a sign-out or security alert after adding a
workspace, please file an issue — include your OS and Slack desktop version.
See [#5](https://github.com/gammons/slk/issues/5) for history.
