package slackclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/slack-go/slack"

	"github.com/gammons/slk/internal/slackhttp"
)

// fileInfoServer answers every request with resp and records the last
// request's path and form.
func fileInfoServer(t *testing.T, resp string) (*Client, func() (string, url.Values)) {
	t.Helper()
	var path string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		path, form = r.URL.Path, r.Form
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, resp)
	}))
	t.Cleanup(srv.Close)
	return &Client{api: slack.New("xoxc-test", slack.OptionAPIURL(srv.URL+"/"))},
		func() (string, url.Values) { return path, form }
}

func TestGetFileInfo(t *testing.T) {
	c, last := fileInfoServer(t, `{"ok":true,"file":{"id":"F1","name":"report.csv","url_private":"https://files.slack.com/files-pri/T1-F1/report.csv"}}`)
	f, err := c.GetFileInfo(context.Background(), "F1")
	if err != nil {
		t.Fatalf("GetFileInfo: %v", err)
	}
	if path, form := last(); path != "/files.info" || form.Get("file") != "F1" {
		t.Errorf("request = %s file=%q, want /files.info file=F1", path, form.Get("file"))
	}
	if f.ID != "F1" || f.Name != "report.csv" || f.URLPrivate != "https://files.slack.com/files-pri/T1-F1/report.csv" {
		t.Errorf("file = %+v", f)
	}
}

func TestFileAuth(t *testing.T) {
	c := NewClient("xoxc-1", "d1")
	c.teamID = "T1"
	if got, want := c.FileAuth(), (slackhttp.TeamAuth{TeamID: "T1", Token: "xoxc-1", DCookie: "d1"}); got != want {
		t.Errorf("FileAuth = %+v, want %+v", got, want)
	}
}

func TestGetFileInfo_ErrorNamesTheFile(t *testing.T) {
	c, _ := fileInfoServer(t, `{"ok":false,"error":"file_not_found"}`)
	_, err := c.GetFileInfo(context.Background(), "F404")
	if err == nil || !strings.Contains(err.Error(), "F404") || !strings.Contains(err.Error(), "file_not_found") {
		t.Fatalf("err = %v, want it to name F404 and wrap file_not_found", err)
	}
}
