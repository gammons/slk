package main

import (
	"encoding/base64"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/ui"
)

func terminalChatStatusOSC() string {
	return chatStatusOSC(term.IsTerminal(int(os.Stdout.Fd())), os.Getenv("TERM_PROGRAM"), os.Getenv("SLK_CHAT_STATUS_OSC"))
}

func chatStatusOSC(tty bool, terminal, override string) string {
	if !tty {
		return ""
	}
	switch override {
	case "7501", "7701":
		return override
	case "":
		if strings.EqualFold(terminal, "rex") {
			return "7501"
		}
	}
	return ""
}

type chatStatusModel struct {
	*ui.App
	out  io.Writer
	osc  string
	last ui.ChatStatus
}

func withChatStatus(app *ui.App, output *imgpkg.FrameOutput, osc string) tea.Model {
	if osc == "" {
		return app
	}
	return &chatStatusModel{App: app, out: output.SideChannel(), osc: osc}
}

func (m *chatStatusModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.App.Update(msg)
	m.App = next.(*ui.App)
	m.report(m.ChatStatus())
	return m, cmd
}

func runChatProgram(p *tea.Program, model tea.Model) error {
	if m, ok := model.(*chatStatusModel); ok {
		defer m.report(ui.ChatStatus{})
	}
	_, err := p.Run()
	return err
}

func (m *chatStatusModel) report(status ui.ChatStatus) {
	quiet := !status.Typing && !status.Working && !status.Unread
	if quiet {
		status = ui.ChatStatus{}
	}
	if status == m.last {
		return
	}
	m.last = status

	var seq [128]byte
	data := append(seq[:0], "\x1b]"...)
	data = append(data, m.osc...)
	if quiet {
		data = append(data, ";state=clear:id=slk/chat"...)
	} else {
		if status.Unread {
			data = append(data, ";state=done"...)
		} else {
			data = append(data, ";state=working"...)
		}
		data = append(data, ":id=slk/chat:app=slk:msg="...)
		var label [40]byte
		data = base64.StdEncoding.AppendEncode(data, appendChatStatusMessage(label[:0], status))
	}
	// Status is best-effort. Don't change program behavior or retry a report
	// on every key if the terminal write fails.
	_, _ = m.out.Write(append(data, "\x1b\\"...))
}

func appendChatStatusMessage(text []byte, status ui.ChatStatus) []byte {
	if status.Thread {
		text = append(text, "Thread: "...)
	} else {
		text = append(text, "DM: "...)
	}
	sep := ""
	if status.Unread {
		text = append(text, "unread"...)
		sep = ", "
	}
	if status.Typing {
		text = append(append(text, sep...), "typing"...)
		sep = ", "
	}
	if status.Working {
		text = append(append(text, sep...), "app working"...)
	}
	return text
}
