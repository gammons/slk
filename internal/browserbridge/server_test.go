package browserbridge

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func postSession(t *testing.T, base, secret, nonce, cookie string, tokens map[string]string) *http.Response {
	t.Helper()
	post := sessionPost{
		Cookie: cookie,
		Tokens: tokens,
		Nonce:  nonce,
		Proof:  SessionProof(secret, nonce, cookie, tokens),
	}
	data, err := json.Marshal(post)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/session", "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestServerHandshakeAcceptsPairedExtension(t *testing.T) {
	const secret = "s3cret"
	srv, err := Listen(freePort(t), secret)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	base := "http://" + srv.Addr()

	// The extension's step 1: ask for the server proof and check it.
	nonce := "abcdef0123456789"
	resp, err := http.Get(base + "/hello?nonce=" + nonce)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	_, _ = body.ReadFrom(resp.Body)
	resp.Body.Close()
	if got, want := strings.TrimSpace(body.String()), ServerProof(secret, nonce); got != want {
		t.Fatalf("server proof = %q, want %q", got, want)
	}

	// Step 2: post the cookie and workspace tokens with the session proof.
	cookie := "xoxd-AbC%2Fdef"
	tokens := map[string]string{"T2": "xoxc-two", "T1": "xoxc-one"}
	resp = postSession(t, base, secret, nonce, cookie, tokens)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	select {
	case got := <-srv.Sessions():
		if got.Cookie != cookie {
			t.Errorf("cookie = %q, want %q", got.Cookie, cookie)
		}
		if len(got.Tokens) != 2 || got.Tokens["T1"] != "xoxc-one" || got.Tokens["T2"] != "xoxc-two" {
			t.Errorf("tokens = %v, want both", got.Tokens)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("session was not delivered")
	}
}

func TestServerRejectsWrongProofsAndBadInputs(t *testing.T) {
	const secret = "s3cret"
	srv, err := Listen(freePort(t), secret)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	base := "http://" + srv.Addr()

	// A local process that does not know the secret gets a proof it cannot
	// match, and its session post is refused.
	wrongProof := ServerProof("other", "n1")
	if wrongProof == ServerProof(secret, "n1") {
		t.Fatal("different secrets produced the same proof")
	}
	post := sessionPost{Cookie: "xoxd-ok", Nonce: "n1", Proof: SessionProof("other", "n1", "xoxd-ok", nil)}
	data, _ := json.Marshal(post)
	resp, err := http.Post(base+"/session", "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong proof status = %d, want 403", resp.StatusCode)
	}

	for _, bad := range []string{"", "xoxd-", "xoxd-a b", "xoxd-a\nb", "not-a-cookie"} {
		resp := postSession(t, base, secret, "n2", bad, nil)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("bad cookie %q accepted", bad)
		}
	}

	// Tampered tokens with a proof for a different map must not pass.
	goodTokens := map[string]string{"T1": "xoxc-one"}
	tampered := map[string]string{"T1": "xoxc-evil"}
	p := sessionPost{
		Cookie: "xoxd-ok",
		Tokens: tampered,
		Nonce:  "n3",
		Proof:  SessionProof(secret, "n3", "xoxd-ok", goodTokens),
	}
	data, _ = json.Marshal(p)
	resp, err = http.Post(base+"/session", "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("tampered tokens status = %d, want 403", resp.StatusCode)
	}

	for name, tokens := range map[string]map[string]string{
		"bad team id":   {"bad team": "xoxc-one"},
		"bad token":     {"T1": "not-a-token"},
		"control token": {"T1": "xoxc-a\nb"},
	} {
		resp := postSession(t, base, secret, "n4", "xoxd-ok", tokens)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s accepted", name)
		}
	}

	select {
	case s := <-srv.Sessions():
		t.Fatalf("unexpected session delivered: %+v", s)
	default:
	}
}

func TestServerDeliversNewestSession(t *testing.T) {
	const secret = "s3cret"
	srv, err := Listen(freePort(t), secret)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	base := "http://" + srv.Addr()
	resp := postSession(t, base, secret, "n", "xoxd-one", map[string]string{"T1": "xoxc-one"})
	resp.Body.Close()
	resp = postSession(t, base, secret, "n", "xoxd-two", map[string]string{"T2": "xoxc-two"})
	resp.Body.Close()
	select {
	case got := <-srv.Sessions():
		if got.Cookie != "xoxd-two" || got.Tokens["T2"] != "xoxc-two" || len(got.Tokens) != 1 {
			t.Errorf("session = %+v, want newest", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no session")
	}
}

func TestSessionProofIsIndependentOfMapOrder(t *testing.T) {
	a := SessionProof("s", "n", "c", map[string]string{"T1": "xoxc-1", "T2": "xoxc-2"})
	b := SessionProof("s", "n", "c", map[string]string{"T2": "xoxc-2", "T1": "xoxc-1"})
	if a != b {
		t.Errorf("proof depends on map order: %s != %s", a, b)
	}
}
