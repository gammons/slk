package slackclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/slack-go/slack"
)

// The submission request follows the captured shape: form fields
// token, client_token=web-<ms>, view_id, state with
// values[block_id][action_id] = {type, value} (see
// docs/superpowers/specs/2026-10-12-app-modals-research.md).
func TestViewSubmit_RequestShape(t *testing.T) {
	var gotForm map[string][]string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = map[string][]string(r.PostForm)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"view":null,"response_action":"clear"}`))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	values := map[string]map[string]ViewSubmitValue{
		"giphy:search_term": {"search_term": {Type: "plain_text_input", Value: "dancer"}},
	}
	view, action, errs, err := c.ViewSubmit(context.Background(), "V1", values)
	if err != nil {
		t.Fatal(err)
	}
	if view != nil || action != "clear" || errs != nil {
		t.Fatalf("view=%v action=%q errs=%v; want clear with no view", view, action, errs)
	}
	if got := gotForm["view_id"]; len(got) != 1 || got[0] != "V1" {
		t.Errorf("view_id = %v", got)
	}
	tok := gotForm["client_token"]
	if len(tok) != 1 || !strings.HasPrefix(tok[0], "web-") {
		t.Errorf("client_token = %v, want the web-<ms> shape", tok)
	}
	var state struct {
		Values map[string]map[string]struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"values"`
	}
	if err := json.Unmarshal([]byte(gotForm["state"][0]), &state); err != nil {
		t.Fatalf("state is not JSON: %v", err)
	}
	if v := state.Values["giphy:search_term"]["search_term"]; v.Value != "dancer" || v.Type != "plain_text_input" {
		t.Errorf("state values = %+v", state.Values)
	}
}

// A push answer carries the new view, which the caller shows.
func TestViewSubmit_PushCarriesTheView(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"view":{"id":"V2","team_id":"T1","type":"modal","blocks":[{"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"done"}}],"state":{"values":{}},"title":{"type":"plain_text","text":"Giphy"},"close":{"type":"plain_text","text":"Back"},"submit":{"type":"plain_text","text":"Share"}},"response_action":"push"}`))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	view, action, _, err := c.ViewSubmit(context.Background(), "V1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if action != "push" || view == nil || view.ID != "V2" {
		t.Fatalf("action=%q view=%+v; want the pushed V2", action, view)
	}
	if view.SubmitLabel != "Share" || view.CloseLabel != "Back" {
		t.Errorf("labels = %q/%q", view.SubmitLabel, view.CloseLabel)
	}
	var _ = slack.Message{} // keep the slack import honest
}

// A refusal surfaces as an error; the caller keeps the dialog.
func TestViewSubmit_RefusalIsAnError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_the_view_owner"}`))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	_, _, _, err := c.ViewSubmit(context.Background(), "V1", nil)
	if err == nil || !strings.Contains(err.Error(), "not_the_view_owner") {
		t.Fatalf("err = %v", err)
	}
}
