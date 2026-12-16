# Terminal Compatibility

slk works in any modern terminal, but the experience scales with what your
terminal supports. This table summarizes the important capabilities; pick
something from the top of the list for the richest experience.

| Terminal              | Inline images        | True-pixel avatars | OSC 8 links | OSC 52 clipboard | Notes                                                       |
|-----------------------|----------------------|--------------------|-------------|------------------|-------------------------------------------------------------|
| **kitty**             | kitty graphics       | yes                | yes         | yes              | Best overall experience. Older versions may need `clipboard_control write-clipboard`. |
| **ghostty**           | kitty graphics       | yes                | yes         | yes              | Recommended.                                                |
| **Rex**               | kitty graphics       | yes                | yes         | yes              | Built on Ghostty's terminal engine; detected by `TERM_PROGRAM=rex`. |
| **WezTerm**           | kitty graphics       | yes                | yes         | yes              | No unicode placeholders, so slk places the images itself. See [below](#wezterm-emulated-kitty-placement). |
| **foot** (Wayland)    | sixel                | sixel              | yes         | yes              | Best Wayland-native option.                                 |
| **iTerm2 ≥ 3.5**      | half-block           | half-block         | yes         | yes              | Implements kitty graphics but not unicode placeholders, so slk falls back to half-block. |
| **Alacritty**         | half-block           | half-block         | yes (≥0.11) | yes              | Fast and reliable, but no inline images on its own. On Linux (X11/Xwayland), running slk under [termimg](https://github.com/thebanri/limoni/tree/main/apps/termimg) (`termimg slk`) shows them as sixel; termimg runs slk in a pty. |
| **gnome-terminal** (recent) | half-block     | half-block         | yes         | yes              |                                                             |
| **Windows Terminal** (≥ 1.22) | sixel        | sixel              | yes         | yes              | Detected at startup via DA1; the cell size comes from the terminal (`CSI 16 t`). |
| **mlterm**            | sixel                | sixel              | partial     | partial          |                                                             |
| **xterm** (`-ti vt340`) | sixel              | sixel              | yes         | yes              | Detected at startup via DA1; plain `xterm` without the sixel-capable emulation is half-block. |
| **other sixel terminals** | sixel            | sixel              | varies      | varies           | DomTerm, toyterm, contour and friends are picked up by the startup DA1 probe. |
| **screen**            | half-block           | half-block         | no          | no               | No working OSC 52 path; consider switching to tmux.         |

## How the image protocol is picked

With `image_protocol = "auto"` (the default) slk checks, in order:

1. kitty graphics, when the terminal announces itself as kitty, Ghostty,
   Rex or WezTerm, confirmed at startup with a graphics-protocol probe.
2. sixel, for terminals slk recognizes by name (foot, mlterm, iTerm2)
   **or** that answer the startup DA1 query (`CSI c`) with attribute
   `4`. This catches sixel terminals slk has never heard of, including
   xterm built with sixel support, DomTerm and toyterm, and WezTerm when
   its kitty graphics are turned off.
3. half-block (`▀`) otherwise.

If your terminal renders images as chunky half-block mosaics but
`img2sixel` works in it, run slk with `SLK_DEBUG=1` and look for the
`sixel probe:` line in the debug log. Set `image_protocol = "sixel"`
explicitly if the terminal answers DA1 without advertising sixel.

## WezTerm: emulated kitty placement

WezTerm speaks the kitty graphics protocol but not its unicode-placeholder
extension, which slk's kitty renderer is built on (it is how kitty and
Ghostty know where each image goes). So on WezTerm slk does that part
itself: it finds the image cells in every frame it draws, leaves blank
cells there, and places each image over them with an absolute kitty
placement. Emoji (including workspace custom emoji), avatars and inline
images all render as real images this way.

This is chosen automatically (`kitty_placement = "auto"` under
`[appearance]`, see [[Configuration]]). It needs:

- kitty graphics enabled in WezTerm. That is the default; with
  `config.enable_kitty_graphics = false` slk's startup probe gets no
  answer and slk uses sixel instead.
- a known cell size in pixels, from any source in [Cell size](#cell-size)
  except the 8×16 fallback. WezTerm reports it locally. Over a mux or
  ssh domain it may not, and then slk uses sixel.
- no multiplexer between slk and WezTerm (see tmux below).
- not Windows. WezTerm on Windows runs slk behind ConPTY, where this is
  untested, so auto keeps sixel there. `kitty_placement = "emulated"`
  still turns it on.

Run with `SLK_DEBUG=1` and look for the `kitty placement:` lines in the
debug log to see what was picked. `image_protocol = "sixel"` turns it
off. `kitty_placement = "native"` does too, but only after the kitty
probe times out (200 ms). `"emulated"` forces it on another terminal
with the same behaviour.

Text that still shows emoji as glyphs (the compose box, or
`emoji_images = "off"`) uses WezTerm's own width rules, where
`unicode_version` defaults to 9 and `❤️` is one cell wide. Setting
`config.unicode_version = 14` in WezTerm matches slk's widths.

## Cell size

Sixel and kitty images are drawn in pixels, so slk needs the size of one
terminal cell to make an image fill the rows it is given. It uses, in
order: `COLORTERM_CELL_WIDTH` and `COLORTERM_CELL_HEIGHT` when both are
set; the size the terminal reports to the kernel (`TIOCGWINSZ`, not on
Windows); the terminal's answer to the `CSI 16 t` query at startup; and
otherwise 8×16 pixels. The size is read once, so after changing font or
zoom, restart slk. Images that look too small or overlap the text below
them mean the size is wrong; set the two variables to override it.

## Inside tmux

Kitty graphics work inside tmux on kitty and Ghostty as long as tmux
passthrough is enabled:

```tmux
set -g allow-passthrough on
```

Reload tmux for the setting to take effect (`tmux kill-server`, then
reattach). Verify with `tmux show -gv allow-passthrough` — expected: `on`
(or `all`). If passthrough is off, slk detects this at startup and falls
back to half-block automatically.

WezTerm under tmux uses half-block, even with `term = "wezterm"` set.
slk's kitty renderer relies on kitty's unicode-placeholder extension,
which WezTerm does not implement.

Sixel stays off inside tmux by policy — pixel-protocol pass-through inside
tmux is unreliable — regardless of the outer terminal.

OSC 52 clipboard requires `set -g set-clipboard on` in your tmux config.

## Unread indicator in the window title

slk sets the terminal window title to reflect unread state — for example
`slk SW (3) +1` means three channels-with-unreads in the active workspace
and at least one other workspace also has unreads. The two-letter prefix is
the active workspace's initials (matching the left-rail label).

Outside tmux this just works — modern terminals (kitty, WezTerm, Alacritty,
Ghostty, iTerm2, Windows Terminal, gnome-terminal) render title changes in
their tab/window chrome.

Inside tmux there's an extra step. tmux intercepts the title escape from
slk and only re-emits it to the outer terminal when title forwarding is on,
*and* it uses its own title template by default (`#W` = window name) rather
than the pane's title. Add both lines to `~/.tmux.conf`:

```tmux
set -g set-titles on
set -g set-titles-string '#T'
```

`#T` (active pane title) is what carries slk's string. Reload tmux for the
setting to take effect (`tmux kill-server`, then reattach). Verify with:

```bash
tmux show -gv set-titles
tmux show -gv set-titles-string
```

Expected output: `on` and `#T`.

Passing the title escape through tmux's DCS passthrough instead — which
would work with no tmux config at all — is a possible follow-up.

## Chat status (OSC 7501)

On a TTY, `slk` and `slk --demo` emit the [OSC 7501 Program Status Protocol](https://www.superlogical.com/rex/docs/build/program-status)
regardless of `TERM_PROGRAM`. A compatible terminal decides how to show
the status. Set `SLK_CHAT_STATUS_OSC=7701` only for a custom receiver, or
set `SLK_CHAT_STATUS_OSC=off` to disable reporting. Unknown settings and
non-TTY output also disable it.

The status describes one chat: the focused thread, or the focused DM,
group DM or app DM. It can report typing, app activity and unreads for
that chat, and clears when the chat is quiet, you leave it, or slk exits.
Slack often omits thread identity from typing events, so slk cannot
attribute every typing event to a thread.

The terminal gets generic labels such as `DM: typing`, not message text,
names or Slack IDs. This does not change window titles or `status_command`.

## Focus reporting and read state

slk marks a message read on Slack's servers when it arrives in the
channel you're viewing — or in the thread panel you have open — but only
while the terminal running slk is focused, and inside tmux only once
focus reporting has proven itself (see below). Having a channel selected
doesn't mean you can see it: slk may be sitting in a background terminal,
an inactive tmux window, or an unfocused tmux pane. Marking those
messages read would diverge from Slack's own read state and suppress the
mobile notification for a message you never saw. A message that arrives
while you're away stays unread until you come back; the mark goes out on
the next focus.

Focus is detected with DECSET 1004 focus reporting, which recent versions
of the terminals at the top of the table above implement (kitty, Ghostty,
WezTerm, foot, iTerm2, Alacritty, gnome-terminal).

Inside tmux there's an extra step. tmux forwards focus events to the
programs it runs only if you ask it to. Add this to `~/.tmux.conf`:

```tmux
set -g focus-events on
```

Without that line tmux never tells slk that its pane lost focus, and slk
has no way to ask. So inside tmux slk holds auto-marking back until it
has actually seen a focus event — a gain or a loss, either one proves the
wiring works. With `focus-events on` the first switch away from or back
to slk's pane arms it, and from then on messages arriving in the channel
you're viewing are marked read while the pane is focused. Without it no
event ever arrives, auto-marking stays disarmed for the whole session,
and slk falls back to marking a channel read when you open it — exactly
the read-marking behavior it had before this feature existed.

slk detects tmux from the `$TMUX` environment variable, read once at
startup. It does not inspect your tmux config, so with `focus-events`
left off you get that fallback silently rather than a warning.

Outside tmux there is no such gate. Terminals report focus *transitions*,
never their current state, so slk assumes it starts focused — you did
just launch it — and marks read on arrival from the very first message.
slk cannot probe for focus-reporting support either, so a terminal that
never sends focus events is indistinguishable from one that never loses
focus, and there the assumed-focused state persists for the whole
session. That risk is accepted outside tmux, where focus reporting is
widely supported; inside tmux, where the stock config breaks it for
everyone, it is not.

## Overriding the image protocol

You can override slk's image-protocol pick via the `[appearance] image_protocol`
config key (`auto` / `kitty` / `sixel` / `halfblock` / `off`). See
[[Configuration]] for details.

## Keybindings and terminal quirks

- `Ctrl+O` in insert mode is the primary binding to toggle "also send to channel" for thread replies. Some terminals or outer shell configurations intercept `Ctrl+O` (readline's `operate-and-get-next`). In slk's raw terminal mode this is delivered cleanly, but `Alt+Enter` is also available as a one-shot send-with-broadcast without needing the toggle. Note that on macOS, Terminal.app and default iTerm2 profiles do not send Meta for the Option key by default; `Alt+Enter` requires enabling "Use Option as Meta key" (or Esc+) in your terminal preferences.
- `Alt+y` / `Alt+Shift+y` (next / previous theme) need the same setting on macOS. Without it, Option+y types `¥` and Option+Shift+y types `Á`, and neither reaches slk as a key binding. Inside tmux both keys work with `extended-keys` on or off.

## Related

- [[Clipboard and OSC 52|Clipboard-and-OSC-52]] — getting copy/paste to land
- [[Tradeoffs and Non-Goals|Tradeoffs-and-Non-Goals]] — image rendering caveats (animated GIFs, unfurls, sixel at a pane edge)
