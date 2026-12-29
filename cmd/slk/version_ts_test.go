package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gammons/slk/internal/cache"
	"github.com/gammons/slk/internal/slackhttp"
)

func shouldReloadBody(body string) map[string]string {
	return map[string]string{"/api/client.shouldReload": body}
}

const goodShouldReload = `{"ok":true,"recommended_build_version":1799999999}`

func cachedBuild(t *testing.T, db *cache.DB, teamID string) string {
	t.Helper()
	ts, err := db.ClientBuild(teamID)
	if err != nil {
		t.Fatalf("ClientBuild: %v", err)
	}
	return ts
}

func TestSeedVersionTS_UsesCachedValue(t *testing.T) {
	db := newTestDB(t)
	if err := db.SetClientBuild("T1", "1799999999"); err != nil {
		t.Fatal(err)
	}
	env := slackhttp.NewEnvelope()
	seedVersionTS(env, db, "T1")
	if got := env.VersionTS(); got != "1799999999" {
		t.Errorf("VersionTS = %q; want the cached 1799999999", got)
	}
}

func TestSeedVersionTS_KeepsFallback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		closeDB bool
	}{
		{"nothing cached", false},
		{"unreadable cache", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			if tc.closeDB {
				db.Close()
			}
			env := slackhttp.NewEnvelope()
			seedVersionTS(env, db, "T1")
			if got := env.VersionTS(); got != slackhttp.DefaultVersionTS {
				t.Errorf("VersionTS = %q; want the compiled-in fallback %q", got, slackhttp.DefaultVersionTS)
			}
		})
	}
}

func TestSeedVersionTS_NilEnvelope(t *testing.T) {
	seedVersionTS(nil, newTestDB(t), "T1") // must not panic
}

// config.toml is often in a dotfiles repo, where a write on connect shows
// up as a change nobody made. The version_ts line an older slk left there
// stays as it is.
func TestRefreshVersionTS_SavesToCacheNotConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "slk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	before := []byte("# Acme\n[workspaces.acme]\nteam_id = \"T1\"\nversion_ts = \"1111111111\"\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	db := newTestDB(t)
	client := newTestClient(t, newFakeSlack(t, shouldReloadBody(goodShouldReload)).Server)

	refreshVersionTS(context.Background(), client, db, "T1")

	if got := client.Envelope().VersionTS(); got != "1799999999" {
		t.Errorf("session VersionTS = %q; want 1799999999", got)
	}
	if got := cachedBuild(t, db, "T1"); got != "1799999999" {
		t.Errorf("cached build = %q; want 1799999999", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Errorf("config.toml changed:\n%s", after)
	}
}

func TestRefreshVersionTS_FailureKeepsValues(t *testing.T) {
	db := newTestDB(t)
	if err := db.SetClientBuild("T1", "1788888888"); err != nil {
		t.Fatal(err)
	}
	client := newTestClient(t, newFakeSlack(t, shouldReloadBody(`{"ok":false,"error":"fatal_error"}`)).Server)
	client.Envelope().SetVersionTS("1788888888")

	refreshVersionTS(context.Background(), client, db, "T1")

	if got := client.Envelope().VersionTS(); got != "1788888888" {
		t.Errorf("session VersionTS = %q; want it kept", got)
	}
	if got := cachedBuild(t, db, "T1"); got != "1788888888" {
		t.Errorf("cached build = %q; want it kept", got)
	}
}

func TestRefreshVersionTS_CacheFailureStillUpdatesSession(t *testing.T) {
	db := newTestDB(t)
	db.Close()
	client := newTestClient(t, newFakeSlack(t, shouldReloadBody(goodShouldReload)).Server)

	refreshVersionTS(context.Background(), client, db, "T1")

	if got := client.Envelope().VersionTS(); got != "1799999999" {
		t.Errorf("session VersionTS = %q; want 1799999999", got)
	}
}
