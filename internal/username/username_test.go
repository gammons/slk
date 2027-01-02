package username

import "testing"

func TestFromProfileFallbackOrder(t *testing.T) {
	cases := []struct {
		display, real, handle, want string
	}{
		{"alice", "Alice A", "aa", "alice"},
		{"", "Alice A", "aa", "Alice A"},
		{"", "", "aa", "aa"},
		{"", "", "", ""},
	}
	for _, tc := range cases {
		if got := FromProfile(tc.display, tc.real, tc.handle); got != tc.want {
			t.Errorf("FromProfile(%q, %q, %q) = %q, want %q", tc.display, tc.real, tc.handle, got, tc.want)
		}
	}
}

func TestFromCacheFallbackOrder(t *testing.T) {
	if got := FromCache("Alice", "alice"); got != "Alice" {
		t.Errorf("FromCache with display = %q, want Alice", got)
	}
	if got := FromCache("", "alice"); got != "alice" {
		t.Errorf("FromCache with handle = %q, want alice", got)
	}
	if got := FromCache("", ""); got != "" {
		t.Errorf("FromCache empty = %q, want empty", got)
	}
}

func TestLookupUnknownAndEmpty(t *testing.T) {
	names := map[string]string{"U1": "alice", "U2": ""}
	if name, ok := Lookup(names, "U1"); !ok || name != "alice" {
		t.Errorf("Lookup(U1) = %q, %v; want alice, true", name, ok)
	}
	if name, ok := Lookup(names, "U2"); ok || name != "" {
		t.Errorf("Lookup(empty stored name) = %q, %v; want unknown", name, ok)
	}
	if name, ok := Lookup(names, "U404"); ok || name != "" {
		t.Errorf("Lookup(unknown) = %q, %v; want unknown", name, ok)
	}
	if name, ok := Lookup(nil, "U1"); ok || name != "" {
		t.Errorf("Lookup(nil map) = %q, %v; want unknown", name, ok)
	}
	if name, ok := Lookup(names, ""); ok || name != "" {
		t.Errorf("Lookup(empty id) = %q, %v; want unknown", name, ok)
	}
}

func TestDisplayNameFallsBackToID(t *testing.T) {
	names := map[string]string{"U1": "alice", "U2": ""}
	if got := DisplayName(names, "U1"); got != "alice" {
		t.Errorf("DisplayName(U1) = %q, want alice", got)
	}
	if got := DisplayName(names, "U2"); got != "U2" {
		t.Errorf("DisplayName(empty stored name) = %q, want U2", got)
	}
	if got := DisplayName(names, "U404"); got != "U404" {
		t.Errorf("DisplayName(unknown) = %q, want U404", got)
	}
	if got := DisplayName(names, ""); got != "" {
		t.Errorf("DisplayName(empty id) = %q, want empty", got)
	}
	if got := DisplayName(nil, "U1"); got != "U1" {
		t.Errorf("DisplayName(nil map) = %q, want U1", got)
	}
}

func TestLabelSelfMeUnknownID(t *testing.T) {
	names := map[string]string{"USELF": "Grant", "U1": "alice"}
	if got := Label(names, "USELF", "USELF"); got != "me" {
		t.Errorf("Label(self) = %q, want me", got)
	}
	if got := Label(names, "U1", "USELF"); got != "alice" {
		t.Errorf("Label(other) = %q, want alice", got)
	}
	if got := Label(names, "U404", "USELF"); got != "U404" {
		t.Errorf("Label(unknown) = %q, want U404", got)
	}
	if got := Label(names, "", "USELF"); got != "" {
		t.Errorf("Label(empty id) = %q, want empty", got)
	}
	if got := Label(names, "USELF", ""); got != "Grant" {
		t.Errorf("Label(self, no selfID) = %q, want Grant", got)
	}
}

func TestKnownAndResolver(t *testing.T) {
	names := map[string]string{"U1": "alice", "U2": ""}
	if got := Known(names, "U1"); got != "alice" {
		t.Errorf("Known(U1) = %q, want alice", got)
	}
	if got := Known(names, "U2"); got != "" {
		t.Errorf("Known(empty stored name) = %q, want empty", got)
	}
	if got := Known(names, "U404"); got != "" {
		t.Errorf("Known(unknown) = %q, want empty", got)
	}
	if Resolver(nil) != nil {
		t.Error("Resolver(nil) should be nil")
	}
	resolve := Resolver(names)
	if name, ok := resolve("U1"); !ok || name != "alice" {
		t.Errorf("Resolver(U1) = %q, %v; want alice, true", name, ok)
	}
	if name, ok := resolve("U2"); ok || name != "" {
		t.Errorf("Resolver(empty stored name) = %q, %v; want unknown", name, ok)
	}
}
