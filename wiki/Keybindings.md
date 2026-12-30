# Keybindings

| Key | Mode | Action |
|---|---|---|
| `j` / `k` | Normal | Move down/up in channel list or messages |
| `h` / `l` | Normal | Switch focus between panels; `h` from the sidebar focuses the workspace rail |
| `Tab` / `Shift+Tab` | Normal | Cycle focus |
| `Enter` | Normal (sidebar) | Open the selected channel, the Threads view, the Drafts view, or the Activity view (focus moves to the messages pane; `[sidebar] enter_keeps_focus = true` keeps it in the sidebar), or toggle a section header |
| `j` / `k`, `Enter` | Normal (workspace rail) | Move the rail cursor; switch to that workspace |
| `Space` | Normal (sidebar) | Toggle the selected section header (collapse/expand) |
| Click | Normal (sidebar) | The `Find a DM...` box above Direct Messages opens the workspace people search; the `⇅` / `A-Z` control on the Direct Messages header changes its order |
| `Enter` | Normal (message) | Open thread (focus moves to the thread; `[sidebar] enter_keeps_focus = true` keeps it on the messages when the thread fits beside them) |
| `i` | Normal | Enter insert mode |
| `Esc` | Insert / Command | Return to normal mode |
| `:` | Normal | Command prompt (`:ws`, `:marks`, `:sp`, … — see [[Commands]]) |
| `?` / `:help` | Normal | Show every keybinding and `:` command; `/` filters the list; `s` sorts it by key, and `/` then searches the key column only |
| `:version` | Normal | Show the running build's version and commit (`slk --version` also prints the build date) |
| `Tab` / `Shift+Tab` | Command | Complete the command name; press again to cycle through the matches, which the status bar lists beside the prompt |
| `Enter` | Insert | Send message (`[compose] stay_in_insert_after_send = true` keeps insert mode for the next one, except after sending an attachment, which returns to normal mode while it uploads) |
| `Ctrl+P`, `Ctrl+N`, `Ctrl+A`, … | Insert (empty composer) | With `[compose] stay_in_insert_after_send` on and no text, no attachment and no edit in progress, the app's Ctrl shortcuts leave insert mode and act as in normal mode; otherwise they edit the text as before. `Ctrl+W`, `Ctrl+H` and `Ctrl+K` always edit the text, so repeating them to delete never changes mode |
| `Shift+Enter` | Insert | Newline |
| `Ctrl+V` | Insert | Smart paste — image / file path / text (use `Ctrl+V`, not the terminal's `Ctrl+Shift+V`) |
| `:moon` (or any emoji name fragment) | Insert | Emoji autocomplete opens on `:` at a word boundary (start of a line or after whitespace) followed by at least two valid shortcode characters (`a-z`, `A-Z`, `0-9`, `_`, `+`, `-`), and matches anywhere in a name. Use `↑` / `↓` to scroll through matches and `Tab` or `Enter` to insert the highlighted emoji. |
| `Ctrl+U` / `Ctrl+C` | Insert | Clear compose (text + pending attachments); `Ctrl+C` does not open the quit prompt while typing |
| `Ctrl+E` | Insert | Edit the draft in `$VISUAL` / `$EDITOR` (or `compose.editor`) |
| `Ctrl+E` | Normal | Show the currently selected message in `$VISUAL` / `$EDITOR` (or `compose.editor`) |
| `Ctrl+O` | Insert (thread) | Toggle "also send to channel" for the next thread reply |
| `Ctrl+R` | Insert | Show / hide the draft preview: the draft as it will look once sent, above the box. Sending or leaving the box with `Esc` closes it |
| `Alt+Enter` | Insert (thread) | Send thread reply and broadcast to channel (one-shot) |
| `Ctrl+U` / `Ctrl+D` | Normal | Half-page up / down |
| `Up` | Insert | Previous line; on the first line, jump to start of message |
| `Down` | Insert | Next line; on the last line, jump to end of message |
| `gg` / `G` | Normal | Jump to top / bottom |
| `/` | Normal | Search in channel (vim-style; searches cached history of the current channel) |
| `/` | Normal (sidebar) | Filter the channel list by name as you type (case- and accent-insensitive); `Up`/`Down` or `Ctrl+p`/`Ctrl+n` move through the matches, `Enter` opens the highlighted one, `Esc` clears the filter |
| `n` / `N` | Normal | Next / previous search match (wraps) |
| `Ctrl+f` / `Ctrl+/` (or `:search [query]`) | Normal | Search messages across the workspace (Slack-side search) |
| `a` / `A` | Normal | Jump to next / previous unread channel (wraps) |
| `z` / `Z` | Normal | Jump to next / previous channel with a mention badge: @-mentions and unread DMs (wraps) |
| `Ctrl+h` / `Ctrl+l` | Normal | Navigate back / forward through visited channels, returning to the message you were reading when you left (`Ctrl+k` also works) |
| `Esc` | Normal (search active) | Clear active search |
| `m{a-z}` | Normal (message) | Set a session mark on the selected message — lost when slk exits |
| `m{A-Z}` | Normal (message) | Set a persistent mark — survives a restart |
| `m{letter}` | Normal (sidebar) | Mark the highlighted conversation (channel or DM) — jumping to it opens the conversation at its latest message |
| `'{letter}` / `` `{letter} `` | Normal | Jump to a mark: opens the channel, loads history if needed, opens the thread and selects the reply; a conversation mark opens at the latest message |
| `''` / ` `` ` | Normal | Back-jump to where you jumped from; press again to return |
| `p` | Normal (thread open) | Go to the open thread's message in its channel (closes the thread; `''` returns to it) |
| `:marks` | Normal | List every mark in the workspace with its channel and message preview |
| `:delmarks abc` | Normal | Delete marks by letter (`:delmarks a b c` works too) |
| `Backspace` | Marks overlay | Delete the selected mark |
| `Ctrl+f` | Any | Search workspace (Slack server-side; supports modifiers like `from:@user`, `in:#channel`, `before:YYYY-MM-DD`). Typing `in:`, `from:`, `to:` or `with:` lists matching channels or people: `Tab` completes the highlighted (or first) one, `Up`/`Down` highlight, `Esc` hides the list |
| `Ctrl+b` | Any | Toggle sidebar |
| `Ctrl+g` | Normal | Toggle the workspace rail (with it hidden, the status bar shows the active workspace's initials) |
| `Ctrl+]` | Any | Toggle thread panel |
| `[` / `]` | Normal | Narrow / widen the sidebar (saved per workspace) |
| `{` / `}` | Normal | Narrow / widen the thread panel when it is beside the messages (saved per workspace) |
| `f` | Normal | Toggle fullscreen for the focused pane (channel list, messages or thread); while fullscreen, moving focus (`Tab`, `h`/`l`, `Enter`) shows the newly focused pane fullscreen, and closing a fullscreen thread yourself (`Esc`, `q`, `Ctrl+]`) returns to the panes |
| `Enter` | Normal (drafts) | Open the highlighted draft's channel or thread, with the draft in the composer |
| `d` | Normal (drafts) | Delete the highlighted draft (asks first) |
| `:drafts` | Normal | Open the same drafts list as a dialog |
| `Ctrl+a` | Normal | Toggle the Activity view (mentions, thread replies, reactions, DMs) |
| `:activity` | Normal | Open the Activity view |
| `u` | Normal (activity) | Toggle the Activity view's unread-only filter |
| `U` | Normal (activity) | Toggle the selected Activity item read/unread |
| `c` | Normal (activity) | Clear the selected Activity item: it leaves the feed in every Slack client, and stays under "Cleared notifications" in the official one |
| `Ctrl+t` / `Ctrl+p` | Normal | Fuzzy channel finder |
| `P` | Normal | Open a pasted Slack message link: a one-line dialog. Paste with the terminal or `Ctrl+V`; Enter opens an archive permalink (including `?thread_ts=` and an Enterprise Grid alias), Esc cancels |
| `:ws` | Normal | Workspace picker (`[general] workspace_picker_vim_keys = true` opens it with `j`/`k` to move and `/` to filter) |
| `Ctrl+w s` / `:sp` | Normal | Split the focused window into two, one above the other |
| `Ctrl+w v` / `:vsp` | Normal | Split the focused window into two, side by side |
| `Ctrl+w h/j/k/l` | Normal | Focus the window in that direction |
| `Ctrl+w w` | Normal | Cycle through windows |
| `Ctrl+w q` / `:q` | Normal | Close the focused window (not the last one) |
| `Ctrl+w o` / `:only` (`:on`) | Normal | Close every other window |
| `1`–`9` | Normal | Jump to workspace N |
| `r` | Normal (message) | Open reaction picker (`↑`/`↓` or `Ctrl+n`/`Ctrl+p` to move) |
| `R` | Normal (message) | Quick-toggle existing reactions |
| `E` | Normal (message) | Edit your own message |
| `D` | Normal (message) | Delete your own message (with confirmation) |
| `x` | Normal (message) | Remove a link preview from your own message (with confirmation; a choice of previews when there are several) |
| `U` | Normal (message) | Mark selected message and everything newer as unread |
| `S` | Normal (thread) | Save thread to markdown file (`~/.local/share/slk/exports/` or `$XDG_DATA_HOME/slk/exports/`) |
| `M` / `:unfollow` | Normal | Turn off reply notifications for the thread on screen, in every Slack client: the focused thread pane, the highlighted Threads/Activity row, or the selected message's thread. @-mentions still notify |
| `:follow` | Normal | Turn them back on |
| `y` | Normal (message) | Copy message text |
| `Y` / `C` | Normal (message) | Copy message permalink |
| `H` / `:huddle` | Normal | Copy the huddle link of the conversation on screen (channels, DMs, group DMs; the focused thread pane, or the highlighted Threads/Activity row, names the channel) |
| `F` | Normal (message / thread) | Forward selected message using the channel finder; Enter sends, Esc cancels |
| `>` | Normal (message / thread) | Quote the selected message into the focused composer, above any draft, and start typing |
| `O` / `v` | Normal (message) | Open full-screen image preview. An image Slack made no thumbnail for (SVG) is downloaded and opened in the system viewer instead |
| `I` | Normal (message) | Load images on the selected message that `image_loading` held back: shows the hosts it would contact, then `y` loads them, `a` trusts those hosts for the session |
| `/` | Link / file list (`o` / `d` on a message with several) | Filter the list by label or URL; `↑`/`↓` move, Enter picks the highlighted row, Esc clears the filter (Esc or `q` with no filter closes the list) |
| `Esc` / `q` | Preview | Close preview |
| `Enter` | Preview | Open in system image viewer |
| `h` / `←` | Preview | Previous image (when message has multiple) |
| `l` / `→` | Preview | Next image (when message has multiple) |
| Click | Any (on image) | Open full-screen preview |
| `Ctrl+y` | Any | Switch theme |
| `Alt+y` / `Alt+Shift+y` | Normal | Next / previous theme (wraps; saved per workspace) |
| `Ctrl+s` | Any | Set status (Active / Away / DND snooze / Working from home / On vacation / Set a status... / Clear status) |
| `Tab` | Set a status | Pick the status emoji; Enter in the picker returns to the dialog, Esc returns without one |
| `Up` / `Down`, `Ctrl+p` / `Ctrl+n` | Set a status | Choose when the status clears |
| `Enter` / `Esc` | Set a status | Set the status / cancel without changing it |
| `q` | Normal | Close the thread pane (does nothing when none is open) |
| `Q` | Normal | Quit (with confirmation) |
| `Ctrl+c` | Any except Insert | Quit (with confirmation); in Insert mode it clears the active compose |
| `K` | Normal (message) | Show the selected message author's profile |
| `K` | Normal (sidebar) | Show the selected DM's profile, or the selected channel's info (type, members, created date, topic, purpose) |
| `e` | Profile dialog | Copy the email shown in the dialog (or click its 📋) |
| `c` | Profile dialog | Copy the person's huddle link while they are in a huddle Slack named a channel for (or click the 📋 on the "In a huddle" row) |
| `K` / `Esc` / `q` | Profile dialog, channel info | Close |

For `:` commands and slash commands, see [[Commands]].

Custom keybinding overrides are on the roadmap — see [[Tradeoffs and Non-Goals|Tradeoffs-and-Non-Goals]].

## Vi editing in the composer

`Esc` normally leaves the composer. With

```toml
[compose]
vim_mode = true
```

`Esc` puts the composer in vi normal mode instead (`COMPOSE` in the status
bar) and a second `Esc` leaves it. An empty composer still leaves on the first
`Esc`, and `Esc` while editing a message goes to normal mode for that edit. In
compose-normal mode:

| Keys | Action |
|---|---|
| `h j k l` `w b e W B E` `0 ^ $` `gg G` `{ }` `%` `f t F T ; ,` | Motions, with counts |
| `d c y` `gu gU g~` + a motion or text object | Operators: `dd`, `d3w`, `c$`, `yy`, `gUiw` |
| `iw aw iW aW` `i" a" i' a'` `` i` a` `` `i( a( ib` `i[ a[` `i{ a{ iB` `i< a<` | Text objects |
| `x X D C s S Y r ~ J p P` | The usual shorthands |
| `i a I A o O` | Back to insert mode (`3ia<Esc>` repeats the insert) |
| `u` / `Ctrl+R` / `.` | Undo / redo / repeat the last change |
| `Enter` | Send (or save an edit), as in insert mode |
| `Ctrl+E` | Edit the draft in `$VISUAL` / `$EDITOR` |
| Terminal paste | Inserts before the cursor and stays in compose-normal (`u` undoes it) |

Not yet: visual mode, named registers and the system clipboard (`"+y`).
