package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gammons/slk/internal/config"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/slackhttp"
	"github.com/slack-go/slack"
)

type fakeCLIClient struct {
	teamID        string
	teamName      string
	enterpriseID  string
	userID        string
	userName      string
	calls         []string
	sentChannel   string
	sentThreadTS  string
	sentText      string
	sentBroadcast bool
	uploadedFiles []string
	permalink     string
	permalinkErr  error
	unreads       []slackclient.UnreadInfo
	getUnreadErr  error
	threads       slackclient.ThreadsAggregate
	channels      []slack.Channel
	getChansErr   error
	convInfo      map[string]*slack.Channel
	convInfoCalls []string
	history       []slack.Message
	replies       []slack.Message
	searchRes     *slack.SearchMessages
	searchQuery   string
	sendErr       error
	postFormFn    func(ctx context.Context, method string, form url.Values) ([]byte, error)
	fileInfo      map[string]*slack.File
	fileInfoCalls []string
	openWorkspace string
	fileAuth      slackhttp.TeamAuth
}

func (f *fakeCLIClient) TeamID() string       { return f.teamID }
func (f *fakeCLIClient) TeamName() string     { return f.teamName }
func (f *fakeCLIClient) EnterpriseID() string { return f.enterpriseID }
func (f *fakeCLIClient) IsGridMember() bool {
	return f.enterpriseID != "" && f.enterpriseID != f.teamID
}
func (f *fakeCLIClient) UserID() string   { return f.userID }
func (f *fakeCLIClient) UserName() string { return f.userName }
func (f *fakeCLIClient) PostForm(ctx context.Context, method string, form url.Values) ([]byte, error) {
	if f.postFormFn != nil {
		return f.postFormFn(ctx, method, form)
	}
	return nil, errors.New("unexpected PostForm call: " + method)
}

func (f *fakeCLIClient) SendMessage(_ context.Context, channelID, text string) (string, string, error) {
	f.calls = append(f.calls, "SendMessage")
	f.sentChannel = channelID
	f.sentText = text
	if f.sendErr != nil {
		return "", "", f.sendErr
	}
	return "1712345678.000100", text, nil
}

func (f *fakeCLIClient) SendReply(_ context.Context, channelID, threadTS, text string, broadcast bool) (string, string, error) {
	f.calls = append(f.calls, "SendReply")
	f.sentChannel = channelID
	f.sentThreadTS = threadTS
	f.sentText = text
	f.sentBroadcast = broadcast
	if f.sendErr != nil {
		return "", "", f.sendErr
	}
	return "1712345678.000200", text, nil
}

func (f *fakeCLIClient) EditMessage(_ context.Context, channelID, _, text string) (string, error) {
	f.calls = append(f.calls, "EditMessage")
	f.sentChannel = channelID
	f.sentText = text
	return text, nil
}

func (f *fakeCLIClient) RemoveMessage(_ context.Context, _, _ string) error {
	f.calls = append(f.calls, "RemoveMessage")
	return nil
}

func (f *fakeCLIClient) AddReaction(_ context.Context, _, _, emoji string) error {
	f.calls = append(f.calls, "AddReaction:"+emoji)
	return nil
}

func (f *fakeCLIClient) RemoveReaction(_ context.Context, _, _, emoji string) error {
	f.calls = append(f.calls, "RemoveReaction:"+emoji)
	return nil
}

func (f *fakeCLIClient) OpenConversation(_ context.Context, userIDs []string) (string, bool, error) {
	f.calls = append(f.calls, "OpenConversation:"+strings.Join(userIDs, ","))
	return "D0OPENED123", true, nil
}

func (f *fakeCLIClient) UploadFiles(_ context.Context, channelID, threadTS, caption string, files []slackclient.FileUpload, _ func(done, total int)) error {
	f.calls = append(f.calls, "UploadFiles")
	f.sentChannel = channelID
	f.sentThreadTS = threadTS
	f.sentText = caption
	for _, u := range files {
		f.uploadedFiles = append(f.uploadedFiles, u.Filename)
	}
	return nil
}

func (f *fakeCLIClient) GetPermalink(_ context.Context, _, _, _ string) (string, error) {
	if f.permalinkErr != nil {
		return "", f.permalinkErr
	}
	return f.permalink, nil
}

func (f *fakeCLIClient) GetChannels(ctx context.Context) ([]slack.Channel, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.getChansErr != nil {
		return nil, f.getChansErr
	}
	return f.channels, nil
}

func (f *fakeCLIClient) GetConversationInfo(ctx context.Context, channelID string) (*slack.Channel, error) {
	f.convInfoCalls = append(f.convInfoCalls, channelID)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if ch, ok := f.convInfo[channelID]; ok {
		return ch, nil
	}
	return nil, slack.SlackErrorResponse{Err: "channel_not_found"}
}

func (f *fakeCLIClient) FileAuth() slackhttp.TeamAuth { return f.fileAuth }

func (f *fakeCLIClient) GetFileInfo(_ context.Context, fileID string) (*slack.File, error) {
	f.fileInfoCalls = append(f.fileInfoCalls, fileID)
	if file, ok := f.fileInfo[fileID]; ok {
		return file, nil
	}
	return nil, slack.SlackErrorResponse{Err: "file_not_found"}
}

func (f *fakeCLIClient) GetHistory(_ context.Context, _ string, _ int, _ string) ([]slack.Message, error) {
	return f.history, nil
}

func (f *fakeCLIClient) GetReplies(_ context.Context, _, _ string) ([]slack.Message, error) {
	return f.replies, nil
}

func (f *fakeCLIClient) GetUnreadCounts() ([]slackclient.UnreadInfo, slackclient.ThreadsAggregate, int, error) {
	if f.getUnreadErr != nil {
		return nil, slackclient.ThreadsAggregate{}, 0, f.getUnreadErr
	}
	return f.unreads, f.threads, 0, nil
}

func (f *fakeCLIClient) MarkChannel(_ context.Context, _, ts string) error {
	f.calls = append(f.calls, "MarkChannel:"+ts)
	return nil
}

func (f *fakeCLIClient) MarkThread(_ context.Context, _, threadTS, ts string) error {
	f.calls = append(f.calls, "MarkThread:"+threadTS+":"+ts)
	return nil
}

func (f *fakeCLIClient) SearchMessages(_ context.Context, query string, _ int) (*slack.SearchMessages, error) {
	f.searchQuery = query
	return f.searchRes, nil
}

type fakeUserSearcher struct {
	users []edge.User
}

func (f fakeUserSearcher) UsersSearch(_ context.Context, _, _ string, _ []string) ([]edge.User, error) {
	return f.users, nil
}

func runCLIForTest(t *testing.T, client *fakeCLIClient, searcher userSearcher, stdin string, group string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(stdin),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return client, searcher, nil
		},
	}
	err := dispatchCLICommand(context.Background(), env, group, args)
	return stdout.String(), stderr.String(), err
}

func TestMessagesSendTextAndReply(t *testing.T) {
	fc := &fakeCLIClient{permalink: "https://nvestiv.slack.com/archives/C1/p1"}
	out, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C0123", "--message", "hi", "--json")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	if got["ok"] != true || got["channel"] != "C0123" || got["ts"] != "1712345678.000100" || got["permalink"] == "" {
		t.Fatalf("unexpected payload: %#v", got)
	}

	// Thread reply with broadcast + user ID auto-DM
	fc2 := &fakeCLIClient{}
	_, _, err = runCLIForTest(t, fc2, nil, "", "messages", "send",
		"--recipient-id", "U0999",
		"--thread-ts", "1712345678.000001",
		"--broadcast",
		"--message", "reply")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc2.sentChannel != "D0OPENED123" || !fc2.sentBroadcast || fc2.sentThreadTS != "1712345678.000001" {
		t.Fatalf("unexpected reply state: %+v", fc2)
	}
}

func TestMessagesSendStdinAndMessageFile(t *testing.T) {
	tricky := "Build `main` failed:\n  \"tests\" step, see $LOG\n\nit's \\ $(not) run"
	fc := &fakeCLIClient{}
	_, _, err := runCLIForTest(t, fc, nil, tricky, "messages", "send", "--recipient-id", "C0123", "--message-file", "-")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.sentText != tricky {
		t.Fatalf("stdin text mangled:\ngot:  %q\nwant: %q", fc.sentText, tricky)
	}

	// Reject both --message and --message-file
	_, stderr, err := runCLIForTest(t, fc, nil, tricky, "messages", "send", "--recipient-id", "C0123", "--message", "a", "--message-file", "-", "--json")
	if !errors.Is(err, errJSONReported) {
		t.Fatalf("expected errJSONReported, got %v", err)
	}
	if !strings.Contains(stderr, `"error"`) {
		t.Fatalf("expected JSON error on stderr, got %q", stderr)
	}

	// Enforce stdin size limit
	oversize := strings.Repeat("a", maxMessageStdinBytes+10)
	_, _, err = runCLIForTest(t, fc, nil, oversize, "messages", "send", "--recipient-id", "C0123", "--message-file", "-")
	if err == nil {
		t.Fatal("expected size limit error")
	}
}

func TestMessagesSendMultiFileUpload(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.txt")
	f2 := filepath.Join(dir, "b.md")
	if err := os.WriteFile(f1, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}
	fc := &fakeCLIClient{}
	out, _, err := runCLIForTest(t, fc, nil, "", "messages", "send",
		"--recipient-id", "C0123",
		"--message", "attached",
		"--file", f1,
		"--file", f2,
		"--json")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if strings.Join(fc.uploadedFiles, ",") != "a.txt,b.md" || fc.sentText != "attached" {
		t.Fatalf("unexpected upload: files=%v text=%q", fc.uploadedFiles, fc.sentText)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["files"] != float64(2) {
		t.Fatalf("unexpected json: %q (%v)", out, err)
	}
}

func TestDryRunMakesZeroWriteCalls(t *testing.T) {
	cases := [][]string{
		{"messages", "send", "--recipient-id", "U0123", "--message", "hi", "--dry-run", "--json"},
		{"messages", "edit", "--channel-id", "C0123", "--timestamp", "1.1", "--message", "new", "--dry-run", "--json"},
		{"messages", "delete", "--channel-id", "C0123", "--timestamp", "1.1", "--dry-run", "--json"},
		{"messages", "react", "--channel-id", "C0123", "--timestamp", "1.1", "--emoji", ":thumbsup:", "--dry-run", "--json"},
		{"messages", "unreact", "--channel-id", "C0123", "--timestamp", "1.1", "--emoji", "thumbsup", "--dry-run", "--json"},
		{"conversations", "mark-read", "C0123", "--dry-run", "--json"},
	}
	for _, tc := range cases {
		fc := &fakeCLIClient{}
		out, _, err := runCLIForTest(t, fc, nil, "", tc[0], tc[1:]...)
		if err != nil {
			t.Fatalf("%v: unexpected err: %v", tc, err)
		}
		if len(fc.calls) != 0 {
			t.Fatalf("%v: dry-run made write calls: %v", tc, fc.calls)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil || got["dry_run"] != true {
			t.Fatalf("%v: unexpected dry-run json: %q (%v)", tc, out, err)
		}
	}
}

func TestMessagesReactNormalizesColons(t *testing.T) {
	fc := &fakeCLIClient{}
	out, _, err := runCLIForTest(t, fc, nil, "", "messages", "react", "--channel-id", "C1", "--timestamp", "1.1", "--emoji", ":rocket:")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Reacted :rocket:") {
		t.Fatalf("expected 'Reacted :rocket:' output, got %q", out)
	}
	out, _, err = runCLIForTest(t, fc, nil, "", "messages", "unreact", "--channel-id", "C1", "--timestamp", "1.1", "--emoji", ":rocket:")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Unreacted :rocket:") {
		t.Fatalf("expected 'Unreacted :rocket:' output, got %q", out)
	}
	if strings.Join(fc.calls, ",") != "AddReaction:rocket,RemoveReaction:rocket" {
		t.Fatalf("unexpected calls: %v", fc.calls)
	}
}

func TestConversationsUnreadJSONMatchesSlackCLI(t *testing.T) {
	fc := &fakeCLIClient{
		channels: []slack.Channel{
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C01"}, Name: "general"}},
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C02"}, Name: "quiet"}},
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "D01", User: "U42", IsIM: true}}},
		},
		unreads: []slackclient.UnreadInfo{
			{ChannelID: "C01", HasUnread: true, MentionCount: 2},
			{ChannelID: "C02", HasUnread: false, MentionCount: 0},
			{ChannelID: "D01", HasUnread: true, MentionCount: 0},
		},
		threads: slackclient.ThreadsAggregate{HasUnreads: true, MentionCount: 1},
	}
	out, _, err := runCLIForTest(t, fc, nil, "", "conversations", "unread", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		UnreadChannels []cliUnreadChannel `json:"unread_channels"`
		Threads        cliUnreadThreads   `json:"threads"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.UnreadChannels) != 2 {
		t.Fatalf("expected 2 unread channels (filtering out C02), got %+v", got.UnreadChannels)
	}
	if got.UnreadChannels[0].Name != "general" || !got.UnreadChannels[0].HasUnreads || got.UnreadChannels[0].MentionCount != 2 {
		t.Fatalf("unexpected unread_channels[0]: %+v", got.UnreadChannels[0])
	}
	if got.UnreadChannels[1].ID != "D01" || got.UnreadChannels[1].User != "U42" {
		t.Fatalf("unexpected unread_channels[1]: %+v", got.UnreadChannels[1])
	}
	if !got.Threads.HasUnreads || got.Threads.MentionCount != 1 {
		t.Fatalf("unexpected threads: %+v", got.Threads)
	}

	// All caught up emits empty array + message
	fcEmpty := &fakeCLIClient{
		unreads: []slackclient.UnreadInfo{{ChannelID: "C02", HasUnread: false, MentionCount: 0}},
	}
	out, _, err = runCLIForTest(t, fcEmpty, nil, "", "conversations", "unread")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "All caught up!") {
		t.Fatalf("expected caught up message, got %q", out)
	}
}

func TestConversationsMarkReadDefaultsToLatest(t *testing.T) {
	fc := &fakeCLIClient{
		history: []slack.Message{{Msg: slack.Msg{Timestamp: "1712345678.999999"}}},
	}
	if _, _, err := runCLIForTest(t, fc, nil, "", "conversations", "mark-read", "C0123"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fc.calls, ",") != "MarkChannel:1712345678.999999" {
		t.Fatalf("unexpected calls: %v", fc.calls)
	}
}

func TestSearchPeopleExternalAndDeletedFiltered(t *testing.T) {
	fc := &fakeCLIClient{teamID: "T_LOCAL"}
	u1 := edge.User{ID: "U1", Name: "paul", TeamID: "T_CAASA"}
	u1.Profile.RealName = "Paul Koonar"
	u2 := edge.User{ID: "U2", Name: "ghost", TeamID: "T_LOCAL", Deleted: true}
	u2.Profile.RealName = "Deleted User"
	searcher := fakeUserSearcher{users: []edge.User{u1, u2}}
	out, _, err := runCLIForTest(t, fc, searcher, "", "search", "people", "paul", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		People []cliPerson `json:"people"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.People) != 1 || got.People[0].ID != "U1" || !got.People[0].IsExternal {
		t.Fatalf("unexpected people: %+v", got.People)
	}
}

func TestMessagesEditReturnsTimestampNotText(t *testing.T) {
	fc := &fakeCLIClient{}
	out, _, err := runCLIForTest(t, fc, nil, "", "messages", "edit",
		"--channel-id", "C0123",
		"--timestamp", "1712345678.000100",
		"--message", "updated body",
		"--json")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	if got["ok"] != true || got["channel"] != "C0123" || got["ts"] != "1712345678.000100" {
		t.Fatalf("unexpected edit json: %#v", got)
	}
}

func TestHelpExitsCleanly(t *testing.T) {
	cases := [][]string{
		{"messages", "send", "--help"},
		{"messages", "edit", "-h"},
		{"conversations", "unread", "--help"},
		{"search", "people", "--help"},
		{"files", "download", "--help"},
	}
	for _, tc := range cases {
		_, _, err := runCLIForTest(t, &fakeCLIClient{}, nil, "", tc[0], tc[1:]...)
		if err != nil {
			t.Fatalf("%v: expected nil error on help, got %v", tc, err)
		}
	}
}

func TestSearchMessagesPreservesNegationAndNilGuard(t *testing.T) {
	fc := &fakeCLIClient{searchRes: &slack.SearchMessages{}}
	if _, _, err := runCLIForTest(t, fc, nil, "", "search", "messages", "deploy", "-staging", "--json"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.searchQuery != "deploy -staging" {
		t.Fatalf("expected query %q, got %q", "deploy -staging", fc.searchQuery)
	}

	// Nil search result should not panic in text mode.
	fcNil := &fakeCLIClient{searchRes: nil}
	if _, _, err := runCLIForTest(t, fcNil, nil, "", "search", "messages", "deploy"); err != nil {
		t.Fatalf("unexpected err on nil result: %v", err)
	}
}

func TestMessagesSendValidationAndDryRunEmptyFiles(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fc := &fakeCLIClient{}

	if _, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--message", "hi", "--broadcast"); err == nil {
		t.Fatal("expected error for --broadcast without --thread-ts")
	}
	if _, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--thread-ts", "1.1", "--broadcast", "--file", empty); err == nil {
		t.Fatal("expected error for --broadcast with --file")
	}
	if _, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--file", empty, "--dry-run"); err == nil {
		t.Fatal("expected error for empty --file")
	}
	if _, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--file", dir, "--dry-run"); err == nil {
		t.Fatal("expected error for directory --file")
	}

	out, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--message", "hi", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(out, `"files": []`) {
		t.Fatalf("expected empty array for files in dry-run json, got %s", out)
	}
}

func TestConversationsReadThreadLimit(t *testing.T) {
	fc := &fakeCLIClient{
		replies: []slack.Message{
			{Msg: slack.Msg{Timestamp: "1.0", Text: "first"}},
			{Msg: slack.Msg{Timestamp: "2.0", Text: "second"}},
			{Msg: slack.Msg{Timestamp: "3.0", Text: "third"}},
		},
	}
	out, _, err := runCLIForTest(t, fc, nil, "", "conversations", "read", "C1", "--thread-ts", "1.0", "--limit", "2")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if strings.Contains(out, "first") || !strings.Contains(out, "second") || !strings.Contains(out, "third") {
		t.Fatalf("expected last 2 replies, got %q", out)
	}
}

func TestUnexpectedPositionalArgsRejected(t *testing.T) {
	cases := [][]string{
		{"messages", "send", "--recipient-id", "C1", "--message", "hi", "extra"},
		{"messages", "edit", "--channel-id", "C1", "--timestamp", "1.1", "--message", "hi", "extra"},
		{"messages", "delete", "--channel-id", "C1", "--timestamp", "1.1", "extra"},
		{"messages", "react", "--channel-id", "C1", "--timestamp", "1.1", "--emoji", "ok", "extra"},
		{"conversations", "list", "extra"},
		{"conversations", "unread", "extra"},
	}
	for _, tc := range cases {
		if _, _, err := runCLIForTest(t, &fakeCLIClient{}, nil, "", tc[0], tc[1:]...); err == nil {
			t.Fatalf("%v: expected error for unexpected positional arg", tc)
		}
	}
}

func TestWorkspaceListAndWhoami(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		listWorkspaces: func() ([]config.OrderedToken, error) {
			return []config.OrderedToken{
				{Slug: "nvestiv", Token: slackclient.Token{TeamID: "T1", TeamName: "Nvestiv", Domain: "nvestiv"}},
			}, nil
		},
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return &fakeCLIClient{teamID: "T1", teamName: "Nvestiv", userID: "U1", userName: "pauli"}, nil, nil
		},
	}

	if err := dispatchCLICommand(context.Background(), env, "workspace", []string{"list", "--json"}); err != nil {
		t.Fatalf("workspace list: %v", err)
	}
	var listGot struct {
		Workspaces []cliWorkspaceInfo `json:"workspaces"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &listGot); err != nil || len(listGot.Workspaces) != 1 || listGot.Workspaces[0].Slug != "nvestiv" {
		t.Fatalf("unexpected workspace list json: %s (%v)", stdout.String(), err)
	}

	stdout.Reset()
	if err := dispatchCLICommand(context.Background(), env, "workspace", []string{"whoami", "--json"}); err != nil {
		t.Fatalf("workspace whoami: %v", err)
	}
	var who map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &who); err != nil {
		t.Fatalf("invalid whoami json: %v", err)
	}
	if who["ok"] != true || who["team_id"] != "T1" || who["user_id"] != "U1" || who["user_name"] != "pauli" {
		t.Fatalf("unexpected whoami payload: %#v", who)
	}
}

func TestWorkspaceEnvFallbackAndExitCodes(t *testing.T) {
	var gotWorkspace string
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		getenv: func(k string) string {
			if k == "SLK_WORKSPACE" {
				return "nvestiv"
			}
			return ""
		},
		open: func(_ context.Context, ws string) (cliClient, userSearcher, error) {
			gotWorkspace = ws
			return &fakeCLIClient{teamID: "T1", teamName: "Nvestiv", userID: "U1", userName: "pauli"}, nil, nil
		},
	}
	if err := dispatchCLICommand(context.Background(), env, "workspace", []string{"whoami"}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotWorkspace != "nvestiv" {
		t.Fatalf("expected SLK_WORKSPACE fallback 'nvestiv', got %q", gotWorkspace)
	}

	// Explicit --workspace flag overrides SLK_WORKSPACE.
	if err := dispatchCLICommand(context.Background(), env, "workspace", []string{"whoami", "--workspace", "other"}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotWorkspace != "other" {
		t.Fatalf("expected --workspace override 'other', got %q", gotWorkspace)
	}

	// Usage error returns exit code 2 and JSON code "usage".
	stderr.Reset()
	err := dispatchCLICommand(context.Background(), env, "messages", []string{"send", "--json"})
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit code 2 for missing --recipient-id, got %d (%v)", cliExitCode(err), err)
	}
	var errDoc map[string]string
	if jerr := json.Unmarshal(stderr.Bytes(), &errDoc); jerr != nil || errDoc["code"] != "usage" || errDoc["error"] == "" {
		t.Fatalf("unexpected JSON error payload: %q (%v)", stderr.String(), jerr)
	}

	// Runtime error returns exit code 1 and JSON code "failed".
	stderr.Reset()
	env.open = func(_ context.Context, _ string) (cliClient, userSearcher, error) {
		return &fakeCLIClient{sendErr: errors.New("channel_not_found")}, nil, nil
	}
	err = dispatchCLICommand(context.Background(), env, "messages", []string{"send", "--recipient-id", "C1", "--message", "hi", "--json"})
	if cliExitCode(err) != 1 {
		t.Fatalf("expected exit code 1 for Slack error, got %d (%v)", cliExitCode(err), err)
	}
	errDoc = nil
	if jerr := json.Unmarshal(stderr.Bytes(), &errDoc); jerr != nil || errDoc["code"] != "failed" {
		t.Fatalf("unexpected JSON runtime error payload: %q (%v)", stderr.String(), jerr)
	}
}

func TestJSONOutputNeverEmitsNullArrays(t *testing.T) {
	fc := &fakeCLIClient{history: nil, searchRes: nil}
	out, _, err := runCLIForTest(t, fc, nil, "", "conversations", "read", "C1", "--json")
	if err != nil {
		t.Fatalf("conversations read: %v", err)
	}
	if !strings.Contains(out, `"messages": []`) {
		t.Fatalf("expected non-null empty messages array, got %s", out)
	}

	out, _, err = runCLIForTest(t, fc, nil, "", "search", "messages", "nothing", "--json")
	if err != nil {
		t.Fatalf("search messages: %v", err)
	}
	if !strings.Contains(out, `"matches": []`) {
		t.Fatalf("expected non-null empty matches array, got %s", out)
	}
}

func TestLeadingDashNegationAndJSONFlagErrors(t *testing.T) {
	fc := &fakeCLIClient{searchRes: &slack.SearchMessages{}}
	if _, _, err := runCLIForTest(t, fc, nil, "", "search", "messages", "-staging", "deploy", "--json"); err != nil {
		t.Fatalf("leading-dash negation failed: %v", err)
	}
	if fc.searchQuery != "-staging deploy" {
		t.Fatalf("expected query %q, got %q", "-staging deploy", fc.searchQuery)
	}

	// Unknown flag with --json emits a single clean JSON error object on stderr.
	_, stderr, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--bogus", "--json")
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 for unknown flag, got %d (%v)", cliExitCode(err), err)
	}
	var doc map[string]string
	if jerr := json.Unmarshal([]byte(stderr), &doc); jerr != nil {
		t.Fatalf("stderr must be pure JSON in --json mode, got %q (%v)", stderr, jerr)
	}
	if doc["code"] != "usage" || !strings.Contains(doc["error"], "bogus") {
		t.Fatalf("unexpected JSON error payload: %#v", doc)
	}

	// hasJSONFlag must scope value flags per subcommand and match strconv.ParseBool.
	if hasJSONFlag("messages", []string{"send", "--message", "--json"}) {
		t.Fatal("hasJSONFlag misread --json as flag when used as --message value")
	}
	if hasJSONFlag("messages", []string{"send", "--json=true", "--json=false"}) {
		t.Fatal("hasJSONFlag did not honor trailing --json=false")
	}
	if !hasJSONFlag("messages", []string{"send", "--json=false", "--json"}) {
		t.Fatal("hasJSONFlag did not honor trailing --json")
	}
	if !hasJSONFlag("search", []string{"people", "--json=1"}) {
		t.Fatal("hasJSONFlag did not honor --json=1")
	}
	if hasJSONFlag("search", []string{"people", "--json", "--json=0"}) {
		t.Fatal("hasJSONFlag did not honor trailing --json=0")
	}
	// Cross-subcommand flag negation (-file is not a search messages flag).
	if !hasJSONFlag("search", []string{"messages", "-file", "--json"}) {
		t.Fatal("hasJSONFlag misclassified -file as taking a value in search messages")
	}
	for _, f := range []string{"--workspace", "--file-id", "--output"} {
		if hasJSONFlag("files", []string{"download", f, "--json"}) {
			t.Fatalf("hasJSONFlag misread --json as flag when used as %s value", f)
		}
	}
	// --json=1 error must emit JSON on stderr.
	_, stderr, err = runCLIForTest(t, fc, nil, "", "search", "people", "--json=1")
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 for missing query with --json=1, got %d (%v)", cliExitCode(err), err)
	}
	doc = nil
	if jerr := json.Unmarshal([]byte(stderr), &doc); jerr != nil || doc["code"] != "usage" {
		t.Fatalf("expected JSON usage error for --json=1, got %q (%v)", stderr, jerr)
	}
	// `search messages --json -file --help` must still print help to stderr.
	_, stderr, err = runCLIForTest(t, fc, nil, "", "search", "messages", "--json", "-file", "--help")
	if err != nil {
		t.Fatalf("expected nil error on --help, got %v", err)
	}
	if !strings.Contains(stderr, "Usage of slk search messages") {
		t.Fatalf("expected help output on stderr, got %q", stderr)
	}
	// Bad flag before --help in JSON mode must emit pure JSON on stderr (no plain-text prefix).
	_, stderr, err = runCLIForTest(t, fc, nil, "", "search", "messages", "--json", "--limit", "nope", "--help")
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 for bad --limit with --help, got %d (%v)", cliExitCode(err), err)
	}
	doc = nil
	if jerr := json.Unmarshal([]byte(stderr), &doc); jerr != nil || doc["code"] != "usage" {
		t.Fatalf("expected pure JSON usage error on stderr, got %q (%v)", stderr, jerr)
	}
	// Group-level `-help` prints group help and exits 0.
	_, stderr, err = runCLIForTest(t, fc, nil, "", "messages", "-help")
	if err != nil || !strings.Contains(stderr, "Usage: slk messages") {
		t.Fatalf("expected group help for `messages -help`, got err=%v stderr=%q", err, stderr)
	}
}

func TestUsageExitCodesAndMessageFileLimits(t *testing.T) {
	fc := &fakeCLIClient{}
	usageCases := [][]string{
		{"messages", "bogus"},
		{"conversations", "bogus"},
		{"files", "bogus"},
		{"messages", "edit"},
		{"messages", "delete"},
		{"messages", "react"},
		{"conversations", "list", "extra"},
		{"conversations", "unread", "extra"},
		{"conversations", "read", "C1", "C2"},
		{"conversations", "read", "--channel-id", "C1", "extra"},
		{"conversations", "read", "C1", "--limit", "0"},
		{"conversations", "mark-read", "C1", "C2"},
		{"search", "people"},
		{"search", "messages", "--limit", "-1", "hi"},
		{"messages", "send", "--recipient-id", "C1", "--message", "   \n\t  "},
	}
	for _, tc := range usageCases {
		_, _, err := runCLIForTest(t, fc, nil, "", tc[0], tc[1:]...)
		if cliExitCode(err) != 2 {
			t.Fatalf("%v: expected exit code 2, got %d (%v)", tc, cliExitCode(err), err)
		}
	}

	// Missing --message-file is a runtime I/O error (exit 1), not a usage error (exit 2).
	_, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--message-file", "/nonexistent/slk-missing-msg.txt")
	if cliExitCode(err) != 1 {
		t.Fatalf("expected exit code 1 for missing --message-file, got %d (%v)", cliExitCode(err), err)
	}

	// Oversized --message-file is rejected (exit 2).
	big := filepath.Join(t.TempDir(), "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), maxMessageStdinBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "C1", "--message-file", big)
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit code 2 for oversized --message-file, got %d (%v)", cliExitCode(err), err)
	}
}

func TestEnterpriseGridUserAutoOpensDM(t *testing.T) {
	fc := &fakeCLIClient{}
	if _, _, err := runCLIForTest(t, fc, nil, "", "messages", "send", "--recipient-id", "W012A3CDE", "--message", "hi grid"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.sentChannel != "D0OPENED123" || !slices.Contains(fc.calls, "OpenConversation:W012A3CDE") {
		t.Fatalf("expected W... user to auto-open DM, got channel=%q calls=%v", fc.sentChannel, fc.calls)
	}
}

func TestConversationsUnreadPropagatesContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fc := &fakeCLIClient{
		unreads: []slackclient.UnreadInfo{{ChannelID: "C1", HasUnread: true}},
	}
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return fc, nil, nil
		},
	}
	err := dispatchCLICommand(ctx, env, "conversations", []string{"unread"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestParseFlagsFlexibleStripsSingleSeparator(t *testing.T) {
	fc := &fakeCLIClient{searchRes: &slack.SearchMessages{}}
	// `deploy -- --json` must treat --json as search text, not JSON mode.
	out, _, err := runCLIForTest(t, fc, nil, "", "search", "messages", "deploy", "--", "--json")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.searchQuery != "deploy --json" {
		t.Fatalf("expected query %q, got %q", "deploy --json", fc.searchQuery)
	}
	if strings.Contains(out, "{") {
		t.Fatalf("expected text output (not JSON), got %q", out)
	}

	// `--json deploy -- --limit 5` keeps JSON mode and literal `--limit 5`.
	out, _, err = runCLIForTest(t, fc, nil, "", "search", "messages", "--json", "deploy", "--", "--limit", "5")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.searchQuery != "deploy --limit 5" {
		t.Fatalf("expected query %q, got %q", "deploy --limit 5", fc.searchQuery)
	}
	if !strings.Contains(out, `"matches"`) {
		t.Fatalf("expected JSON output, got %q", out)
	}

	// Trailing `--` after channel ID is accepted.
	fcRead := &fakeCLIClient{history: []slack.Message{{Msg: slack.Msg{Timestamp: "1.0", Text: "hi"}}}}
	if _, _, err := runCLIForTest(t, fcRead, nil, "", "conversations", "read", "C1", "--"); err != nil {
		t.Fatalf("conversations read C1 -- failed: %v", err)
	}

	// A second `--` after the first is preserved as a literal token.
	if _, _, err := runCLIForTest(t, fc, nil, "", "search", "messages", "deploy", "--", "--", "literal"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fc.searchQuery != "deploy -- literal" {
		t.Fatalf("expected query %q, got %q", "deploy -- literal", fc.searchQuery)
	}
}

func TestConversationsUnreadPrivacyTriState(t *testing.T) {
	fc := &fakeCLIClient{
		channels: []slack.Channel{
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C_PUB", IsPrivate: false}, Name: "pub"}},
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C_PRIV", IsPrivate: true}, Name: "priv"}},
		},
		unreads: []slackclient.UnreadInfo{
			{ChannelID: "C_PUB", HasUnread: true},
			{ChannelID: "C_PRIV", HasUnread: true},
			{ChannelID: "C_UNKNOWN", HasUnread: true},
		},
	}
	out, _, err := runCLIForTest(t, fc, nil, "", "conversations", "unread", "--json")
	if err != nil {
		t.Fatalf("unread: %v", err)
	}
	var raw struct {
		UnreadChannels []map[string]any `json:"unread_channels"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.UnreadChannels) != 3 {
		t.Fatalf("expected 3 unread rows, got %+v", raw.UnreadChannels)
	}
	if v, ok := raw.UnreadChannels[0]["is_private"]; !ok || v != false {
		t.Fatalf("C_PUB expected is_private=false, got %#v", raw.UnreadChannels[0])
	}
	if v, ok := raw.UnreadChannels[1]["is_private"]; !ok || v != true {
		t.Fatalf("C_PRIV expected is_private=true, got %#v", raw.UnreadChannels[1])
	}
	if _, ok := raw.UnreadChannels[2]["is_private"]; ok {
		t.Fatalf("C_UNKNOWN must omit is_private when unknown, got %#v", raw.UnreadChannels[2])
	}

	// Failed GetChannels on regular workspace omits is_private instead of reporting false.
	fcFail := &fakeCLIClient{
		getChansErr: errors.New("boom"),
		unreads:     []slackclient.UnreadInfo{{ChannelID: "C_PRIV", HasUnread: true}},
	}
	out, _, err = runCLIForTest(t, fcFail, nil, "", "conversations", "unread", "--json")
	if err != nil {
		t.Fatalf("unread with GetChannels failure: %v", err)
	}
	raw.UnreadChannels = nil
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.UnreadChannels) != 1 {
		t.Fatalf("expected 1 unread row, got %+v", raw.UnreadChannels)
	}
	if _, ok := raw.UnreadChannels[0]["is_private"]; ok {
		t.Fatalf("expected is_private to be omitted when GetChannels fails, got %#v", raw.UnreadChannels[0])
	}
}

func TestSelectCLITokenExitCodes(t *testing.T) {
	tokens := []config.OrderedToken{
		{Slug: "alpha", Token: slackclient.Token{TeamID: "T1", TeamName: "Alpha", Domain: "alpha"}},
		{Slug: "beta", Token: slackclient.Token{TeamID: "T2", TeamName: "Beta", Domain: "beta"}},
	}

	// Missing --workspace with multiple workspaces -> usage (exit 2).
	if _, err := selectCLIToken(tokens, ""); cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 for missing --workspace, got %d (%v)", cliExitCode(err), err)
	}
	// Unknown --workspace -> usage (exit 2).
	if _, err := selectCLIToken(tokens, "gamma"); cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 for unknown --workspace, got %d (%v)", cliExitCode(err), err)
	}
	// No workspaces configured -> runtime (exit 1).
	if _, err := selectCLIToken(nil, ""); cliExitCode(err) != 1 {
		t.Fatalf("expected exit 1 for empty token store, got %d (%v)", cliExitCode(err), err)
	}

	// Verify dispatchCLICommand JSON payload for workspace selection usage error.
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, ws string) (cliClient, userSearcher, error) {
			_, err := selectCLIToken(tokens, ws)
			return nil, nil, err
		},
	}
	err := dispatchCLICommand(context.Background(), env, "workspace", []string{"whoami", "--json"})
	if cliExitCode(err) != 2 {
		t.Fatalf("expected exit 2 via dispatchCLICommand, got %d (%v)", cliExitCode(err), err)
	}
	var doc map[string]string
	if jerr := json.Unmarshal(stderr.Bytes(), &doc); jerr != nil || doc["code"] != "usage" {
		t.Fatalf("expected JSON code=usage on stderr, got %q (%v)", stderr.String(), jerr)
	}

	// Runtime store/connect failure stays exit 1 ("failed").
	stderr.Reset()
	env.open = func(_ context.Context, _ string) (cliClient, userSearcher, error) {
		return nil, nil, errors.New("connecting to Alpha: connection refused")
	}
	err = dispatchCLICommand(context.Background(), env, "workspace", []string{"whoami", "--json"})
	if cliExitCode(err) != 1 {
		t.Fatalf("expected exit 1 for connect error, got %d (%v)", cliExitCode(err), err)
	}
	doc = nil
	if jerr := json.Unmarshal(stderr.Bytes(), &doc); jerr != nil || doc["code"] != "failed" {
		t.Fatalf("expected JSON code=failed on stderr, got %q (%v)", stderr.String(), jerr)
	}
}

func TestEnterpriseGridOrgAndMemberCommands(t *testing.T) {
	// Grid org session: users.conversations rejected -> client.userBoot fallback.
	org := &fakeCLIClient{
		teamID:       "E_GRID",
		teamName:     "Grid Org",
		enterpriseID: "E_GRID",
		userID:       "U_ME",
		getChansErr:  slack.SlackErrorResponse{Err: "enterprise_is_restricted"},
		unreads: []slackclient.UnreadInfo{
			{ChannelID: "C_ORG", HasUnread: true, MentionCount: 1},
		},
		postFormFn: func(_ context.Context, method string, _ url.Values) ([]byte, error) {
			if method != "client.userBoot" {
				return nil, errors.New("unexpected method: " + method)
			}
			return []byte(`{
				"ok": true,
				"channels": [
					{"id": "C_ORG", "name": "org-news", "is_channel": true, "is_private": true}
				],
				"ims": [],
				"is_open": ["C_ORG"]
			}`), nil
		},
	}
	out, _, err := runCLIForTest(t, org, nil, "", "conversations", "list", "--json")
	if err != nil {
		t.Fatalf("grid org list: %v", err)
	}
	if !strings.Contains(out, `"org-news"`) || !strings.Contains(out, `"is_private": true`) {
		t.Fatalf("unexpected grid org list json: %s", out)
	}

	out, _, err = runCLIForTest(t, org, nil, "", "conversations", "unread", "--json")
	if err != nil {
		t.Fatalf("grid org unread: %v", err)
	}
	if !strings.Contains(out, `"org-news"`) || !strings.Contains(out, `"is_private": true`) {
		t.Fatalf("unexpected grid org unread json: %s", out)
	}

	// Grid member session: delegates client.counts to same-user org sibling and
	// filters out sibling-workspace channels.
	member := &fakeCLIClient{
		teamID:       "T_MEM",
		teamName:     "Member Team",
		enterpriseID: "E_GRID",
		userID:       "U_ME",
		getUnreadErr: slack.SlackErrorResponse{Err: "team_is_restricted"},
		channels: []slack.Channel{
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C_MEM", IsPrivate: true}, Name: "team-priv"}},
		},
	}
	orgSibling := &fakeCLIClient{
		teamID:       "E_GRID",
		teamName:     "Grid Org",
		enterpriseID: "E_GRID",
		userID:       "U_ME",
		unreads: []slackclient.UnreadInfo{
			{ChannelID: "C_MEM", HasUnread: true, MentionCount: 2},
			{ChannelID: "C_OTHER_WS", HasUnread: true, MentionCount: 5},
		},
		threads: slackclient.ThreadsAggregate{HasUnreads: true, MentionCount: 1},
	}
	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return member, nil, nil
		},
		openGridOrg: func(_ context.Context, entID, uid string) (cliClient, error) {
			if entID != "E_GRID" || uid != "U_ME" {
				t.Fatalf("unexpected org lookup: ent=%q uid=%q", entID, uid)
			}
			return orgSibling, nil
		},
	}
	if err := dispatchCLICommand(context.Background(), env, "conversations", []string{"unread", "--json"}); err != nil {
		t.Fatalf("grid member unread: %v", err)
	}
	var got struct {
		UnreadChannels []cliUnreadChannel `json:"unread_channels"`
		Threads        cliUnreadThreads   `json:"threads"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.UnreadChannels) != 1 || got.UnreadChannels[0].ID != "C_MEM" || got.UnreadChannels[0].Name != "team-priv" {
		t.Fatalf("expected only member workspace channel C_MEM, got %+v", got.UnreadChannels)
	}
	if got.UnreadChannels[0].IsPrivate == nil || !*got.UnreadChannels[0].IsPrivate {
		t.Fatalf("expected is_private=true for C_MEM, got %+v", got.UnreadChannels[0])
	}
	if !got.Threads.HasUnreads || got.Threads.MentionCount != 1 {
		t.Fatalf("expected org threads rollup, got %+v", got.Threads)
	}

	// Grid member session with org sibling but failing member GetChannels must error.
	member.getChansErr = errors.New("network error")
	stdout.Reset()
	if err := dispatchCLICommand(context.Background(), env, "conversations", []string{"unread"}); err == nil {
		t.Fatal("expected error when member GetChannels fails while filtering org counts")
	}

	// Grid member session without org sibling returns actionable error.
	env.openGridOrg = func(_ context.Context, _, _ string) (cliClient, error) { return nil, nil }
	err = dispatchCLICommand(context.Background(), env, "conversations", []string{"unread"})
	if err == nil || !strings.Contains(err.Error(), "slk --add-workspace") {
		t.Fatalf("expected actionable Grid org error, got %v", err)
	}
}

func TestEnterpriseGridMemberUnreadRecoversMissingDMs(t *testing.T) {
	member := &fakeCLIClient{
		teamID:       "T_MEM",
		teamName:     "Member Team",
		enterpriseID: "E_GRID",
		userID:       "U_ME",
		channels: []slack.Channel{
			{GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "C_MEM", IsPrivate: true}, Name: "team-priv"}},
		},
		convInfo: map[string]*slack.Channel{
			"D_INFO": {GroupConversation: slack.GroupConversation{Conversation: slack.Conversation{ID: "D_INFO", IsIM: true, User: "U_INFO"}}},
		},
	}
	orgSibling := &fakeCLIClient{
		teamID:       "E_GRID",
		teamName:     "Grid Org",
		enterpriseID: "E_GRID",
		userID:       "U_ME",
		unreads: []slackclient.UnreadInfo{
			{ChannelID: "C_MEM", HasUnread: true, MentionCount: 1},
			{ChannelID: "D_DEACT", HasUnread: true, MentionCount: 0},
			{ChannelID: "D_INFO", HasUnread: true, MentionCount: 2},
			{ChannelID: "C_SHARED_MEM", HasUnread: true, MentionCount: 1},
			{ChannelID: "C_SHARED_AB", HasUnread: true, MentionCount: 2},
			{ChannelID: "C_SHARED_UNKNOWN", HasUnread: true, MentionCount: 1},
			{ChannelID: "D_OTHER_WS", HasUnread: true, MentionCount: 3},
			{ChannelID: "C_OTHER_WS", HasUnread: true, MentionCount: 4},
		},
		postFormFn: func(_ context.Context, method string, _ url.Values) ([]byte, error) {
			if method != "client.userBoot" {
				return nil, errors.New("unexpected method: " + method)
			}
			return []byte(`{
				"ok": true,
				"channels": [
					{"id": "C_OTHER_WS", "name": "other-ws", "context_team_id": "T_OTHER", "is_channel": true},
					{"id": "C_SHARED_MEM", "name": "shared-mem", "context_team_id": "T_A", "is_org_shared": true, "shared_team_ids": ["T_A", "T_MEM"], "is_channel": true},
					{"id": "C_SHARED_AB", "name": "shared-ab", "context_team_id": "T_A", "is_org_shared": true, "shared_team_ids": ["T_A", "T_B"], "is_channel": true},
					{"id": "C_SHARED_UNKNOWN", "name": "shared-unknown", "context_team_id": "E_GRID", "is_org_shared": true, "is_channel": true}
				],
				"ims": [
					{"id": "D_DEACT", "user": "U_DEACT", "is_im": true, "is_open": true, "context_team_id": "T_MEM"},
					{"id": "D_OTHER_WS", "user": "U_OTHER", "is_im": true, "is_open": true, "context_team_id": "T_OTHER"}
				],
				"is_open": ["D_DEACT", "D_OTHER_WS"]
			}`), nil
		},
	}

	var stdout, stderr bytes.Buffer
	env := cliEnv{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &stderr,
		open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
			return member, nil, nil
		},
		openGridOrg: func(_ context.Context, _, _ string) (cliClient, error) {
			return orgSibling, nil
		},
	}
	if err := dispatchCLICommand(context.Background(), env, "conversations", []string{"unread", "--json"}); err != nil {
		t.Fatalf("grid member unread: %v", err)
	}
	var got struct {
		UnreadChannels []cliUnreadChannel `json:"unread_channels"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.UnreadChannels) != 4 {
		t.Fatalf("expected [C_MEM, D_DEACT, D_INFO, C_SHARED_MEM], got %+v", got.UnreadChannels)
	}
	if got.UnreadChannels[0].ID != "C_MEM" {
		t.Fatalf("unexpected row 0: %+v", got.UnreadChannels[0])
	}
	if got.UnreadChannels[1].ID != "D_DEACT" || got.UnreadChannels[1].User != "U_DEACT" {
		t.Fatalf("expected recovered deactivated DM D_DEACT/U_DEACT, got %+v", got.UnreadChannels[1])
	}
	if got.UnreadChannels[2].ID != "D_INFO" || got.UnreadChannels[2].User != "U_INFO" {
		t.Fatalf("expected recovered conversations.info DM D_INFO/U_INFO, got %+v", got.UnreadChannels[2])
	}
	if got.UnreadChannels[3].ID != "C_SHARED_MEM" || got.UnreadChannels[3].Name != "shared-mem" {
		t.Fatalf("expected org-shared channel C_SHARED_MEM, got %+v", got.UnreadChannels[3])
	}
	// Sibling channels omitted by userBoot must not trigger conversations.info probes.
	if slices.Contains(member.convInfoCalls, "C_OTHER_WS") || slices.Contains(member.convInfoCalls, "C_SHARED_AB") {
		t.Fatalf("unexpected conversations.info probes for sibling channels: %v", member.convInfoCalls)
	}

	// Context cancellation during recovery propagates context.Canceled.
	ctx, cancel := context.WithCancel(context.Background())
	orgSibling.postFormFn = func(_ context.Context, _ string, _ url.Values) ([]byte, error) {
		cancel()
		return nil, context.Canceled
	}
	if err := dispatchCLICommand(ctx, env, "conversations", []string{"unread"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestSelectGridOrgCandidatesExcludesMemberWorkspaces(t *testing.T) {
	ordered := []config.OrderedToken{
		{Slug: "mem1", Token: slackclient.Token{TeamID: "T_MEM1", Domain: "mem1.enterprise"}},
		{Slug: "mem2", Token: slackclient.Token{TeamID: "T_OTHER", Domain: "other.enterprise"}},
		{Slug: "org", Token: slackclient.Token{TeamID: "E_GRID", Domain: "grid.enterprise"}},
		{Slug: "legacy", Token: slackclient.Token{TeamID: "", Domain: "legacy.enterprise"}},
		{Slug: "regular", Token: slackclient.Token{TeamID: "T_REG", Domain: "acme"}},
	}
	got := selectGridOrgCandidates(ordered, "E_GRID")
	if len(got) != 2 || got[0].TeamID != "E_GRID" || got[1].Domain != "legacy.enterprise" {
		t.Fatalf("expected [E_GRID, legacy.enterprise] only, got %+v", got)
	}
}

func TestCLISubcommandsDoNotTruncateDebugLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "slk-debug.log")
	const sentinel = "running TUI debug session\n"
	if err := os.WriteFile(logPath, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	origLogOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(origLogOut) })
	t.Setenv("SLK_DEBUG", "1")

	for _, cmd := range []string{"messages", "conversations", "search", "workspace", "files"} {
		if !isCLISubcommand(cmd) {
			t.Fatalf("isCLISubcommand(%q) = false, want true", cmd)
		}
	}
	if isCLISubcommand("--open") || isCLISubcommand("export") {
		t.Fatal("unexpected true from isCLISubcommand")
	}
	if err := runCLISubcommand("workspace", []string{"--help"}); err != nil {
		t.Fatalf("runCLISubcommand workspace --help: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != sentinel {
		t.Fatalf("slk-debug.log was modified: got %q, want %q", string(data), sentinel)
	}
}

func TestRunCLISubcommandWithGraceCancelsBlockedWork(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		finished := make(chan struct{})

		var stdout, stderr bytes.Buffer
		env := cliEnv{
			stdin:  strings.NewReader(""),
			stdout: &stdout,
			stderr: &stderr,
			open: func(_ context.Context, _ string) (cliClient, userSearcher, error) {
				defer close(finished)
				<-release
				// Returning a client after grace timeout triggers a late stdout write
				// in workspace whoami, exercising stdout gating under -race.
				return &fakeCLIClient{teamID: "T1", teamName: "Acme", userID: "U1", userName: "pauli"}, nil, nil
			},
		}
		args := []string{"whoami"}
		if jsonMode {
			args = append(args, "--json")
		}
		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		err := runCLISubcommandWithGrace(ctx, env, "workspace", args, 25*time.Millisecond)
		if time.Since(start) > time.Second {
			t.Fatalf("grace cancel took too long: %v", time.Since(start))
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("jsonMode=%v: expected context.Canceled, got %v", jsonMode, err)
		}
		// Unblock worker so its late stdout write runs while we read stdout/stderr.
		close(release)
		<-finished
		if stdout.Len() != 0 {
			t.Fatalf("jsonMode=%v: expected gated stdout to stay empty after timeout, got %q", jsonMode, stdout.String())
		}
		if jsonMode {
			var doc map[string]string
			if jerr := json.Unmarshal(stderr.Bytes(), &doc); jerr != nil || doc["code"] != "failed" {
				t.Fatalf("expected JSON error on stderr, got %q (%v)", stderr.String(), jerr)
			}
		}
	}
}
