# Features

## Messaging

- Real-time messages, edits, deletes, reactions, and typing indicators over WebSocket
- Apps' "working" status: "Atlas is working..." under the channel, and the app's own status text ("Atlas Thinking...") in the open thread it is working on
- Edit your own messages (`E`) — reuses the compose box with stash/restore for any in-progress draft
- Delete your own messages (`D`) — centered confirmation overlay with message preview
- Remove a link preview from your own message (`x`): the "x" on Slack's preview card. A confirmation names the preview (one button per preview when the message has several); the card disappears when Slack confirms the change. Works from the messages pane and from a thread reply. Slack decides what it allows, so removing the card of a message you forwarded can be refused.
- Live message updates: an edit, a link preview Slack adds a moment after you post, or a preview you remove all update the message in place. Only a real edit adds the "(edited)" mark.
- Slack markdown rendering (bold, italic, strikethrough, code, blockquotes, links, mentions)
- User mentions in channel and thread content, including forwarded/shared previews, resolve to display names from the workspace cache or in the background and refresh in place. Unresolved users retain their Slack ID; literal `@ID` text is left unchanged.
- Channel mentions in channel and thread content, including forwarded/shared previews, resolve from workspace metadata or in the background—even for accessible public channels you haven't joined—and refresh in place. Resolving a mention does not join the channel or add it to the sidebar. Channels whose names cannot be resolved still show `#unknown`. Failed lookups cool down for 30 seconds before a later request can retry; known names and cache hits bypass the cooldown. Cooldown state stays in memory, with expired records pruned on subsequent lookup failures.
- Emoji shortcodes (`:rocket:` → 🚀), including Block Kit headers/text and button/accessory labels (`:white_check_mark: Resolve` → `✅ Resolve`); plain headers and control labels are not interpreted as markdown. Long headers clip to display width without breaking emoji image placements.
- In image-emoji mode, workspace custom definitions take precedence over built-in names, including when following emoji aliases. Author-status emoji in channel and thread message headers use the same image renderer as the message body. If a status image fails to load, its existing glyph fallback remains visible.
- Day separators (Today, Yesterday, Monday, full date)
- Infinite scroll backfill into SQLite cache
- Search: vim-style in-channel search (`/`, `n`/`N`) over cached history, plus server-side workspace search (`Ctrl+f`) with `from:` / `in:` / `before:` modifiers
- New-message landmark (red `── new ──` line at the unread boundary)
- Mark-as-read synced to Slack on channel entry
- Mark-as-unread (`U`) — rolls the read watermark backward to the selected message; thread replies supported. Inbound `channel_marked` / `thread_marked` events from other Slack clients are reflected live.
- Edited / threaded message indicators
- ANSI-aware wrapping and truncation (no broken color codes mid-line)
- Drag-to-copy: drag the mouse across messages to highlight them; release to copy plain text to the system clipboard via OSC 52
- Copy message text (`y`) and copy permalink (`Y` / `C`) to the system clipboard via OSC 52. On an Enterprise Grid workspace that refuses Slack's permalink API, slk builds the link itself, as Slack's own client does, so copying still works
- Open the selected message in the browser (`B`), through the same permalink: the way to act on what slk cannot, such as a Block Kit select menu (`b` presses buttons only). An interactive message without buttons shows "↗ B to open in Slack"
- Copy huddle link (`H` or `:huddle`) — the `https://app.slack.com/huddle/<TEAM>/<CHANNEL>` deep link Slack's own "Copy huddle link" produces, for the active conversation (channels, DMs and group DMs; a thread copies its parent's). Opening it joins the live huddle or shows Slack's huddle panel for that conversation. The profile dialog (`K`) also offers `c` / a click on the 📋 on the "🎧 In a huddle" row when Slack reported which channel the person's huddle is in.
- Forward a message or thread reply (`F`) — the same fuzzy picker as `Ctrl+t`, limited to joined channels and existing DMs in the current workspace. Enter shares the original permalink with Slack preview unfurling enabled; Esc cancels. Keeps your current channel and draft unchanged. Slack controls preview availability and access to the original message. Pressing Enter on the forwarded message navigates to the original.

## Compose

![Composing a DM to Sam and getting a live reply](https://github.com/gammons/slk/raw/main/docs/assets/demo/compose.gif)

- Multi-line input, `Shift+Enter` for newlines
- External editor (`Ctrl+E`) — opens the draft in `$VISUAL`, then `$EDITOR`, then `[compose] editor` from config; the edited text replaces the draft when the editor exits
- Vi editing in the composer (`[compose] vim_mode`): `Esc` goes to vi normal mode inside the composer, with motions, operators, text objects, counts, undo/redo and `.`; a second `Esc` leaves. See [[Keybindings]]
- Spellcheck in the composer (`[compose] spellcheck = true`): misspelled words get a squiggly underline while you write. Code, links, mentions and emoji codes are skipped, and people's names and your own word list count as correct. US English is built in; other languages use an installed Hunspell dictionary. See [[Configuration]]
- Inline `@mention` autocomplete (resolves to `<@UserID>` on send)
- Special mentions: `@here`, `@channel`, `@everyone`
- Bracketed paste — paste multi-line text from the system clipboard without it being interpreted as keystrokes
- Smart paste (`Ctrl+V`) — pastes a clipboard image as an attachment, or a copied file path as an attached file, or falls through to text. Multiple attachments + caption send together via Slack's V2 file-upload API. Note: use `Ctrl+V` (not your terminal's `Ctrl+Shift+V` paste shortcut) — terminal-initiated paste only delivers text, never image bytes.
- CommonMark in compose: type `**bold**`, `~~strike~~`, `[label](url)`, `- list items`, `1. numbered`, or fenced ```code blocks``` and slk converts them on send to Slack's mrkdwn + rich_text format. Already-mrkdwn syntax (`*bold*`, `_italic_`, `~strike~`) passes through unchanged and receives the corresponding rich-text styling.
- Unsent drafts stay with their conversation. Text and attachments are kept separately for each workspace, channel, DM and thread, and come back when you switch to it again. With `[compose] sync_drafts` (the default) the text is also Slack's own draft for that conversation: saved while you type, restored when you open it, and listed in the Drafts view. Attachments stay in memory until you send or remove them. While a file upload is in progress, navigation that would switch the composer is refused, so the upload's caption and attachments stay with the conversation they were sent from.

## Tables

- Slack `table` blocks render as aligned columns with a header rule, honouring each column's left/center/right alignment, in their place within the message. Bots that post Markdown tables (Slack turns them into `table` blocks) show the full message, including the text after the table. A table that follows a header or section is drawn after it, and tables inside link-unfurl attachments render too. Emoji in cells show as glyphs; bold, italics and links show as plain text

## Images

- Inline image attachments render automatically in the messages pane: kitty graphics protocol on capable terminals (kitty, ghostty, recent WezTerm), sixel on foot/mlterm and on any terminal that advertises sixel in its DA1 reply (xterm with sixel support, DomTerm, toyterm, …), half-block (`▀`) fallback everywhere else. Several images in one message sit side by side and wrap onto the next row when the next image does not fit; a single image keeps its usual size, and each image still opens on its own
- User avatars use the same image path as inline images for sharper pixels: kitty graphics on capable terminals, sixel on sixel terminals, and half-block elsewhere (or for a sixel avatar the pane edge cuts). Long author names wrap in full beside the avatar when the pane narrows; the avatar's two rows stay contiguous, and the message body starts below the complete header. Timestamps stay whole when they fit on a header line, so selection can add the date when space allows without changing the row count. The profile dialog draws the same avatar as a sixel image on sixel terminals (blank cells in the card's text, placed by the painter like the panes'), and as half-block elsewhere.
- Click any inline image (or press `O` on the selected message) for a full-screen in-app preview
- `Enter` from the preview launches the OS image viewer
- Lazy-loaded: images download only as they scroll into view
- LRU cache at `~/.cache/slk/images/` (default 200 MB cap)
- Inside tmux, slk falls back to half-block to avoid pixel-protocol pass-through pitfalls
- Images from outside Slack are not fetched until you allow them: a link-preview or Block Kit image hosted anywhere but Slack's own CDN shows `[image from <host> not loaded · I to load]`, and `I` asks before contacting the host (which would learn your IP address and when you read the message). `[general] image_loading = "confirm"` asks for every image, `"off"` never loads message images; `trusted_image_hosts` adds hosts (and their subdomains; `*.example.com` = `example.com`) to load without asking (`["*"]` trusts all hosts)
- Image decoding is bounded (32 MB download, 25 megapixels), so an image that declares a huge canvas cannot exhaust memory
- Configurable via `[appearance] image_protocol` (`auto` / `kitty` / `sixel` / `halfblock` / `off`) and `max_image_rows`

See [[Terminal Compatibility|Terminal-Compatibility]] for which protocol your terminal supports.

## Threads

![Opening a deploy thread, a live reply arriving, and replying in the thread](https://github.com/gammons/slk/raw/main/docs/assets/demo/threads.gif)

- Opens beside the channel (at least 80 columns wide) with `Enter`, toggled
  with `Ctrl+]`. On terminals too narrow to fit both panes, the thread and
  channel stack instead: only one is shown at a time, and focus decides which
  — `Tab` / `Shift+Tab` switch between them, `Esc` or `q` closes the thread.
  The header is a breadcrumb naming the channel, the thread's author, and the
  reply count (e.g. `# general › Thread from alice · 2 replies`).
- Full screen: `f` gives the focused pane (the thread, the channel or the
  channel list) the whole terminal; `f` again returns to the panes.
- Live thread reply routing, real-time updates
- Emoji images in the thread parent render even when there are no replies; they do not depend on another message having uploaded the image first.
- Also send to channel: `Ctrl+O` while composing a thread reply toggles Slack's
  "Also send to #channel" broadcast (`reply_broadcast=true`), and `Alt+Enter`
  sends with broadcast in a single keystroke. An accent-colored
  `↪ also send to #channel` line under the input shows when it's armed; the
  toggle is non-sticky (cleared after send or when opening another thread).
- Closes on channel switch
- **Threads view** (`⚑ Threads` at top of sidebar): scrollable list of every
  thread you authored, replied to, or were @-mentioned in for the active
  workspace. Unread first, then newest activity. Selecting a thread opens
  it in the side panel; the list re-ranks live as new replies arrive.
  `M` (or `:unfollow`) turns off a thread's reply notifications in every
  Slack client and takes it off the list; `:follow` turns them back on.
  v1 is computed from the local SQLite cache, so threads from channels
  you have not yet opened in slk will not appear until they are seen.

## Drafts

- **Drafts view** (`✎ Drafts` in the sidebar, directly below Threads): the
  active workspace's Slack drafts, newest first. The count beside the row is
  how many there are, drawn like the Threads unread count, and hidden when
  there are none. Open it from the sidebar. With `[compose] sync_drafts` off
  the row stays and selecting it says so.
- Each row names the conversation (`#channel`, a DM, or `#channel › thread`),
  how long ago it changed, and one line of the draft. A scheduled draft, one
  with files, or one saved from the composer is marked.
- `j` / `k`, `gg` / `G` and paging move the selection the same way as the
  Threads view. `Enter` opens that channel or thread with the draft in the
  composer. `d` asks before deleting it. With nothing to list, the pane says
  `no drafts`, the same shape as the Threads view's `no threads`.
- `:drafts` opens the same list as a dialog (Enter jumps, `d` deletes, Esc
  closes).

## Activity

- **Activity view** (`◉ Activity` in the sidebar, below Drafts): the same
  feed as the Activity tab in the official client — @mentions (including
  `@here`/`@channel`, user groups and keywords), replies in threads you
  follow, reactions to your messages, and DMs. Open it from the sidebar,
  with `Ctrl+a` (which toggles back to your channel), or with `:activity`.
- Each item is a card: who, what happened and where (`Mention in #general`,
  `Reacted in DM`, `Thread in ◆ private`), how long ago, and an unread dot,
  over the message itself — rendered like the message pane, with emoji,
  mentions and channel links. Reactions lead with the emoji; DMs are headed
  by the other person, and your own latest message reads `You: …`
- `Enter` opens the item: a thread reply opens the thread in the side panel,
  anything else jumps to the message in its channel
- `u` toggles unread-only (filtered by Slack, not locally)
- `c` clears the selected item, as Clear does in the official client: it leaves
  the feed in every Slack client
- Shows the 50 most recent items. The sidebar badge counts the unread ones;
  it refreshes when the workspace connects, when you switch workspaces,
  whenever you open the view, and while it is open when the badge changes

## Reactions

![Teammates' reactions arriving live, then adding one with the reaction picker](https://github.com/gammons/slk/raw/main/docs/assets/demo/reactions.gif)

- Search-first picker overlay (`r`) with frecent emoji
- Quick-toggle nav across existing pills (`R`, then `h/l/Enter`)
- Pill-style display (green = yours, gray = others)
- Optimistic UI, deduped against the WebSocket echo

## Channels & Workspaces

![A workspace's unread badge lighting up in the rail, then switching to it](https://github.com/gammons/slk/raw/main/docs/assets/demo/workspaces.gif)

- Three-panel layout: workspace rail, channel sidebar, message pane
- Public (`#`), private (`◆`), DM (`●`/`○` for presence, `⊘` while the other person is in Do Not Disturb), and group DM channels
- Starred/favourite conversations get their own **Starred** section: Slack stars from Slack-native sections, and Matrix rooms tagged `m.favourite` (shown live from any client). Within Starred, channels come before people and apps, and starred rows stay visible when staleness filtering is on.
- **Slack-native sidebar sections** — slk reads your sections directly from Slack and reflects them live: section names, emoji, linked-list order, and channel/DM membership are kept in sync via the same WebSocket events the official client uses. Reorder, rename, create, or delete sections in any other Slack client; slk catches up within a couple seconds. Read-only: section editing still happens in the official client. Falls back to glob-based config sections when disabled or if the API is unavailable.
- Direct Messages are ordered by recent activity (unread first), as in Slack. The Direct Messages header's `⇅` / `A-Z` control switches between recent and alphabetical order for the session; `[sidebar] sort_dms_by_recency = false` starts alphabetical.
- Channels follow your Slack sidebar setting: sorted by recent activity when Slack sorts them that way, with unread channels first when Slack shows unreads at the top, and alphabetically otherwise. `[sidebar] sort_channels = "recent"` or `"alphabetical"` overrides it.
- The **Find a DM...** box above Direct Messages searches the active workspace's people, regardless of the sidebar's inactivity filter, including people slk has never shown before, through Slack's own people search. Rows show a coloured initial and presence; Enter opens the conversation. `Ctrl+N` keeps its multi-recipient new-message behaviour.
- Collapsible sections — `Enter`/`Space` on a section header toggles it, and slk remembers that the next time it starts. A collapsed header shows aggregate unreads (`▸ Channels •3`). With Slack's sections every section starts expanded; with `[sections.*]` from config the Channels and Apps sections start collapsed, and `collapsed = true|false` on any section (built-ins included, e.g. `[sections."Channels"]`) overrides that. `[sidebar] start_collapsed = true` starts every section collapsed, every time. Opening a channel in a collapsed section shows that channel under the header without expanding the section. With `[sidebar] show_unread_in_collapsed = true` a collapsed section also lists its unread channels, and its header badge still counts them
- `[sidebar] catch_up = true` adds a `⇣ Catch up` row under Activity, like Slack's mobile app: it counts the unread channels and DMs (muted ones aside), and is there only while there are any. `Enter` or a click opens the next one, which marks it read; `a` goes on to the one after
- Live unread indicators: bold + blue dot for unread channels, muted text for read ones, aggregate dot+count on collapsed section headers
- Glob-based config sections (`[sections.*]` in `config.toml`) — used when `use_slack_sections = false` or as a fallback when Slack's API is unreachable. Channel patterns can carry an optional `":<N>"` suffix (e.g. `"eng-general:1"`) to pin order within a section; see [Configuration › Ordering channels within a section](Configuration.md#ordering-channels-within-a-section).
- Deactivated people are hidden like in the Slack desktop client: their DMs leave the sidebar and they are not offered in the new-message picker or `@` / `#` autocomplete, while old messages still show them as authors. The channel finder shows their DM only when you type their name, marked `deactivated`, so you can still read the history; its composer is disabled. Turn it off with `[general] hide_deactivated_users = false`; see [Configuration › Deactivated users](Configuration.md#deactivated-users).
- Fuzzy channel finder (`Ctrl+t` / `Ctrl+p`) — before you type, lists unread conversations first and draws a line under them, then the rest by when you last visited them; shows the channel you open under its collapsed section's header; ranks 1:1 DMs above group DMs when searching by person name
- `/` with the sidebar focused filters the channel list in place as you type; `Enter` opens the highlighted conversation and `Esc` brings the full list back
- Open a Slack message link copied from outside slk (`P`) — a one-line dialog. Paste the permalink (bracketed paste or `Ctrl+V`); Enter opens it the same way `o` opens a link in a message, including a `?thread_ts=` and an Enterprise Grid alias domain, and switches workspace when the link belongs to another one you have configured. An invalid URL stays in the dialog with an error; Esc cancels
- Workspace picker (`:ws`) and direct jump (`1`–`9`)
- `:` command line with Tab completion (`Shift+Tab` goes back) and the matching names listed in the status bar; `:help` (same as `?`) lists every key and command, `:version` shows the running build
- All workspaces stay connected in parallel for live unread badges

## Marks & Navigation

- **Vim-style marks** — `m` + a letter records the selected message; `'` + that letter jumps back to it. A mark captures the channel, the message, and, when set inside a thread, the thread and the reply, so a mark can return you to one message in a 200-reply thread. In the Threads view, a mark records the selected thread.
- **Conversation marks** — with the sidebar focused, `m` + a letter marks the highlighted channel or DM instead of a message; `'` + that letter opens it at its latest message, like opening it from the sidebar. Handy for hopping between a few frequent conversations (`'a` → a teammate's DM, `'b` → `#team`).
- Session vs. persistent, as in vim: lowercase marks (`ma`–`mz`) die with the session, uppercase (`mA`–`mZ`) survive a restart. `persist_all` makes lowercase persist too, non-destructively.
- `''` back-jump — returns you to where you were before the last jump, whether or not it changed channel; press again to toggle back.
- `:marks` overlay — every mark with its channel (`#channel` or `@person`) and a preview of the message (conversation marks have none), rendered from a snapshot taken at mark time, so it works offline and immediately after a restart. Click a row (or press `Enter`) to jump to it, `Backspace` deletes a row, and `:delmarks abc` deletes by letter.
- **Position-aware back/forward** (`Ctrl+h` / `Ctrl+l`) — retraces visited channels and restores the message you were reading when you left each one, rather than dumping you at the newest message.

## Notifications

- OS-level desktop notifications via [beeep](https://github.com/gen2brain/beeep)
- Triggers on DMs, mentions, and configurable keywords
- Optionally on replies in threads you're subscribed to (`on_thread_reply`)
- Suppressed when you're focused on the relevant channel, unless `on_active_channel` is set
- In Matrix mode, enabling notifications also clears the homeserver's master push rule, which otherwise mutes every room
- Suppressed entirely while you're in DND/snooze
- Never for an author you hid with `:suppress` (per conversation or workspace-wide); their messages are not shown either

## Status & DND

- Set self presence (Active / Away) and DND/snooze from `Ctrl+S`
- Standard snooze durations (20m / 1h / 2h / 4h / 8h / 24h / until tomorrow morning) plus custom minutes
- Workspace status presets (Working from home / On vacation) and Clear status, independent of presence — picking Active/Away never clears an existing status. Per-workspace, like presence and DND.
- Set any status from `Ctrl+S` › "Set a status...": an emoji (Tab opens the emoji picker), up to 100 characters of text (paste with bracketed paste or `Ctrl+V`), and when it clears — Don't clear, 30 minutes, 1 hour, 4 hours, Today or This week. The expiry goes to Slack with the status, so it clears even while slk is closed.
- `Ctrl+S` lists up to five of your recent statuses under the presets, the same list Slack's desktop and mobile apps show. Choosing one sets it again for as long as it lasted the first time. The list is fetched each time the menu opens (the last one shows meanwhile); when Slack can't be reached, no recent statuses are shown.
- Live status segment in the status bar with snooze countdown
- Reflects external state changes — set from the official Slack client or via your own API scripts — in real time over the WebSocket
- Shows other people's state too: their custom status emoji (🎧 instead while they are in a huddle) follows their name on DM rows, message authors and channel-finder rows, `⊘` replaces the presence dot while they are in DND, and an open DM's header shows the full status text and when their DND ends
- Statuses and DND disappear when they expire; a huddle is re-checked every minute, because Slack does not always announce that one ended

## Export

- Save the open thread to Markdown with `S` (see [[Keybindings]])
- Export one channel's messages and threads for a date range, without
  launching the TUI:

  ```sh
  slk export \
    --workspace example-workspace \
    --channel project_alpha \
    --since 2026-04-01 \
    --until 2026-07-01 \
    --timezone America/New_York \
    --output ./project-alpha-export \
    --overlap 14
  ```

  Each conversation (a standalone message, or a thread with its replies)
  becomes one Markdown file, and `index.md` links them by day.
  - `--since` is inclusive and `--until` exclusive, both read as midnight in
    `--timezone` (default: local). `--until` defaults to tomorrow.
  - `--overlap N` widens the range by N calendar days on each side.
  - A reply inside the range is exported even when its thread started
    earlier; the older parent is kept, labelled, as context. Finding those
    threads means scanning the channel's whole earlier history, so a first
    export of a long-lived channel takes a while.
  - `--workspace` takes a slug, team ID or name, and may be omitted with a
    single workspace. `--channel` takes a name or ID. `--output` must be
    empty or absent, and defaults to a folder under the exports directory.

## Connectivity

- Browser-cookie auth (`xoxc` + `d`) — works as any user, no Slack App required
- Direct connection to Slack's internal browser WebSocket protocol
- Auto-reconnect with exponential backoff (1s → 30s)
- Three-state connection indicator in the status bar

## Customization

![Switching between themes with the theme switcher](https://github.com/gammons/slk/raw/main/docs/assets/demo/themes.gif)

- 59 built-in themes (including `ANSI Dark` / `ANSI Light` that inherit your terminal palette)
- Drop-in custom themes (`~/.config/slk/themes/*.toml`)
- Live theme switcher (`Ctrl+y`); `Alt+y` / `Alt+Shift+y` cycle to the next / previous theme
- TOML config for appearance, animations, notifications, and channel sections
- Opt-in IRC-like "compact" style with less padding, no avatars, and same-line usernames via `appearance.compact`
- Deterministic per-user username coloring, opt-in via `colored_usernames`

See [[Configuration]] for the full `config.toml` reference and [[Keybindings]] for the key map.
