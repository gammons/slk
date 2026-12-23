package slackclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSetThreadFollowed_PostsToTheMatchingEndpoint(t *testing.T) {
	for _, tc := range []struct {
		follow bool
		method string
	}{
		{follow: true, method: "subscriptions.thread.add"},
		{follow: false, method: "subscriptions.thread.remove"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			var gotPath, gotBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				body, _ := io.ReadAll(r.Body)
				gotBody = string(body)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			if err := newTestClient(srv).SetThreadFollowed(context.Background(), "C1", "1.000100", tc.follow); err != nil {
				t.Fatalf("SetThreadFollowed: %v", err)
			}

			if !strings.HasSuffix(gotPath, "/"+tc.method) {
				t.Errorf("path = %q, want %s", gotPath, tc.method)
			}
			form, _ := url.ParseQuery(gotBody)
			if form.Get("channel") != "C1" || form.Get("thread_ts") != "1.000100" {
				t.Errorf("form = %v, want channel C1 and thread_ts 1.000100", form)
			}
		})
	}
}

// The caller drops the thread from the Threads list on success, so a
// refusal inside an HTTP 200 has to come back as an error.
func TestSetThreadFollowed_NotOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"thread_not_found"}`))
	}))
	defer srv.Close()

	err := newTestClient(srv).SetThreadFollowed(context.Background(), "C1", "1.000100", false)
	if err == nil || !strings.Contains(err.Error(), "thread_not_found") {
		t.Fatalf("err = %v, want Slack's thread_not_found", err)
	}
}
