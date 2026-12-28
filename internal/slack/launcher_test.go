package slackclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkspaceDomainsAt(t *testing.T) {
	page := `<html>
<a href="https://maruhub.slack.com/messages">Maru HUB</a>
<a href="https://maruhub.slack.com/">dup</a>
<a href="https://zfort.enterprise.slack.com/home">Zfort</a>
<a href="https://api.slack.com/docs">docs</a>
<a href="https://app.slack.com/client">client</a>
<a href="https://slack.com/signin">signin</a>
<a href="https://example.com/other">other</a>
</html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, err := r.Cookie("d")
		if err != nil || d.Value != "xoxd-test" {
			t.Errorf("request did not carry the d cookie: %v", r.Cookies())
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	got, err := workspaceDomainsAt(context.Background(), srv.Client(), srv.URL, "xoxd-test")
	if err != nil {
		t.Fatalf("workspaceDomainsAt: %v", err)
	}
	want := []string{"maruhub", "zfort.enterprise"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("domains = %v, want %v", got, want)
	}
}

func TestWorkspaceDomainsAt429(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	_, err := workspaceDomainsAt(context.Background(), srv.Client(), srv.URL, "xoxd-test")
	if err == nil {
		t.Fatal("expected an error after repeated 429s")
	}
	if n != 3 {
		t.Errorf("attempts = %d, want 3", n)
	}
}
