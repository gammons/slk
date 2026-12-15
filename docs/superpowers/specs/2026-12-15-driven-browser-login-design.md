# Driven-browser sign-in (`slk --add-workspace --login`)

## Problem

slk authenticates with the web client's credential pair, an `xoxc-` token and
the `d` cookie. Today it gets them from the Slack desktop app (read from its
profile, re-minted at every start) or from a pasted "Copy as cURL". On a
workspace whose session policy signs users out often, the desktop path needs
the app running and signed in, and the paste path means redoing the DevTools
dance every time; browser-pasted tokens have no renewal at all.

Real OAuth is not an option: it issues `xoxp-`/`xoxb-` tokens, which cannot
drive the browser-protocol engine, and managed orgs gate app installs.

## Design

- `internal/slacklogin` drives a Chromium-family browser over CDP (chromedp)
  on a persistent profile of slk's own (`$XDG_DATA_HOME/slk/browser-profile`,
  0700).
  - `FindBrowser`: `$SLK_BROWSER`, else the first known Chrome/Chromium/Brave/
    Edge binary. A wrong `$SLK_BROWSER` is an error, not a fall-back.
  - The browser's only real job is holding the sign-in. Everything past the
    `d` cookie happens over CDP reads and plain HTTP:
    - Cookies come from `Storage.getCookies` (browser-wide).
    - Tokens come from the web client's `localConfig_v2`, read through
      `DOMStorage.getDOMStorageItems` for the app.slack.com origin — no
      per-tab attach; the browser exposes an origin's storage only while one
      of its pages is open, so tokens seen earlier are accumulated in Go.
    - The workspaces a cookie serves come from slack.com's launcher page
      (`slackclient.WorkspaceDomains`: fetch slack.com with the cookie, read
      the workspace hosts out of it — the page is the launcher for a signed-in
      session). An empty answer means Slack ended the session.
  - `Login`: visible window on app.slack.com. A pre-existing cookie is
    checked against the launcher: live → slk boots each workspace's client
    (navigating to `https://<domain>.slack.com/messages`, which redirects
    into `app.slack.com/client/<team>`) so it writes its token; dead → the
    user signs in, and the new `d` value (a fresh sign-in always issues one)
    starts the same boot. A hand-off page that waits for a click is followed
    through its "use Slack in your browser" link. Five-minute timeout; the
    user closing the window after anything usable is a success; a failed page
    load is retried a bounded number of times and never closes the window.
  - `Harvest`: the same, headless, 75 s. No live session is `ErrNotSignedIn`.
    This is the renewal path: no window, no prompt.
  - The browser is closed gracefully, so it flushes cookies to the profile.
  - The automation flags identity providers refuse are turned off.
- Tokens are saved with `Source = "login"` (`TokenSourceLogin`).
  `Token.SelfManaged()` covers browser and login tokens; `remintTokens` and
  the desktop picker's pre-selection skip both.
- Onboarding (`sessionTokens`): tokens the client wrote are validated with
  `auth.test`; when there are fewer of them than the session names workspaces
  for, the remaining domains are minted from the cookie (the page scrape older
  workspaces still answer). Failures are per workspace, never fatal.
- Startup (`healLoginTokens`, after `remintTokens`): each login token is
  checked with `auth.test`. Only Slack's auth refusals (`invalid_auth`,
  `not_authed`, `token_revoked`, `token_expired`, `account_inactive`) count as
  signed out; a network error does not. A signed-out token is renewed from
  `Harvest` (once per start, hinting the expired workspaces' own domains);
  failing that, on a terminal, the user is asked once and one `Login` window
  serves every signed-out workspace. A renewed token must be for the same
  team ID. Anything not renewed is left as is.

## Non-goals

Re-auth from inside the running TUI; downloading a browser; changing how
often a workspace's policy signs users out.

## Tests

- `slacklogin`: browser lookup order and `$SLK_BROWSER`, `d` cookie
  selection, `Session.Complete`; an opt-in (`SLK_BROWSER_TEST=1`) headless
  run on an empty profile against a real browser.
- `cmd/slk`: `loginHealer` with injected check/harvest/login/ask/mint/auth/
  save (live and foreign tokens untouched, network errors ignored, profile
  renewal without a window, minting from a cookie alone, one window and one
  question for several workspaces, a no, non-interactive, another team's
  session refused), `sessionTokens`, `addWorkspaceMode`, and remint skipping
  login tokens.
