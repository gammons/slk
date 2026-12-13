package main

import (
	"github.com/gammons/slk/internal/core"
	"github.com/gammons/slk/internal/ui"
)

// installServices puts an engine's services on the App, every field of s:
// a nil one restores the App's no-op default for that port.
// TestInstallServicesCoversEveryField keeps it in step with core.Services.
func installServices(app *ui.App, s core.Services) {
	app.SetChannelService(s.Channel)
	app.SetMessageService(s.Message)
	app.SetThreadService(s.Thread)
	app.SetActivityService(s.Activity)
	app.SetReactionService(s.Reaction)
	app.SetPresenceService(s.Presence)
	app.SetUnreadService(s.Unread)
	app.SetWorkspaceService(s.Workspace)
	app.SetSearchService(s.Search)
	app.SetFileService(s.File)
	app.SetInteractionService(s.Interaction)
	app.SetCommandService(s.Command)
	app.SetDraftService(s.Draft)
	app.SetProfileService(s.Profile)
	app.SetAppHomeService(s.AppHome)
	app.SetAppViewService(s.AppView)
}
