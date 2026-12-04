// internal/ui/open_in_browser.go
//
// B: open the selected message in the browser, through its permalink.
// The way out for what slk cannot act on itself, such as a Block Kit
// select menu, which b (legacy buttons only) does not handle.
package ui

import (
	"log"
	"time"

	tea "charm.land/bubbletea/v2"
)

// messageLinkFetchedMsg carries the permalink B fetched (or why it could
// not), back to the Update goroutine, which hands it to the browser.
type messageLinkFetchedMsg struct {
	URL string
	Err error
}

// openSelectedInBrowser is B: fetch the selected message's permalink (the
// one Y copies) and open it in the default browser. The link is not routed
// through routeLink: that would navigate to the message in slk, where the
// user already is. Nothing opens while a list view hides the channel pane.
func (a *App) openSelectedInBrowser() tea.Cmd {
	if a.channelPaneBehindList() {
		return nil
	}
	permalink, ok := a.selectedPermalink()
	if !ok {
		return nil
	}
	return func() tea.Msg {
		url, err := permalink()
		return messageLinkFetchedMsg{URL: url, Err: err}
	}
}

var reduceOpenInBrowser reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	m, ok := msg.(messageLinkFetchedMsg)
	if !ok {
		return nil, false
	}
	if m.Err != nil {
		log.Printf("open message in browser: %v", m.Err)
		return toastWithClear(a, "Failed to get message link", 2*time.Second), true
	}
	if m.URL == "" {
		// No permalink wired (noop service) or Slack returned an empty
		// URL: nothing to open, as Y copies nothing.
		return nil, true
	}
	return a.browserOpener(m.URL), true
}
