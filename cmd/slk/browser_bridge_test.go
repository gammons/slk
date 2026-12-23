package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gammons/slk/internal/browserbridge"
)

func testPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestWaitForBridgeSessionAcceptsExtensionSession(t *testing.T) {
	const secret = "pairing-secret"
	cfg := browserbridge.Config{Port: testPort(t), Secret: secret}
	var got browserbridge.Session
	open := func(url string) error {
		if url != slackAppURL {
			t.Errorf("opened %q, want Slack", url)
		}
		nonce := "nonce1"
		base := "http://127.0.0.1:" + strconv.Itoa(cfg.Port)
		resp, err := http.Get(base + "/hello?nonce=" + nonce)
		if err != nil {
			return err
		}
		resp.Body.Close()
		raw := "xoxd-AbC/def"
		tokens := map[string]string{"T1": "xoxc-abc"}
		body, _ := json.Marshal(map[string]any{
			"cookie": raw,
			"tokens": tokens,
			"nonce":  nonce,
			"proof":  browserbridge.SessionProof(secret, nonce, raw, tokens),
		})
		resp, err = http.Post(base+"/session", "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := waitForBridgeSession(ctx, cfg, open, time.Second, nil, func(session browserbridge.Session) (bool, error) {
		got = session
		return true, nil
	})
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if got.Cookie != "xoxd-AbC%2Fdef" {
		t.Errorf("cookie = %q, want URL-encoded", got.Cookie)
	}
	if got.Tokens["T1"] != "xoxc-abc" {
		t.Errorf("tokens = %v, want T1", got.Tokens)
	}
}

func TestWaitForBridgeSessionTimeout(t *testing.T) {
	cfg := browserbridge.Config{Port: testPort(t), Secret: "s"}
	err := waitForBridgeSession(context.Background(), cfg, func(string) error { return nil }, 20*time.Millisecond, nil,
		func(browserbridge.Session) (bool, error) { return true, nil })
	if !errors.Is(err, errBridgeTimeout) {
		t.Fatalf("err = %v, want errBridgeTimeout", err)
	}
}

func TestPrepareBrowserBridgeCreatesConfigAndExtensionOnce(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, paths, setup, err := prepareBrowserBridge()
	if err != nil {
		t.Fatal(err)
	}
	if !setup || cfg.Secret == "" || cfg.Port != browserbridge.DefaultPort {
		t.Fatalf("first prepare = %+v setup=%v", cfg, setup)
	}
	for _, f := range []string{
		filepath.Join(paths.Chrome, "manifest.json"),
		filepath.Join(paths.Firefox, "manifest.json"),
		filepath.Join(paths.Chrome, "background.js"),
	} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	cfg2, _, setup2, err := prepareBrowserBridge()
	if err != nil || setup2 || cfg2 != cfg {
		t.Errorf("second prepare = %+v setup=%v err=%v, want the same config and no setup", cfg2, setup2, err)
	}
}
