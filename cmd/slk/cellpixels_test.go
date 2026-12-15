package main

import (
	"testing"

	imgpkg "github.com/gammons/slk/internal/image"
)

func TestShouldProbeCellSize(t *testing.T) {
	cases := []struct {
		name         string
		proto        imgpkg.Protocol
		tmux, zellij string
		tty          bool
		want         bool
	}{
		{"sixel", imgpkg.ProtoSixel, "", "", true, true},
		{"kitty", imgpkg.ProtoKitty, "", "", true, true},
		{"halfblock is sized in cells", imgpkg.ProtoHalfBlock, "", "", true, false},
		{"off", imgpkg.ProtoOff, "", "", true, false},
		{"tmux", imgpkg.ProtoSixel, "/tmp/tmux", "", true, false},
		{"zellij", imgpkg.ProtoSixel, "", "0", true, false},
		{"not a terminal", imgpkg.ProtoSixel, "", "", false, false},
	}
	for _, c := range cases {
		if got := shouldProbeCellSize(c.proto, c.tmux, c.zellij, c.tty); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEmulatedPlacementIfMeasured(t *testing.T) {
	cases := []struct {
		name          string
		measured      bool
		auto          bool
		wantProto     imgpkg.Protocol
		wantPlacement imgpkg.KittyPlacement
	}{
		{"measured", true, true, imgpkg.ProtoKitty, imgpkg.KittyEmulated},
		{"measured, kitty forced", true, false, imgpkg.ProtoKitty, imgpkg.KittyEmulated},
		{"unmeasured falls back to sixel", false, true, imgpkg.ProtoSixel, imgpkg.KittyNative},
		{"unmeasured, kitty forced", false, false, imgpkg.ProtoHalfBlock, imgpkg.KittyNative},
	}
	for _, c := range cases {
		proto, placement := emulatedPlacementIfMeasured(c.measured, c.auto)
		if proto != c.wantProto || placement != c.wantPlacement {
			t.Errorf("%s: got (%s, %s), want (%s, %s)", c.name, proto, placement, c.wantProto, c.wantPlacement)
		}
	}
}

func TestAutoProbedKittyChoice(t *testing.T) {
	cases := []struct {
		name          string
		prev          imgpkg.Protocol
		want          imgpkg.KittyPlacement
		measured      bool
		allowed       bool
		wantProto     imgpkg.Protocol
		wantPlacement imgpkg.KittyPlacement
	}{
		{"emulated with a measured size", imgpkg.ProtoSixel, imgpkg.KittyEmulated, true, true, imgpkg.ProtoKitty, imgpkg.KittyEmulated},
		{"emulated without a measured size keeps sixel", imgpkg.ProtoSixel, imgpkg.KittyEmulated, false, true, imgpkg.ProtoSixel, imgpkg.KittyNative},
		{"emulated when the platform refuses keeps halfblock", imgpkg.ProtoHalfBlock, imgpkg.KittyEmulated, true, false, imgpkg.ProtoHalfBlock, imgpkg.KittyNative},
		{"native needs no cell size", imgpkg.ProtoSixel, imgpkg.KittyNative, false, false, imgpkg.ProtoKitty, imgpkg.KittyNative},
	}
	for _, c := range cases {
		proto, placement := autoProbedKittyChoice(c.prev, c.want, c.measured, c.allowed)
		if proto != c.wantProto || placement != c.wantPlacement {
			t.Errorf("%s: got (%s, %s), want (%s, %s)", c.name, proto, placement, c.wantProto, c.wantPlacement)
		}
	}
}

func TestEmulationAllowed(t *testing.T) {
	cases := []struct {
		goos, cfg string
		want      bool
	}{
		{"linux", "", true},
		{"darwin", "auto", true},
		{"windows", "", false},
		{"windows", "auto", false},
		{"windows", " Emulated ", true},
	}
	for _, c := range cases {
		if got := emulationAllowed(c.goos, c.cfg); got != c.want {
			t.Errorf("emulationAllowed(%q, %q) = %v, want %v", c.goos, c.cfg, got, c.want)
		}
	}
}

func TestAutoProbedKittyPlacement(t *testing.T) {
	cases := []struct {
		name string
		env  imgpkg.Env
		cfg  string
		want imgpkg.KittyPlacement
	}{
		{"explicit native wins on a known emulated terminal", imgpkg.Env{TermProgram: "WezTerm"}, "native", imgpkg.KittyNative},
		{"explicit emulated wins on kitty", imgpkg.Env{Term: "xterm-kitty"}, "emulated", imgpkg.KittyEmulated},
		{"kitty draws placeholders natively", imgpkg.Env{Term: "xterm-kitty"}, "", imgpkg.KittyNative},
		{"ghostty draws placeholders natively", imgpkg.Env{TermProgram: "ghostty"}, "auto", imgpkg.KittyNative},
		{"unknown terminal is emulated", imgpkg.Env{Term: "xterm-256color"}, "", imgpkg.KittyEmulated},
	}
	for _, c := range cases {
		if got := autoProbedKittyPlacement(c.env, c.cfg); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
