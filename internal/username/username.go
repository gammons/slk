// Package username is the one place slk turns a user ID into a display
// name, picks a name from a profile, and reads an ID-to-name map.
//
// The Slack engine still stores names in cmd/slk's userNameStore, and
// the UI still owns the snapshot it was handed. This package does not
// hold names. It is the lookup and fallback those maps share.
package username

// FromProfile picks the name slk shows for a profile: display name,
// then real name, then handle. Callers pass the real-name field their
// source uses (Slack users.info's top-level RealName, edge and boot's
// Profile.RealName).
func FromProfile(display, real, handle string) string {
	if display != "" {
		return display
	}
	if real != "" {
		return real
	}
	return handle
}

// FromCache picks the name a cached users row already holds: the
// stored display name, else the handle. Cache rows have no real-name
// column; DisplayName was resolved when the row was written.
func FromCache(display, handle string) string {
	if display != "" {
		return display
	}
	return handle
}

// Lookup returns the recorded non-empty name for id.
func Lookup(names map[string]string, id string) (string, bool) {
	if names == nil || id == "" {
		return "", false
	}
	name := names[id]
	if name == "" {
		return "", false
	}
	return name, true
}

// Known is Lookup's name, or "" when id is unknown.
func Known(names map[string]string, id string) string {
	name, _ := Lookup(names, id)
	return name
}

// DisplayName is the recorded name for id, or id itself when unknown.
// An empty id stays empty.
func DisplayName(names map[string]string, id string) string {
	if id == "" {
		return ""
	}
	if name, ok := Lookup(names, id); ok {
		return name
	}
	return id
}

// Label is DisplayName, except a non-empty selfID reads as "me".
// Threads and Activity use this; author lines and reactions keep the
// person's name.
func Label(names map[string]string, id, selfID string) string {
	if id == "" {
		return ""
	}
	if selfID != "" && id == selfID {
		return "me"
	}
	return DisplayName(names, id)
}

// Resolver adapts an ID-to-name map to the (name, ok) callback
// FlattenMrkdwn and slack:// deep-link labels take. A nil map yields a
// nil resolver. An empty stored name reports unknown.
func Resolver(names map[string]string) func(id string) (string, bool) {
	if names == nil {
		return nil
	}
	return func(id string) (string, bool) {
		return Lookup(names, id)
	}
}
