// internal/ui/reducer_channel_info.go
//
// Reducer for ChannelInfoLoadedMsg, the result of the K-opened channel
// info prompt's fetch (see App.openChannelInfo).
package ui

import (
	tea "charm.land/bubbletea/v2"
)

var reduceChannelInfo reducerFunc = func(a *App, msg tea.Msg) (tea.Cmd, bool) {
	m, ok := msg.(ChannelInfoLoadedMsg)
	if !ok {
		return nil, false
	}
	a.applyChannelInfo(m)
	return nil, true
}
