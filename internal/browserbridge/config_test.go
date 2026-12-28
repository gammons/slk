package browserbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCreatesOwnerOnlyConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "bridge.json")
	cfg, created, err := Ensure(path)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !created || cfg.Port != DefaultPort || len(cfg.Secret) < 32 {
		t.Fatalf("Ensure = %+v created=%v", cfg, created)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	again, created2, err := Ensure(path)
	if err != nil || created2 || again != cfg {
		t.Errorf("second Ensure = %+v created=%v err=%v, want the same config", again, created2, err)
	}
}

func TestLoadDistinguishesMissingFromCorrupt(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.json")); err != ErrNotPaired {
		t.Errorf("missing err = %v, want ErrNotPaired", err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || err == ErrNotPaired {
		t.Errorf("corrupt err = %v, want a parse error", err)
	}
}

func TestInstallExtensionWritesBothManifests(t *testing.T) {
	dir := t.TempDir()
	paths, err := InstallExtension(dir)
	if err != nil {
		t.Fatalf("InstallExtension: %v", err)
	}
	for name, wantBackground := range map[string]string{
		"chrome":  "service_worker",
		"firefox": "scripts",
	} {
		var base string
		if name == "chrome" {
			base = paths.Chrome
		} else {
			base = paths.Firefox
		}
		data, err := os.ReadFile(filepath.Join(base, "manifest.json"))
		if err != nil {
			t.Fatalf("%s manifest: %v", name, err)
		}
		var man map[string]any
		if err := json.Unmarshal(data, &man); err != nil {
			t.Fatalf("%s manifest JSON: %v", name, err)
		}
		bg, _ := man["background"].(map[string]any)
		if _, ok := bg[wantBackground]; !ok {
			t.Errorf("%s background = %v, want %s", name, bg, wantBackground)
		}
		// Least privilege: only cookies + storage + scripting (to read
		// session state from open Slack tabs), only Slack and loopback
		// hosts, and never persistent content scripts on Slack pages.
		if _, ok := man["content_scripts"]; ok {
			t.Errorf("%s declares content scripts", name)
		}
		perms, _ := man["permissions"].([]any)
		if len(perms) != 3 || perms[0] != "cookies" || perms[1] != "storage" || perms[2] != "scripting" {
			t.Errorf("%s permissions = %v, want only cookies, storage and scripting", name, perms)
		}
		hosts, _ := man["host_permissions"].([]any)
		if len(hosts) != 2 || hosts[0] != "https://*.slack.com/*" || hosts[1] != "http://127.0.0.1/*" {
			t.Errorf("%s host_permissions = %v", name, hosts)
		}
		for _, f := range []string{"background.js", "popup.html", "popup.js", "popup.css"} {
			if _, err := os.Stat(filepath.Join(base, f)); err != nil {
				t.Errorf("%s missing %s: %v", name, f, err)
			}
		}
	}
	bg, err := os.ReadFile(filepath.Join(paths.Chrome, "background.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/hello?nonce=", "/session", "slk-bridge-server:", "slk-bridge-session:", "localConfig_v2", "scripting.executeScript", "cookies.onChanged", "cookies.getAll"} {
		if !strings.Contains(string(bg), want) {
			t.Errorf("background.js does not contain %q", want)
		}
	}
}
