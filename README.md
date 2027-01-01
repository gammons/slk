# slk

> **A blazingly fast Slack TUI.**
> Keyboard-driven, beautifully themed, and under 20MB. One static binary. No Electron required.
>
> Marketing site: [getslk.sh](https://getslk.sh) · Docs: [Wiki](https://github.com/gammons/slk/wiki)

![slk demo: navigating channels, live messages, a split window and switching workspaces](docs/assets/demo/hero.gif)

`slk` is a daily-driver replacement for the official Slack desktop client, built in Go with [bubbletea](https://github.com/charmbracelet/bubbletea) and [lipgloss](https://github.com/charmbracelet/lipgloss).

## Why slk?

- **Fast.** Cold start in milliseconds. Render-cached messages. SQLite-backed scrollback. Real-time over WebSocket.
- **Tiny.** ~19 MB on disk. ~60 MB RSS for a live multi-workspace session vs. 500 MB–1.5 GB for the official client. No node_modules, no Chromium, no 1Gb RAM tax.
- **Keyboard-first.** Vim-style modal editing. `j/k`, `h/l`, `i`, `Esc`.
- **Pretty.** 59 built-in themes, lipgloss-styled panels, true-pixel avatars on kitty (half-block fallback elsewhere), emoji shortcodes, day separators, and pill-style reactions.
- **Multi-workspace.** All your workspaces stay connected in parallel. `1`–`9` to instantly jump between them, with live unread badges in the rail.
- **Yours.** TOML config, custom themes, custom channel sections via glob, XDG-compliant paths.

## Highlights

- Real-time messages, edits, deletes, reactions, typing indicators, apps' "working" status
- Inline images (kitty graphics / sixel / half-block fallback) with full-screen preview. Several images in one message sit side by side and wrap to the next row when the pane is too narrow
- Threads side panel + a workspace-wide threads view
- Activity feed: mentions, thread replies, reactions, and DMs in one list, like Slack's Activity tab
- Smart paste: clipboard images, file paths, or text — multiple attachments + caption in one send
- Slack-native sidebar sections, kept live; or glob-based config sections
- Automatic auth from the Slack desktop app — no tokens to copy, no Slack App required
- Vim-style modal keybindings, fuzzy channel finder, workspace picker
- 59 themes + drop-in custom themes, live theme switcher
- OS desktop notifications on DMs, mentions, and configurable keywords

Full feature breakdown: **[Features](https://github.com/gammons/slk/wiki/Features)**

## Quick install

**Homebrew** (macOS and Linux):

```bash
brew install --cask gammons/tap/slk
```

**Arch Linux** (community-maintained [AUR package](https://aur.archlinux.org/packages/slk)):

```bash
yay -S slk
```

**Go:**

```bash
go install -ldflags="-s -w" -trimpath github.com/gammons/slk/cmd/slk@latest
```

For tarballs, `.deb` / `.rpm` / `.apk` packages, Windows, build-from-source, and the Homebrew formula→cask migration note, see the [Installation wiki page](https://github.com/gammons/slk/wiki/Installation).

## Setup

### Slack desktop app

slk reads your session directly from the **Slack desktop app** — no DevTools,
no tokens to copy. Make sure you're signed in to the desktop app, then:

```bash
slk --add-workspace
```

slk lists the workspaces you're signed in to; pick the ones you want and
you're done.

### Browser sign-in (automated, no desktop app)

If you don't use the desktop app — a server, a container, an SSH session, or a
browser-only setup — slk can sign in through your normal browser's Slack
session using a small self-built extension. No DevTools copy/paste, no
separate browser window, and no browser automation.

1. Generate the local extension and pairing code (once):

   ```bash
   slk --browser-extension
   ```

   This writes the unpacked extension for Chrome/Chromium and Firefox under
   `~/.local/share/slk/browser-extension/` and prints a pairing code. The
   extension is loaded locally; it is not published to a browser store.

2. Load the extension:

   - **Chrome/Chromium:** open `chrome://extensions`, enable **Developer
     mode**, click **Load unpacked**, and choose
     `~/.local/share/slk/browser-extension/chrome`.
   - **Firefox:** open `about:debugging#/runtime/this-firefox`, click **Load
     Temporary Add-on**, and choose
     `~/.local/share/slk/browser-extension/firefox/manifest.json`. Firefox
     does not keep temporary add-ons across restarts; reload it after
     restarting Firefox.

3. Open the **slk Browser Bridge** extension popup, paste the pairing code,
   and click **Save**.

4. Add your workspace:

   ```bash
   slk --add-workspace --login
   ```

   slk opens `app.slack.com` in your default browser. Sign in as usual; SSO
   and 2FA stay in your browser. The extension hands slk the `d` cookie and
   the workspace tokens Slack's web client keeps in localStorage
   (`localConfig_v2`), and you pick the workspaces to add.

   If the browser focuses an existing Slack tab and nothing happens, or slk
   says it is waiting for a workspace token, open a workspace in Slack, then
   click the extension icon and choose **Send Slack session now**.

#### Remote or container setup

The bridge listens only on `127.0.0.1:38917` on the machine running `slk`, and
the extension always connects to `127.0.0.1:38917` on the browser's machine.
When those differ (an SSH server, or a container), set up both ends:

1. Run `slk --browser-extension` on the slk host, copy the printed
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
     port published to loopback, e.g. `-p 127.0.0.1:38917:38917`.
   - **Remote container:** publish the port on the server, then open the SSH
     tunnel from the browser machine to the server.
4. Run `slk --add-workspace --login` on the slk host. If it cannot open a
   browser over SSH, open `https://app.slack.com/` on the browser machine
   yourself.

Without copying the extension and forwarding the port, the extension has no
bridge to reach and the flow times out.

When a token expires, slk first tries the saved `d` cookie silently — no
browser needed. Modern Slack no longer embeds the `xoxc` token in the
workspace page, so that path often falls through to the extension: slk asks
once to open your browser, and signing in as usual (SSO/2FA) lets the
extension renew the expired workspaces. Offline is not treated as signed out.
After updating slk, run `slk --browser-extension` again and reload the
extension.

### Manual browser-session fallback

If you prefer not to load an extension, `slk --add-workspace --browser` signs
in from a pasted browser session: "Copy as cURL" any request to `/api/` on
app.slack.com and paste it, or paste an `xoxc-` token plus Slack's `d` cookie.
slk also offers this when it cannot read the desktop app's session. A bare
`d` cookie is still tried as a fallback, but modern Slack no longer embeds
the `xoxc` token in the workspace page, so prefer the browser extension above.

Full walkthrough: [Setup wiki page](https://github.com/gammons/slk/wiki/Setup).

### Matrix (experimental)

slk can also run on a [Matrix](https://matrix.org) account, with end-to-end
encryption and key backup, through gomuks' hicli on mautrix-go:

```bash
slk --matrix
```

The first run asks for your Matrix ID and logs in, through the browser where
the homeserver supports it (next-gen auth), otherwise with a password. Then
it verifies this device with your recovery key, or sets up cross-signing and
key backup for a new account. If another client set up cross-signing without
a recovery key, slk warns before replacing it.
Spaces appear in the workspace rail, Home holds
rooms outside any space, and rooms tagged `m.favourite` appear in their own
Starred section, like Slack's stars. Bridged chats (Signal, Google Messages)
show delivery and read ticks on your own messages. `/leave` leaves the room on
screen, and `/leave space` leaves the space on screen (its rooms stay, under
Home or another space they are in). `slk --matrix-logout` ends the
session and deletes its local data in `~/.local/share/slk/matrix/`. The Matrix
side uses the same `config.toml` and themes as Slack. For now one slk process
runs either Slack or Matrix, not both.

To connect several Matrix accounts at once, name them in `config.toml`:

```toml
[matrix]
accounts = ["personal", "work"]
```

Each account's workspaces join the rail, the first account's open at startup,
and each new account logs in on the next `slk --matrix`. An account's data
lives in `~/.local/share/slk/matrix/<name>/`; the account you used before
naming any moves into the first one's directory, still logged in.
`slk --matrix-logout <name>` logs one out.

Building from source with `go build` or `go install`? Add
`-tags goolm,sqlite_fts5` to include Matrix; `make build`, the release
binaries and the Nix package already do.

## Debugging

Set `SLK_DEBUG=1` to enable a comprehensive debug log written to
`slk-debug.log` in the current working directory. The file is
**truncated each run**, so reproduce the issue, quit slk, then copy
the file before relaunching. Log lines are categorized
(`[cache]`, `[imgfetch]`, `[imgrender]`, `[ws]`, `[general]`) so
`grep '\[cache\]' slk-debug.log` slices to one focus area.

## Documentation

Everything lives in the [**wiki**](https://github.com/gammons/slk/wiki):

- [Installation](https://github.com/gammons/slk/wiki/Installation) — prebuilt binaries, Go install, build from source
- [Setup](https://github.com/gammons/slk/wiki/Setup) — desktop-app auth, adding workspaces
- [Features](https://github.com/gammons/slk/wiki/Features) — full feature breakdown
- [Keybindings](https://github.com/gammons/slk/wiki/Keybindings) — every key, every mode
- [Commands](https://github.com/gammons/slk/wiki/Commands) — `:` commands and slash commands
- [Configuration](https://github.com/gammons/slk/wiki/Configuration) — `config.toml`, custom themes, XDG paths
- [Terminal Compatibility](https://github.com/gammons/slk/wiki/Terminal-Compatibility) — what each terminal supports, including tmux setup (inline images, unread-title forwarding)
- [Clipboard and OSC 52](https://github.com/gammons/slk/wiki/Clipboard-and-OSC-52) — copy/paste setup notes
- [Tradeoffs and Non-Goals](https://github.com/gammons/slk/wiki/Tradeoffs-and-Non-Goals) — roadmap, caveats, TOS notice
- [Architecture](https://github.com/gammons/slk/wiki/Architecture) — service layout, data layer

## Contributing

Contributions are welcome. A few ground rules:

- **AI-assisted PRs are accepted** — and in fact encouraged — but only if
  they're driven by a **frontier model** (e.g. Claude Opus, GPT-5,
  Gemini Pro) running with **high thinking effort**. Low-effort,
  small-model output that nobody reviewed tends to create more work than
  it saves, and will be closed.
- Ideally, drive the work with the
  [superpowers](https://github.com/obra/superpowers) framework (or an
  equivalent skills/TDD-disciplined workflow). Brainstorm the design
  first, write tests, then implement.
- **For large feature additions, open an issue first.** Before sinking
  time into a big change, file an issue to discuss the idea and approach
  so we can agree on direction. Bug fixes and small improvements can go
  straight to a PR.
- **Feature additions and behavior changes are generally welcome.** If a
  change alters existing behavior, consider making it configurable, and
  we're happy to discuss what the default should be. Features that stay
  out of the way until someone invokes them, like a new `:` command, are
  fine without a setting.
- Whether human- or AI-written, **you are responsible for your PR.**
  Understand the diff, make sure it builds and passes `go vet ./...` and
  `go test ./...`, and be ready to explain your choices in review.
- **Inactive PRs are closed.** A pull request with no activity for 14
 days gets a warning, and it's closed 7 days later (21 days in total)
 unless there's a push, comment or review in the meantime. You can
 reopen it whenever you pick it back up.

## Disclaimer

`slk` is an independent, unofficial project. It is not affiliated with, endorsed by, or sponsored by Slack Technologies, LLC or Salesforce, Inc. "Slack" is a trademark of Slack Technologies, LLC; it is used here only to describe the service this client interoperates with.

slk talks to Slack via the same internal browser protocol the official web client uses. This is unofficial and not sanctioned by Slack — see [Tradeoffs and Non-Goals](https://github.com/gammons/slk/wiki/Tradeoffs-and-Non-Goals#unofficial--tos-caveat) for details.

## License

[MIT](LICENSE) © Grant Ammons

## Star History

<a href="https://www.star-history.com/?repos=gammons%2Fslk&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=gammons/slk&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=gammons/slk&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=gammons/slk&type=date&legend=top-left" />
 </picture>
</a>
