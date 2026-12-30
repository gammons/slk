package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gammons/slk/internal/config"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slackhttp"
	"github.com/slack-go/slack"
)

func runFilesCLIForTest(t *testing.T, client *fakeCLIClient, tokens []config.OrderedToken, newDL func(*slackhttp.AuthResolver, string) fileDownloader, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, workspace string) (cliClient, userSearcher, error) {
			client.openWorkspace = workspace
			return client, nil, nil
		},
		listWorkspaces: func() ([]config.OrderedToken, error) { return tokens, nil },
		newDownloader:  newDL,
	}
	err := dispatchCLICommand(context.Background(), env, "files", args)
	return stdout.String(), stderr.String(), err
}

// fileServer serves body as text/csv at any path.
func fileServer(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The file is saved under its name, not its title (a bot's title can be
// a description with slashes and no extension), and the path is printed.
func TestFilesDownload_SavesFileUnderItsName(t *testing.T) {
	base := fileServer(t, "a,b\n1,2\n")
	fc := &fakeCLIClient{fileInfo: map[string]*slack.File{"F1": {
		ID: "F1", Name: "report.csv", Title: "recent/report w/ filters",
		URLPrivate: base + "/files-pri/T1-F1/report.csv",
	}}}
	dir := t.TempDir()

	// The downloader defaultCLIEnv wires up, which the real command uses.
	newDL := defaultCLIEnv().newDownloader
	out, _, err := runFilesCLIForTest(t, fc, nil, newDL, "download", "--file-id", "F1", "--output", dir)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	want := filepath.Join(dir, "report.csv")
	if out != want+"\n" {
		t.Errorf("stdout = %q, want %q", out, want+"\n")
	}
	if got, err := os.ReadFile(want); err != nil || string(got) != "a,b\n1,2\n" {
		t.Errorf("saved file = %q, %v", got, err)
	}
	if !slices.Equal(fc.fileInfoCalls, []string{"F1"}) {
		t.Errorf("files.info calls = %v, want [F1]", fc.fileInfoCalls)
	}

	out, _, err = runFilesCLIForTest(t, fc, nil, newDL, "download", "--file-id", "F1", "--output", dir, "--json")
	if err != nil {
		t.Fatalf("download --json: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	// A second download never overwrites the first.
	if got["ok"] != true || got["file_id"] != "F1" || got["name"] != "report.csv" || got["path"] != filepath.Join(dir, "report-2.csv") {
		t.Errorf("json = %v", got)
	}
}

type recordingDownloader struct {
	resolver  *slackhttp.AuthResolver
	dir       string
	url, name string
	err       error
}

func (r *recordingDownloader) new(resolver *slackhttp.AuthResolver, dir string) fileDownloader {
	r.resolver, r.dir = resolver, dir
	return r
}

func (r *recordingDownloader) Download(_ context.Context, rawURL, name string) (string, error) {
	r.url, r.name = rawURL, name
	if r.err != nil {
		return "", r.err
	}
	return filepath.Join(r.dir, name), nil
}

// Every configured workspace's credentials reach the downloader's
// resolver, as in the TUI: a file's own team gets its token, any other
// team each workspace's in turn. Without --output it saves to the
// current directory, as an absolute path.
func TestFilesDownload_UsesEveryWorkspaceTokenAndCurrentDir(t *testing.T) {
	fc := &fakeCLIClient{fileInfo: map[string]*slack.File{"F1": {
		ID: "F1", Name: "report.csv", URLPrivate: "https://files.slack.com/files-pri/T2-F1/report.csv",
	}}}
	tokens := []config.OrderedToken{
		{Token: slackclient.Token{TeamID: "T1", AccessToken: "xoxc-1", Cookie: "d1"}},
		{Token: slackclient.Token{TeamID: "T2", AccessToken: "xoxc-2", Cookie: "d2"}},
	}
	rec := &recordingDownloader{}
	if _, _, err := runFilesCLIForTest(t, fc, tokens, rec.new, "download", "--file-id", "F1", "--workspace", "acme"); err != nil {
		t.Fatalf("download: %v", err)
	}
	t1 := slackhttp.TeamAuth{TeamID: "T1", Token: "xoxc-1", DCookie: "d1"}
	t2 := slackhttp.TeamAuth{TeamID: "T2", Token: "xoxc-2", DCookie: "d2"}
	if got := rec.resolver.AuthsForURL(rec.url); !slices.Equal(got, []slackhttp.TeamAuth{t2}) {
		t.Errorf("auths for the file's team = %+v, want T2's", got)
	}
	if got := rec.resolver.AuthsForURL("https://files.slack.com/files-pri/T9-F9/other.csv"); !slices.Equal(got, []slackhttp.TeamAuth{t1, t2}) {
		t.Errorf("auths for another team = %+v, want T1's then T2's", got)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if rec.dir != wd || rec.url != "https://files.slack.com/files-pri/T2-F1/report.csv" || rec.name != "report.csv" {
		t.Errorf("download dir=%q url=%q name=%q, want dir %q", rec.dir, rec.url, rec.name, wd)
	}
	if fc.openWorkspace != "acme" {
		t.Errorf("opened workspace %q, want acme", fc.openWorkspace)
	}
}

// The selected workspace sends the credentials its client uses, even when
// the store still holds an older token (open refreshed it but couldn't
// save it); the other workspaces' come from the store.
func TestFilesDownload_UsesTheClientsCredentials(t *testing.T) {
	fc := &fakeCLIClient{
		fileInfo: map[string]*slack.File{"F1": {
			ID: "F1", Name: "report.csv", URLPrivate: "https://files.slack.com/files-pri/T1-F1/report.csv",
		}},
		fileAuth: slackhttp.TeamAuth{TeamID: "T1", Token: "xoxc-fresh", DCookie: "d-fresh"},
	}
	tokens := []config.OrderedToken{
		{Token: slackclient.Token{TeamID: "T1", AccessToken: "xoxc-stale", Cookie: "d-stale"}},
		{Token: slackclient.Token{TeamID: "T2", AccessToken: "xoxc-2", Cookie: "d2"}},
	}
	rec := &recordingDownloader{}
	if _, _, err := runFilesCLIForTest(t, fc, tokens, rec.new, "download", "--file-id", "F1"); err != nil {
		t.Fatalf("download: %v", err)
	}
	fresh := slackhttp.TeamAuth{TeamID: "T1", Token: "xoxc-fresh", DCookie: "d-fresh"}
	t2 := slackhttp.TeamAuth{TeamID: "T2", Token: "xoxc-2", DCookie: "d2"}
	if got := rec.resolver.AuthsForURL(rec.url); !slices.Equal(got, []slackhttp.TeamAuth{fresh}) {
		t.Errorf("auths for the selected team = %+v, want the client's", got)
	}
	if got := rec.resolver.AuthsForURL("https://files.slack.com/files-pri/T9-F9/other.csv"); !slices.Equal(got, []slackhttp.TeamAuth{fresh, t2}) {
		t.Errorf("auths for another team = %+v, want the client's then T2's stored ones", got)
	}
}

func TestFilesDownload_Errors(t *testing.T) {
	file := map[string]*slack.File{"F1": {ID: "F1", Name: "report.csv", URLPrivate: "https://files.slack.com/files-pri/T1-F1/report.csv"}}

	t.Run("missing --file-id is a usage error", func(t *testing.T) {
		fc := &fakeCLIClient{fileInfo: file}
		_, _, err := runFilesCLIForTest(t, fc, nil, (&recordingDownloader{}).new, "download")
		if cliExitCode(err) != 2 || len(fc.fileInfoCalls) != 0 {
			t.Fatalf("err = %v (exit %d), files.info calls %v; want exit 2 and no call", err, cliExitCode(err), fc.fileInfoCalls)
		}
	})
	t.Run("unexpected argument is a usage error", func(t *testing.T) {
		fc := &fakeCLIClient{fileInfo: file}
		_, _, err := runFilesCLIForTest(t, fc, nil, (&recordingDownloader{}).new, "download", "--file-id", "F1", "extra")
		if cliExitCode(err) != 2 || len(fc.fileInfoCalls) != 0 {
			t.Fatalf("err = %v (exit %d), files.info calls %v; want exit 2 and no call", err, cliExitCode(err), fc.fileInfoCalls)
		}
	})
	t.Run("files.info failure stops before downloading", func(t *testing.T) {
		rec := &recordingDownloader{}
		_, _, err := runFilesCLIForTest(t, &fakeCLIClient{}, nil, rec.new, "download", "--file-id", "F404")
		if cliExitCode(err) != 1 || rec.url != "" {
			t.Fatalf("err = %v (exit %d), downloaded %q; want exit 1 and no download", err, cliExitCode(err), rec.url)
		}
	})
	t.Run("open failure is returned", func(t *testing.T) {
		env := cliEnv{
			stdin: strings.NewReader(""), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{},
			open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
				return nil, nil, errors.New("connecting to T1: invalid_auth")
			},
			newDownloader: (&recordingDownloader{}).new,
		}
		err := dispatchCLICommand(context.Background(), env, "files", []string{"download", "--file-id", "F1"})
		if cliExitCode(err) != 1 || err == nil || !strings.Contains(err.Error(), "invalid_auth") {
			t.Fatalf("err = %v (exit %d), want the open error with exit 1", err, cliExitCode(err))
		}
	})
	t.Run("token store failure stops before downloading", func(t *testing.T) {
		rec := &recordingDownloader{}
		var stdout, stderr bytes.Buffer
		env := cliEnv{
			stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr,
			open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
				return &fakeCLIClient{fileInfo: file}, nil, nil
			},
			listWorkspaces: func() ([]config.OrderedToken, error) { return nil, errors.New("list tokens: permission denied") },
			newDownloader:  rec.new,
		}
		err := dispatchCLICommand(context.Background(), env, "files", []string{"download", "--file-id", "F1"})
		if cliExitCode(err) != 1 || rec.url != "" {
			t.Fatalf("err = %v (exit %d), downloaded %q; want exit 1 and no download", err, cliExitCode(err), rec.url)
		}
	})
	t.Run("download failure is reported as JSON", func(t *testing.T) {
		rec := &recordingDownloader{err: errors.New("HTTP 403")}
		out, stderr, err := runFilesCLIForTest(t, &fakeCLIClient{fileInfo: file}, nil, rec.new, "download", "--file-id", "F1", "--json")
		if cliExitCode(err) != 1 || out != "" || !strings.Contains(stderr, `"code":"failed"`) || !strings.Contains(stderr, "HTTP 403") {
			t.Fatalf("err = %v, stdout %q, stderr %q", err, out, stderr)
		}
	})
}
