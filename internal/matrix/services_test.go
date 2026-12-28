//go:build goolm && sqlite_fts5

package matrix

import "testing"

// Matrix has no remote slash-command catalog, but its CommandService must
// report a loaded, non-nil empty list so the composer still offers slk's
// built-in commands when "/" is typed.
func TestServicesCommandListIsLoadedAndEmpty(t *testing.T) {
	b := spacesBackend(t)
	svc := b.Services().Command
	if svc == nil {
		t.Fatal("Services().Command is nil")
	}
	got := svc.List()
	if got == nil {
		t.Fatal("List() is nil, want a non-nil empty list")
	}
	if len(got) != 0 {
		t.Fatalf("List() = %v, want empty", got)
	}
}
