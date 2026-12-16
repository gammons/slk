package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gammons/slk/internal/demo"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui"
)

const (
	dmTypingOSC  = "\x1b]7501;state=working:id=slk/chat:app=slk:msg=RE06IHR5cGluZw==\x1b\\"
	clearChatOSC = "\x1b]7501;state=clear:id=slk/chat\x1b\\"
)

func TestChatStatusOSCSelection(t *testing.T) {
	for _, tc := range []struct {
		name, terminal, override, want string
		tty                            bool
	}{
		{name: "Rex auto", terminal: "ReX", tty: true, want: "7501"},
		{name: "other terminal", terminal: "ghostty", tty: true},
		{name: "documented override", terminal: "ghostty", override: "7501", tty: true, want: "7501"},
		{name: "custom override", terminal: "rex", override: "7701", tty: true, want: "7701"},
		{name: "off overrides Rex", terminal: "rex", override: "off", tty: true},
		{name: "unknown overrides Rex", terminal: "rex", override: "7502", tty: true},
		{name: "redirected Rex", terminal: "rex"},
		{name: "redirected documented override", terminal: "rex", override: "7501"},
		{name: "redirected custom override", terminal: "rex", override: "7701"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatStatusOSC(tc.tty, tc.terminal, tc.override); got != tc.want {
				t.Fatalf("OSC = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatStatusDisabledLeavesModelAlone(t *testing.T) {
	app := ui.NewApp()
	if got := withChatStatus(app, nil, ""); got != app {
		t.Fatal("disabled status should run the original App model")
	}
}

func TestChatStatusReportsOnlyChanges(t *testing.T) {
	var raw bytes.Buffer
	out := imgpkg.NewFrameOutput(&raw, imgpkg.NewSixelFrameStore())
	model := withChatStatus(ui.NewApp(), out, "7501").(*chatStatusModel)
	for _, tc := range []struct {
		name   string
		status ui.ChatStatus
		want   string
	}{
		{name: "quiet startup"},
		{name: "DM typing", status: ui.ChatStatus{Typing: true}, want: dmTypingOSC},
		{name: "duplicate", status: ui.ChatStatus{Typing: true}},
		{name: "thread typing", status: ui.ChatStatus{Thread: true, Typing: true}, want: "\x1b]7501;state=working:id=slk/chat:app=slk:msg=" + base64.StdEncoding.EncodeToString([]byte("Thread: typing")) + "\x1b\\"},
		{name: "thread app working", status: ui.ChatStatus{Thread: true, Working: true}, want: "\x1b]7501;state=working:id=slk/chat:app=slk:msg=" + base64.StdEncoding.EncodeToString([]byte("Thread: app working")) + "\x1b\\"},
		{name: "unread wins without hiding other activity", status: ui.ChatStatus{Thread: true, Typing: true, Working: true, Unread: true}, want: "\x1b]7501;state=done:id=slk/chat:app=slk:msg=" + base64.StdEncoding.EncodeToString([]byte("Thread: unread, typing, app working")) + "\x1b\\"},
		{name: "quiet clears", want: clearChatOSC},
		{name: "no second clear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw.Reset()
			model.report(tc.status)
			if got := raw.String(); got != tc.want {
				t.Fatalf("output = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatStatusCustomFraming(t *testing.T) {
	var raw bytes.Buffer
	out := imgpkg.NewFrameOutput(&raw, imgpkg.NewSixelFrameStore())
	model := withChatStatus(ui.NewApp(), out, "7701").(*chatStatusModel)
	model.report(ui.ChatStatus{Typing: true})
	model.report(ui.ChatStatus{})
	want := "\x1b]7701;state=working:id=slk/chat:app=slk:msg=RE06IHR5cGluZw==\x1b\\" +
		"\x1b]7701;state=clear:id=slk/chat\x1b\\"
	if got := raw.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestChatStatusUpdateClearsWhenLeavingDM(t *testing.T) {
	var raw bytes.Buffer
	out := imgpkg.NewFrameOutput(&raw, imgpkg.NewSixelFrameStore())
	model := withChatStatus(chatStatusDemoDM(t), out, "7501")
	model, cmd := model.Update(ui.UserTypingMsg{WorkspaceID: "T0LUMEN", ChannelID: "D0PRIYA", UserID: "U0PRIYA"})
	if cmd == nil {
		t.Fatal("wrapped update lost the typing expiry command")
	}
	if got := raw.String(); got != dmTypingOSC {
		t.Fatalf("typing did not report synchronously: %q", got)
	}
	model.Update(ui.ChannelSelectedMsg{ID: "C0GENERAL", Name: "general", Type: "channel"})
	if got, want := raw.String(), dmTypingOSC+clearChatOSC; got != want {
		t.Fatalf("output after leaving DM = %q, want %q", got, want)
	}
}

func TestChatStatusClearsWhenProgramReturns(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{name: "quit"},
		{name: "canceled", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw bytes.Buffer
			out := imgpkg.NewFrameOutput(&raw, imgpkg.NewSixelFrameStore())
			model := withChatStatus(chatStatusDemoDM(t), out, "7501")
			model, _ = model.Update(ui.UserTypingMsg{WorkspaceID: "T0LUMEN", ChannelID: "D0PRIYA", UserID: "U0PRIYA"})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			p := tea.NewProgram(model, tea.WithInput(nil), tea.WithOutput(out), tea.WithWindowSize(120, 40), tea.WithContext(ctx))
			if tc.fail {
				cancel()
			} else {
				go p.Send(tea.Quit())
			}
			if err := runChatProgram(p, model); (err != nil) != tc.fail {
				t.Fatalf("program error = %v, want failure = %v", err, tc.fail)
			}
			if got := raw.String(); strings.Count(got, dmTypingOSC) != 1 || strings.Count(got, clearChatOSC) != 1 || !strings.HasSuffix(got, clearChatOSC) {
				t.Fatalf("expected one typing report and one final clear: %q", got)
			}
		})
	}
}

func chatStatusDemoDM(t *testing.T) *ui.App {
	t.Helper()
	d, err := demo.New("hero", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app := newDemoApp(d)
	deliverDemo(t, app, tea.WindowSizeMsg{Width: 120, Height: 40}, 0)
	for _, msg := range d.StartupMsgs() {
		deliverDemo(t, app, msg, 0)
	}
	deliverDemo(t, app, ui.ChannelSelectedMsg{ID: "D0PRIYA", Name: "Priya Shah", Type: "dm"}, 0)
	return app
}
