package core

// Services is what one engine (a chat backend: Slack, Matrix) offers the
// App: its implementation of every port whose answer depends on the
// account behind the active workspace. A nil field means the engine
// does not offer that service; the App's setters treat nil as their
// no-op default.
//
// The ports that do not depend on the account (desktop, editor,
// settings, suppression) and avatars are not here: the composition root
// wires those once for the App.
//
// cmd/slk installs a bundle with installServices, which a test keeps in
// step with this struct.
type Services struct {
	Channel     ChannelService
	Message     MessageService
	Thread      ThreadService
	Activity    ActivityService
	Reaction    ReactionService
	Presence    PresenceService
	Unread      UnreadService
	Workspace   WorkspaceService
	Search      SearchService
	File        FileService
	Interaction InteractionService
	Command     CommandService
	Draft       DraftService
	Profile     ProfileService
	AppHome     AppHomeService
	AppView     AppViewService
}
