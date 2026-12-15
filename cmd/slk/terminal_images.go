package main

import (
	"os"
	"runtime"
	"time"

	"golang.org/x/term"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/debuglog"
	emojiwidth "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
)

// detectTerminalImages settles which image protocol the terminal draws
// (kitty, sixel, half-block or off) and how kitty images are placed,
// asking the terminal where the environment is not enough, and records
// the cell size images are encoded for (imgpkg.SetCellPixels) and the
// placement mode (imgpkg.SetKittyPlacement). It also asks whether the
// terminal measures text by grapheme cluster (emoji.SetGraphemeClusters).
//
// It reads replies from stdin, so it must run before bubbletea takes the
// terminal over, and before anything uploads an image. Every engine's
// startup calls it: the Slack one in main and the Matrix one.
func detectTerminalImages(cfg config.Config) (proto imgpkg.Protocol, pxW, pxH int) {
	// Detected before the avatar cache is built, so the cache can pick
	// the right rendering path (kitty graphics for sharp pixels,
	// half-block otherwise).
	termEnv := imgpkg.CaptureEnv()
	proto = imgpkg.Detect(termEnv, cfg.Appearance.ImageProtocol)
	debuglog.ImgRender("image protocol detect: cfg=%q result=%s", cfg.Appearance.ImageProtocol, proto)

	// Kitty placement: who turns placeholder cells into pixels. On a
	// terminal with kitty graphics but no unicode placeholders (WezTerm)
	// slk paints direct placements itself, which needs a cell size the
	// terminal knows: WezTerm refuses images without one, and its last
	// stable release can crash. So the cell size is measured here,
	// before the kitty probe, and kept for image encoding below. Without
	// one, fall back to the protocol such a terminal had before
	// emulation existed (sixel in auto mode).
	placement := imgpkg.KittyNative
	if proto == imgpkg.ProtoKitty {
		placement = imgpkg.ChooseKittyPlacement(termEnv, cfg.Appearance.KittyPlacement)
		if placement == imgpkg.KittyEmulated {
			var measured bool
			pxW, pxH, measured = startupCellPixels(proto)
			usable := measured && emulationAllowed(runtime.GOOS, cfg.Appearance.KittyPlacement)
			proto, placement = emulatedPlacementIfMeasured(usable, imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol))
			switch {
			case !measured:
				debuglog.ImgRender("kitty emulated placement needs a measured cell size; using %s", proto)
			case !usable:
				debuglog.ImgRender("kitty emulated placement is not tried on %s unless set; using %s", runtime.GOOS, proto)
			}
		}
		debuglog.ImgRender("kitty placement: cfg=%q result=%s", cfg.Appearance.KittyPlacement, placement)
	}

	// Optional: run kitty version probe if detected as kitty AND stdin is a TTY.
	// Must happen BEFORE bubbletea takes over the terminal. Emulated
	// placement probes with a query: WezTerm does not answer the upload
	// ProbeKittyGraphics sends.
	if proto == imgpkg.ProtoKitty && term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("kitty probe skipped: cannot enter raw mode: %v", err)
		} else {
			probe := imgpkg.ProbeKittyGraphics
			if placement == imgpkg.KittyEmulated {
				probe = imgpkg.ProbeKittyQuery
			}
			ok := probe(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after kitty probe: %v", rerr)
			}
			if !ok {
				debuglog.ImgRender("kitty probe failed, downgrading to halfblock")
				proto = imgpkg.ProtoHalfBlock
			}
		}
	}

	// Sixel capability probe (issue #116). Detect only knows the handful
	// of terminals it can name from $TERM / $TERM_PROGRAM, so plenty of
	// sixel-capable terminals (xterm -ti vt340, DomTerm, toyterm, foot
	// behind a generic TERM, …) land on halfblock and render the blocky
	// mosaic even though real pixels would work. Ask the terminal
	// directly via DA1 before settling for halfblock.
	//
	// Only in auto mode — an explicit image_protocol=halfblock must stay
	// half-block — and never inside a multiplexer: tmux keeps sixel off
	// by policy (see Detect's doc comment) and zellij has no sixel path
	// at all, so probing there only risks paying the full timeout for an
	// answer we would ignore.
	if proto == imgpkg.ProtoHalfBlock &&
		imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol) &&
		os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("sixel probe skipped: cannot enter raw mode: %v", err)
		} else {
			ok := imgpkg.ProbeSixel(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after sixel probe: %v", rerr)
			}
			if ok {
				debuglog.ImgRender("sixel probe succeeded, upgrading halfblock to sixel")
				proto = imgpkg.ProtoSixel
			}
		}
	}
	// Auto mode on a terminal that answered the kitty probe: prefer kitty
	// graphics over sixel or half-block. Placement follows the initial
	// kitty rule, with an explicit kitty_placement first; a terminal not
	// known to draw unicode placeholders natively is placed by slk
	// (emulated), since the upload probe says nothing about placeholder
	// support.
	if proto != imgpkg.ProtoKitty &&
		imgpkg.IsAutoProtocol(cfg.Appearance.ImageProtocol) &&
		os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("kitty probe skipped: cannot enter raw mode: %v", err)
		} else {
			ok := imgpkg.ProbeKittyGraphics(os.Stdout, os.Stdin, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after kitty probe: %v", rerr)
			}
			if ok {
				want := autoProbedKittyPlacement(termEnv, cfg.Appearance.KittyPlacement)
				measured, allowed := false, false
				if want == imgpkg.KittyEmulated {
					// Ask as kitty: the fallback protocol may be
					// half-block, for which startupCellPixels skips the
					// terminal query, and without a measured size an
					// emulatable terminal would stay on blocks.
					var w, h int
					w, h, measured = startupCellPixels(imgpkg.ProtoKitty)
					allowed = emulationAllowed(runtime.GOOS, cfg.Appearance.KittyPlacement)
					if measured && allowed {
						pxW, pxH = w, h
					}
				}
				proto, placement = autoProbedKittyChoice(proto, want, measured, allowed)
				debuglog.ImgRender("kitty probe succeeded; protocol=%s placement=%s", proto, placement)
			}
		}
	}
	debuglog.ImgRender("image protocol: %s", proto)

	// Ask the terminal itself whether it measures text by grapheme
	// cluster (DECRQM 2027). The emoji glyph rule needs the terminal's
	// own answer: on a wcwidth terminal a VS16 emoji draws narrower than
	// lipgloss measures, which is what the one-codepoint rule protects.
	// bubbletea's mode report cannot be trusted for this — slk
	// synthesizes one (declareGraphemeWidths, internal/ui) to force the
	// renderer onto every terminal, and the reducer cannot tell it from
	// a real one. Same multiplexer guard as the sixel probe: under tmux
	// or zellij the answer would not be the terminal's.
	if os.Getenv("TMUX") == "" && os.Getenv("ZELLIJ") == "" &&
		term.IsTerminal(int(os.Stdin.Fd())) {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			debuglog.ImgRender("2027 probe skipped: cannot enter raw mode: %v", err)
		} else {
			value, ok := imgpkg.ProbeDECRQM(os.Stdout, os.Stdin, 2027, 200*time.Millisecond)
			if rerr := term.Restore(int(os.Stdin.Fd()), state); rerr != nil {
				debuglog.ImgRender("term restore after 2027 probe: %v", rerr)
			}
			emojiwidth.SetGraphemeClusters(ok && (value == 1 || value == 3))
			debuglog.ImgRender("unicode core (2027) probe: ok=%v value=%d", ok, value)
		}
	}
	// Record the placement mode before anything can upload (the avatar
	// cache, the first View). A probe that downgraded kitty takes
	// emulation with it.
	if proto != imgpkg.ProtoKitty {
		placement = imgpkg.KittyNative
	}
	imgpkg.SetKittyPlacement(placement)
	debuglog.ImgRender("kitty placement: %s", placement)

	// Cell pixel metrics for image encoding. Sixel uses them for its
	// absolute raster dimensions; kitty places by cell but uses them to
	// transmit enough source pixels for the terminal's native cell
	// resolution. See startupCellPixels for where the size comes from.
	// Emulated kitty placement measured it already, above (pxW is set).
	if pxW == 0 {
		pxW, pxH, _ = startupCellPixels(proto)
	}
	debuglog.ImgRender("cell pixels: %dx%d", pxW, pxH)
	imgpkg.SetCellPixels(pxW, pxH)
	return proto, pxW, pxH
}
