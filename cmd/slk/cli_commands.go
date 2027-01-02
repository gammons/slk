// This file implements scriptable, non-TUI CLI subcommands for slk
// (`messages`, `conversations`, `search`) inspired by slackcli. They
// reuse slk's stored workspace credentials, remint flow, Slack client,
// and edge people search, and never launch the TUI or WebSocket.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gammons/slk/internal/bootstrap"
	"github.com/gammons/slk/internal/config"
	slackclient "github.com/gammons/slk/internal/slack"
	"github.com/gammons/slk/internal/slack/boot"
	"github.com/gammons/slk/internal/slack/edge"
	"github.com/gammons/slk/internal/slackdesktop"
	"github.com/gammons/slk/internal/slackhttp"
	"github.com/gammons/slk/internal/username"
	"github.com/slack-go/slack"
)

// maxMessageStdinBytes caps `--message-file -` reads (matching slackcli).
const maxMessageStdinBytes = 1 << 20 // 1 MiB

// maxUploadFileBytes caps each --file upload before narrowing int64 to int.
const maxUploadFileBytes = 1 << 30 // 1 GiB

// cliCancelGrace bounds how long the CLI waits for a blocked request to
// unwind after the first interrupt/SIGTERM before exiting.
const cliCancelGrace = 250 * time.Millisecond

// isCLISubcommand reports whether arg names a scriptable non-TUI subcommand
// that runs before debuglog.Init so it never truncates a running TUI's log.
func isCLISubcommand(arg string) bool {
	switch arg {
	case "messages", "conversations", "search", "workspace", "files":
		return true
	default:
		return false
	}
}

// errCLIUsage marks a flag parsing failure already printed by flag.FlagSet.
var errCLIUsage = errors.New("invalid command arguments")

// cliClient is the Slack API surface used by the CLI subcommands.
// An interface keeps every command testable without live Slack traffic.
type cliClient interface {
	TeamID() string
	TeamName() string
	EnterpriseID() string
	IsGridMember() bool
	UserID() string
	UserName() string
	PostForm(ctx context.Context, method string, form url.Values) ([]byte, error)
	SendMessage(ctx context.Context, channelID, text string) (string, string, error)
	SendReply(ctx context.Context, channelID, threadTS, text string, broadcast bool) (string, string, error)
	EditMessage(ctx context.Context, channelID, ts, text string) (string, error)
	RemoveMessage(ctx context.Context, channelID, ts string) error
	AddReaction(ctx context.Context, channelID, ts, emoji string) error
	RemoveReaction(ctx context.Context, channelID, ts, emoji string) error
	OpenConversation(ctx context.Context, userIDs []string) (string, bool, error)
	UploadFiles(ctx context.Context, channelID, threadTS, caption string, files []slackclient.FileUpload, progress func(done, total int)) error
	GetPermalink(ctx context.Context, channelID, ts, threadTS string) (string, error)
	GetChannels(ctx context.Context) ([]slack.Channel, error)
	GetConversationInfo(ctx context.Context, channelID string) (*slack.Channel, error)
	GetFileInfo(ctx context.Context, fileID string) (*slack.File, error)
	FileAuth() slackhttp.TeamAuth
	GetHistory(ctx context.Context, channelID string, limit int, oldest string) ([]slack.Message, error)
	GetReplies(ctx context.Context, channelID, threadTS string) ([]slack.Message, error)
	GetUnreadCounts() ([]slackclient.UnreadInfo, slackclient.ThreadsAggregate, int, error)
	MarkChannel(ctx context.Context, channelID, ts string) error
	MarkThread(ctx context.Context, channelID, threadTS, ts string) error
	SearchMessages(ctx context.Context, query string, count int) (*slack.SearchMessages, error)
}

// cliEnv wires I/O, environment lookups, and client construction for unit tests.
type cliEnv struct {
	stdin          io.Reader
	stdout         io.Writer
	stderr         io.Writer
	jsonMode       bool
	getenv         func(string) string
	listWorkspaces func() ([]config.OrderedToken, error)
	open           func(ctx context.Context, workspace string) (cliClient, userSearcher, error)
	openGridOrg    func(ctx context.Context, enterpriseID, userID string) (cliClient, error)
	newDownloader  func(resolver *slackhttp.AuthResolver, dir string) fileDownloader
}

func defaultCLIEnv() cliEnv {
	return cliEnv{
		stdin:          os.Stdin,
		stdout:         os.Stdout,
		stderr:         os.Stderr,
		getenv:         os.Getenv,
		listWorkspaces: listOrderedWorkspaces,
		open:           openCLIClient,
		openGridOrg:    openCLIGridOrgClient,
		newDownloader:  newCLIFileDownloader,
	}
}

func listOrderedWorkspaces() ([]config.OrderedToken, error) {
	store := slackclient.NewTokenStore(filepath.Join(xdgData(), "tokens"))
	tokens, err := store.List()
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	cfg, _ := config.Load(filepath.Join(xdgConfig(), "config.toml"))
	return config.OrderTokens(tokens, cfg), nil
}

func (e cliEnv) resolveWorkspace(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if e.getenv != nil {
		return strings.TrimSpace(e.getenv("SLK_WORKSPACE"))
	}
	return ""
}

// selectCLIToken wraps selectExportToken so missing or unknown --workspace
// arguments exit 2 ("usage"), while "no workspaces configured" remains exit 1.
func selectCLIToken(tokens []config.OrderedToken, workspace string) (slackclient.Token, error) {
	tok, err := selectExportToken(tokens, workspace)
	if err != nil {
		if len(tokens) > 0 {
			return slackclient.Token{}, usageErr(err)
		}
		return slackclient.Token{}, err
	}
	return tok, nil
}

// ctxRoundTripper propagates the CLI signal context onto outbound requests so
// Slack client methods that use http.NewRequest (without context) still abort
// promptly on Ctrl-C or SIGTERM.
type ctxRoundTripper struct {
	base http.RoundTripper
	ctx  context.Context
}

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	stop   func() bool
	cancel context.CancelFunc
}

func (r *cancelOnCloseReadCloser) Close() error {
	err := r.ReadCloser.Close()
	r.stop()
	r.cancel()
	return err
}

func (rt ctxRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt.ctx == nil {
		return rt.base.RoundTrip(req)
	}
	if err := rt.ctx.Err(); err != nil {
		return nil, err
	}
	if req.Context().Done() == nil {
		return rt.base.RoundTrip(req.Clone(rt.ctx))
	}
	reqCtx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(rt.ctx, cancel)
	resp, err := rt.base.RoundTrip(req.Clone(reqCtx))
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	if resp != nil && resp.Body != nil {
		resp.Body = &cancelOnCloseReadCloser{
			ReadCloser: resp.Body,
			stop:       stop,
			cancel:     cancel,
		}
		return resp, nil
	}
	stop()
	cancel()
	return resp, nil
}

// attachCLIClientContext wraps the inner transport of client's HTTPClient so
// *slackhttp.BrowserTransport remains the outer transport (preserving Chrome
// headers, telemetry envelope, and edge.New's transport contract).
func attachCLIClientContext(client *slackclient.Client, ctx context.Context) {
	if client == nil || ctx == nil {
		return
	}
	hc := client.HTTPClient()
	if hc == nil {
		return
	}
	if bt, ok := hc.Transport.(*slackhttp.BrowserTransport); ok {
		base := bt.Inner
		if base == nil {
			base = http.DefaultTransport
		}
		bt.Inner = ctxRoundTripper{base: base, ctx: ctx}
		return
	}
	base := hc.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	hc.Transport = ctxRoundTripper{base: base, ctx: ctx}
}

func openCLIClient(ctx context.Context, workspace string) (cliClient, userSearcher, error) {
	store := slackclient.NewTokenStore(filepath.Join(xdgData(), "tokens"))
	tokens, err := store.List()
	if err != nil {
		return nil, nil, fmt.Errorf("list tokens: %w", err)
	}
	cfg, _ := config.Load(filepath.Join(xdgConfig(), "config.toml"))
	tok, err := selectCLIToken(config.OrderTokens(tokens, cfg), workspace)
	if err != nil {
		return nil, nil, err
	}
	tok = remintTokens(ctx, []slackclient.Token{tok}, slackdesktop.Cookie, slackdesktop.Tokens, slackclient.MintToken, store.Save)[0]
	client := slackclient.NewClient(tok.AccessToken, tok.Cookie)
	attachCLIClientContext(client, ctx)
	if err := client.Connect(ctx); err != nil {
		return nil, nil, fmt.Errorf("connecting to %s: %w", tok.TeamName, err)
	}
	edgeClient := edge.New(tok.AccessToken, client.TeamID(), client.HTTPClient())
	return client, edgeClient, nil
}

// selectGridOrgCandidates picks tokens that could be the org-level session for
// enterpriseID without probing member workspaces (whose TeamID is T... even
// when their Domain ends in .enterprise).
func selectGridOrgCandidates(ordered []config.OrderedToken, enterpriseID string) []slackclient.Token {
	var candidates []slackclient.Token
	seen := make(map[string]bool)
	for _, ot := range ordered {
		if strings.EqualFold(ot.Token.TeamID, enterpriseID) && !seen[ot.Token.TeamID] {
			candidates = append(candidates, ot.Token)
			seen[ot.Token.TeamID] = true
		}
	}
	for _, ot := range ordered {
		if ot.Token.TeamID == "" && strings.HasSuffix(strings.ToLower(ot.Token.Domain), ".enterprise") {
			candidates = append(candidates, ot.Token)
		}
	}
	return candidates
}

// openCLIGridOrgClient finds and connects the same-user Enterprise Grid org
// session matching enterpriseID and userID without probing unrelated teams.
func openCLIGridOrgClient(ctx context.Context, enterpriseID, userID string) (cliClient, error) {
	if enterpriseID == "" || userID == "" {
		return nil, nil
	}
	store := slackclient.NewTokenStore(filepath.Join(xdgData(), "tokens"))
	tokens, err := store.List()
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	cfg, _ := config.Load(filepath.Join(xdgConfig(), "config.toml"))
	candidates := selectGridOrgCandidates(config.OrderTokens(tokens, cfg), enterpriseID)
	if len(candidates) == 0 {
		return nil, nil
	}
	candidates = remintTokens(ctx, candidates, slackdesktop.Cookie, slackdesktop.Tokens, slackclient.MintToken, store.Save)
	for _, tok := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := slackclient.NewClient(tok.AccessToken, tok.Cookie)
		attachCLIClientContext(c, ctx)
		if err := c.Connect(ctx); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if !c.IsGridMember() && c.EnterpriseID() == enterpriseID && c.UserID() == userID {
			return c, nil
		}
	}
	return nil, nil
}

// isGridRestrictionErr reports whether err looks like Slack rejecting a
// method due to Enterprise Grid org/member token restrictions.
func isGridRestrictionErr(err error) bool {
	if err == nil {
		return false
	}
	var se slack.SlackErrorResponse
	if errors.As(err, &se) {
		switch se.Err {
		case "enterprise_is_restricted", "team_is_restricted", "not_allowed_token_type", "missing_scope":
			return true
		}
	}
	msg := err.Error()
	return strings.Contains(msg, "enterprise_is_restricted") ||
		strings.Contains(msg, "team_is_restricted") ||
		strings.Contains(msg, "not_allowed_token_type") ||
		strings.Contains(msg, "missing_scope")
}

// listCLIConversations fetches conversations via users.conversations, falling
// back to client.userBoot on Enterprise Grid org sessions (or restricted
// responses) where users.conversations is rejected.
func listCLIConversations(ctx context.Context, client cliClient) ([]slack.Channel, error) {
	channels, err := client.GetChannels(ctx)
	if err == nil || ctx.Err() != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return channels, nil
	}
	if client.IsGridMember() || (client.EnterpriseID() == "" && !isGridRestrictionErr(err)) {
		return nil, err
	}
	bootRes, bootErr := boot.UserBoot(ctx, client.PostForm)
	if bootErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (client.userBoot fallback also failed: %v)", err, bootErr)
	}
	return bootConversations(&bootstrap.Result{
		Channels: bootRes.Channels,
		IMs:      bootRes.IMs,
		IsOpen:   bootRes.IsOpen,
	}), nil
}

// maxGridUnreadInfoProbes caps direct conversations.info probes per
// conversations unread run so Enterprise Grid sessions never issue unbounded
// N+1 fan-out requests.
const maxGridUnreadInfoProbes = 20

// recoverGridMemberUnreads checks unread conversation IDs missing from a Grid
// member's users.conversations result (which can omit open DMs such as those
// with deactivated peers) before the org-counts filter drops them.
func recoverGridMemberUnreads(ctx context.Context, member, org cliClient, chByID map[string]slack.Channel, missingIDs []string) error {
	if len(missingIDs) == 0 {
		return nil
	}
	var ambiguous []string
	// Pass 1: single batch org client.userBoot lookup.
	if org != nil {
		bootRes, bootErr := boot.UserBoot(ctx, org.PostForm)
		if bootErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Without userBoot metadata to exclude sibling workspaces, only
			// probe DM/MPIM IDs rather than fanning out across all Grid channels.
			for _, id := range missingIDs {
				if strings.HasPrefix(id, "D") || strings.HasPrefix(id, "G") {
					ambiguous = append(ambiguous, id)
				}
			}
		} else {
			bootIMs := make(map[string]boot.IM, len(bootRes.IMs))
			for _, im := range bootRes.IMs {
				bootIMs[im.ID] = im
			}
			bootChans := make(map[string]boot.Channel, len(bootRes.Channels))
			for _, ch := range bootRes.Channels {
				bootChans[ch.ID] = ch
			}
			for _, id := range missingIDs {
				if im, ok := bootIMs[id]; ok {
					if im.IsArchived {
						continue
					}
					if im.ContextTeamID == "" || im.ContextTeamID == member.TeamID() || im.ContextTeamID == member.EnterpriseID() || im.IsOrgShared {
						chByID[id] = bootIMConversation(im)
					}
				} else if ch, ok := bootChans[id]; ok {
					if ch.IsArchived {
						continue
					}
					if ch.ContextTeamID == member.TeamID() || slices.Contains(ch.SharedTeamIDs, member.TeamID()) {
						chByID[id] = bootChannelConversation(ch)
					} else if ch.IsOrgShared && len(ch.SharedTeamIDs) == 0 {
						ambiguous = append(ambiguous, id)
					}
				} else if strings.HasPrefix(id, "D") || strings.HasPrefix(id, "G") {
					// Only probe unresolved DM/MPIM IDs omitted by userBoot;
					// avoid probing sibling-workspace C... channels.
					ambiguous = append(ambiguous, id)
				}
			}
		}
	} else {
		for _, id := range missingIDs {
			if strings.HasPrefix(id, "D") || strings.HasPrefix(id, "G") {
				ambiguous = append(ambiguous, id)
			}
		}
	}
	// Pass 2: bounded direct member verification via conversations.info.
	probes := 0
	for _, id := range ambiguous {
		if _, ok := chByID[id]; ok {
			continue
		}
		if probes >= maxGridUnreadInfoProbes {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		probes++
		ch, err := member.GetConversationInfo(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if ch != nil && !ch.IsArchived && (ch.IsIM || ch.IsMpIM || ch.IsMember) {
			chByID[id] = *ch
		}
	}
	return nil
}

// gatedWriter guards stdout/stderr so a grace-period timeout never interleaves
// a second error payload with a late-finishing worker goroutine, and never
// blocks shutdown when a pipe reader stops consuming output.
type gatedWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed atomic.Bool
}

func (g *gatedWriter) Write(p []byte) (int, error) {
	if g.closed.Load() {
		return len(p), nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed.Load() {
		return len(p), nil
	}
	return g.w.Write(p)
}

func (g *gatedWriter) closeAndWrite(fn func(io.Writer)) {
	if !g.closed.CompareAndSwap(false, true) {
		return
	}
	if !g.mu.TryLock() {
		// An in-flight Write may be blocked on a full pipe; never stall shutdown.
		return
	}
	defer g.mu.Unlock()
	if fn != nil {
		fn(g.w)
	}
}

// stringSliceFlag collects repeated --file flags.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func runCLISubcommand(group string, args []string) error {
	// Silence stdlib log so remintTokens warnings never bleed to stderr when
	// debuglog.Init() is skipped for non-TUI CLI invocations.
	log.SetOutput(io.Discard)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	return runCLISubcommandWithGrace(ctx, defaultCLIEnv(), group, args, cliCancelGrace)
}

func runCLISubcommandWithGrace(ctx context.Context, env cliEnv, group string, args []string, grace time.Duration) error {
	outGW := &gatedWriter{w: env.stdout}
	errGW := &gatedWriter{w: env.stderr}
	env.stdout = outGW
	env.stderr = errGW
	done := make(chan error, 1)
	go func() {
		done <- dispatchCLICommand(ctx, env, group, args)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case err := <-done:
			return err
		case <-timer.C:
			outGW.closeAndWrite(nil)
			err := ctx.Err()
			if hasJSONFlag(group, args) {
				errGW.closeAndWrite(func(w io.Writer) {
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error": err.Error(),
						"code":  "failed",
					})
				})
				return jsonReportedError{err: err}
			}
			errGW.closeAndWrite(nil)
			return err
		}
	}
}

// cliUsageError marks argument/flag validation errors (exit code 2).
type cliUsageError struct{ err error }

func (e cliUsageError) Error() string { return e.err.Error() }
func (e cliUsageError) Unwrap() error { return e.err }

func usageErr(err error) error {
	if err == nil {
		return nil
	}
	return cliUsageError{err: err}
}

// cliExitCode maps CLI errors to stable process exit codes:
// 0 = ok, 1 = runtime/Slack failure, 2 = usage/argument error.
func cliExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ue cliUsageError
	if errors.Is(err, errCLIUsage) || errors.As(err, &ue) {
		return 2
	}
	return 1
}

// jsonReportedError wraps an error whose JSON payload was already written
// to stderr, preserving its underlying type for exit-code classification.
type jsonReportedError struct{ err error }

func (e jsonReportedError) Error() string { return e.err.Error() }
func (e jsonReportedError) Unwrap() error { return e.err }

// errJSONReported is matched via errors.Is when JSON error output was emitted.
var errJSONReported = errors.New("json error already written")

func (e jsonReportedError) Is(target error) bool {
	return target == errJSONReported
}

func dispatchCLICommand(ctx context.Context, env cliEnv, group string, args []string) error {
	jsonMode := hasJSONFlag(group, args)
	env.jsonMode = jsonMode
	err := dispatchCLICommandRaw(ctx, env, group, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil && jsonMode {
		code := "failed"
		if cliExitCode(err) == 2 {
			code = "usage"
		}
		_ = json.NewEncoder(env.stderr).Encode(map[string]string{
			"error": err.Error(),
			"code":  code,
		})
		return jsonReportedError{err: err}
	}
	return err
}

// cliSubcommandValueFlags lists value-taking flags per "<group> <subcommand>"
// so hasJSONFlag never treats another subcommand's flag (e.g. a search
// negation like `-file` in `slk search messages -file --json`) as taking a value.
var cliSubcommandValueFlags = map[string]map[string]bool{
	"messages send":           {"workspace": true, "recipient-id": true, "message": true, "message-file": true, "thread-ts": true, "file": true},
	"messages edit":           {"workspace": true, "channel-id": true, "timestamp": true, "message": true, "message-file": true},
	"messages delete":         {"workspace": true, "channel-id": true, "timestamp": true},
	"messages react":          {"workspace": true, "channel-id": true, "timestamp": true, "emoji": true},
	"messages unreact":        {"workspace": true, "channel-id": true, "timestamp": true, "emoji": true},
	"conversations list":      {"workspace": true},
	"conversations unread":    {"workspace": true},
	"conversations read":      {"workspace": true, "channel-id": true, "thread-ts": true, "limit": true},
	"conversations mark-read": {"workspace": true, "channel-id": true, "ts": true, "thread-ts": true},
	"search people":           {"workspace": true},
	"search messages":         {"workspace": true, "limit": true},
	"workspace list":          {},
	"workspace whoami":        {"workspace": true},
	"files download":          {"workspace": true, "file-id": true, "output": true},
}

// trimFlagDashes strips one or two leading dashes from a flag token, rejecting
// bare "-", "--", or tokens with three or more leading dashes.
func trimFlagDashes(a string) (string, bool) {
	if strings.HasPrefix(a, "--") {
		name := a[2:]
		return name, name != "" && !strings.HasPrefix(name, "-")
	}
	if strings.HasPrefix(a, "-") && a != "-" {
		return a[1:], true
	}
	return "", false
}

func hasJSONFlag(group string, args []string) bool {
	var valFlags map[string]bool
	if len(args) > 0 {
		valFlags = cliSubcommandValueFlags[group+" "+args[0]]
	}
	jsonMode := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		raw, ok := trimFlagDashes(a)
		if !ok {
			continue
		}
		name, val, hasEq := strings.Cut(raw, "=")
		if name == "json" {
			if !hasEq {
				jsonMode = true
			} else if b, err := strconv.ParseBool(val); err == nil {
				jsonMode = b
			}
			continue
		}
		if !hasEq && valFlags[name] && i+1 < len(args) {
			i++
		}
	}
	return jsonMode
}

func dispatchCLICommandRaw(ctx context.Context, env cliEnv, group string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "-help" || args[0] == "--help" || args[0] == "help" {
		printGroupHelp(env.stderr, group)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch group {
	case "messages":
		switch sub {
		case "send":
			return cmdMessagesSend(ctx, env, rest)
		case "edit":
			return cmdMessagesEdit(ctx, env, rest)
		case "delete":
			return cmdMessagesDelete(ctx, env, rest)
		case "react":
			return cmdMessagesReact(ctx, env, rest, true)
		case "unreact":
			return cmdMessagesReact(ctx, env, rest, false)
		default:
			return usageErr(fmt.Errorf("unknown messages subcommand %q (try: send, edit, delete, react, unreact)", sub))
		}
	case "conversations":
		switch sub {
		case "list":
			return cmdConversationsList(ctx, env, rest)
		case "unread":
			return cmdConversationsUnread(ctx, env, rest)
		case "read":
			return cmdConversationsRead(ctx, env, rest)
		case "mark-read":
			return cmdConversationsMarkRead(ctx, env, rest)
		default:
			return usageErr(fmt.Errorf("unknown conversations subcommand %q (try: list, unread, read, mark-read)", sub))
		}
	case "search":
		switch sub {
		case "people":
			return cmdSearchPeople(ctx, env, rest)
		case "messages":
			return cmdSearchMessages(ctx, env, rest)
		default:
			return usageErr(fmt.Errorf("unknown search subcommand %q (try: people, messages)", sub))
		}
	case "workspace":
		switch sub {
		case "list":
			return cmdWorkspaceList(env, rest)
		case "whoami":
			return cmdWorkspaceWhoami(ctx, env, rest)
		default:
			return usageErr(fmt.Errorf("unknown workspace subcommand %q (try: list, whoami)", sub))
		}
	case "files":
		switch sub {
		case "download":
			return cmdFilesDownload(ctx, env, rest)
		default:
			return usageErr(fmt.Errorf("unknown files subcommand %q (try: download)", sub))
		}
	default:
		return usageErr(fmt.Errorf("unknown command %q", group))
	}
}

func printGroupHelp(w io.Writer, group string) {
	switch group {
	case "messages":
		fmt.Fprintln(w, `Usage: slk messages <subcommand> [flags]

Subcommands:
  send      Send a message, thread reply, or file upload
  edit      Edit an existing message
  delete    Delete an existing message
  react     Add an emoji reaction
  unreact   Remove an emoji reaction`)
	case "conversations":
		fmt.Fprintln(w, `Usage: slk conversations <subcommand> [flags]

Subcommands:
  list       List joined channels and DMs
  unread     Show unread conversations and thread rollup
  read       Read recent messages or thread replies
  mark-read  Mark a conversation or thread as read`)
	case "search":
		fmt.Fprintln(w, `Usage: slk search <subcommand> [flags]

Subcommands:
  people     Search workspace and Slack Connect users
  messages   Search messages across conversations`)
	case "workspace":
		fmt.Fprintln(w, `Usage: slk workspace <subcommand> [flags]

Subcommands:
  list      List configured workspaces (no network)
  whoami    Verify auth and print active workspace and user`)
	case "files":
		fmt.Fprintln(w, `Usage: slk files <subcommand> [flags]

Subcommands:
  download  Save a file shared in Slack, by file ID`)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func readMessageText(msg, msgFile string, stdin io.Reader, required bool) (string, error) {
	if msg != "" && msgFile != "" {
		return "", usageErr(errors.New("pass either --message or --message-file, not both"))
	}
	if msgFile != "" {
		if msgFile == "-" {
			if stdin == nil {
				return "", errors.New("stdin unavailable")
			}
			limited := io.LimitReader(stdin, maxMessageStdinBytes+1)
			data, err := io.ReadAll(limited)
			if err != nil {
				return "", fmt.Errorf("reading stdin: %w", err)
			}
			if len(data) > maxMessageStdinBytes {
				return "", usageErr(fmt.Errorf("stdin message exceeds %d bytes", maxMessageStdinBytes))
			}
			msg = string(data)
		} else {
			f, err := os.Open(msgFile)
			if err != nil {
				return "", fmt.Errorf("reading --message-file %q: %w", msgFile, err)
			}
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxMessageStdinBytes+1))
			if err != nil {
				return "", fmt.Errorf("reading --message-file %q: %w", msgFile, err)
			}
			if len(data) > maxMessageStdinBytes {
				return "", usageErr(fmt.Errorf("--message-file %q exceeds %d bytes", msgFile, maxMessageStdinBytes))
			}
			msg = string(data)
		}
	}
	if required && strings.TrimSpace(msg) == "" {
		return "", usageErr(errors.New("message text is required (--message or --message-file)"))
	}
	return msg, nil
}

func normalizeEmoji(e string) string {
	return strings.Trim(strings.TrimSpace(e), ":")
}

func validateUploadFileInfo(p string, info os.FileInfo) error {
	if info.IsDir() {
		return fmt.Errorf("--file %q is a directory", p)
	}
	if info.Size() == 0 {
		return fmt.Errorf("--file %q is empty", p)
	}
	if info.Size() > maxUploadFileBytes {
		return fmt.Errorf("--file %q exceeds %d bytes", p, maxUploadFileBytes)
	}
	return nil
}

func statFilesForUpload(paths []string) error {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("stat --file %q: %w", p, err)
		}
		if err := validateUploadFileInfo(p, info); err != nil {
			return err
		}
	}
	return nil
}

func openFilesForUpload(paths []string) ([]slackclient.FileUpload, func(), error) {
	if len(paths) == 0 {
		return nil, func() {}, nil
	}
	files := make([]*os.File, 0, len(paths))
	uploads := make([]slackclient.FileUpload, 0, len(paths))
	cleanup := func() {
		for _, f := range files {
			_ = f.Close()
		}
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("opening --file %q: %w", p, err)
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			cleanup()
			return nil, nil, fmt.Errorf("stat --file %q: %w", p, err)
		}
		if err := validateUploadFileInfo(p, info); err != nil {
			_ = f.Close()
			cleanup()
			return nil, nil, err
		}
		files = append(files, f)
		uploads = append(uploads, slackclient.FileUpload{
			Filename: filepath.Base(p),
			Reader:   f,
			Size:     info.Size(),
		})
	}
	return uploads, cleanup, nil
}

// --- messages ---

// parseFlagsFlexible allows flags to appear before or after positional
// arguments (matching slackcli / Commander.js), so invocations like
// `slk search people paul --json` and `slk conversations read C1 --json`
// work without forcing flags before positionals. Only -h/--help, known
// flags, and --long flags are hoisted so search negations like -staging
// stay positional while typos like --jsno still fail flag parsing.
func parseFlagsFlexible(fs *flag.FlagSet, args []string) error {
	var flagArgs, posArgs []string
	boolFlags := map[string]bool{"h": true, "help": true}
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			boolFlags[f.Name] = true
		}
	})
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			isLong := strings.HasPrefix(a, "--")
			name := strings.TrimLeft(a, "-")
			eqIdx := strings.IndexByte(name, '=')
			if eqIdx >= 0 {
				name = name[:eqIdx]
			}
			known := name == "h" || name == "help" || fs.Lookup(name) != nil
			if isLong || known {
				flagArgs = append(flagArgs, a)
				if eqIdx < 0 && !boolFlags[name] && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
		}
		posArgs = append(posArgs, a)
	}
	if len(posArgs) > 0 {
		flagArgs = append(flagArgs, "--")
	}
	return fs.Parse(append(flagArgs, posArgs...))
}

func parseCLIFlags(fs *flag.FlagSet, env cliEnv, args []string) error {
	if env.jsonMode {
		fs.SetOutput(io.Discard)
	} else {
		fs.SetOutput(env.stderr)
	}
	if err := parseFlagsFlexible(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if env.jsonMode {
				fs.SetOutput(env.stderr)
				fs.Usage()
			}
			return err
		}
		if env.jsonMode {
			return usageErr(err)
		}
		return errCLIUsage
	}
	return nil
}

func parseOptionalChannelArg(fs *flag.FlagSet, channelID string) (string, error) {
	if channelID != "" && fs.NArg() > 0 {
		return "", usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if fs.NArg() > 1 {
		return "", usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(1)))
	}
	if channelID == "" && fs.NArg() == 1 {
		channelID = fs.Arg(0)
	}
	if channelID == "" {
		return "", usageErr(errors.New("channel ID is required (positional or --channel-id)"))
	}
	return channelID, nil
}

func cmdMessagesSend(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		recipient string
		message   string
		msgFile   string
		threadTS  string
		broadcast bool
		dryRun    bool
		jsonOut   bool
		filePaths stringSliceFlag
	)
	fs := flag.NewFlagSet("slk messages send", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&recipient, "recipient-id", "", "channel, DM, or user ID (U.../W... opens a DM)")
	fs.StringVar(&message, "message", "", "message text")
	fs.StringVar(&msgFile, "message-file", "", "read message text from file, or - for stdin")
	fs.StringVar(&threadTS, "thread-ts", "", "reply to thread timestamp")
	fs.BoolVar(&broadcast, "broadcast", false, "also send thread reply to channel")
	fs.Var(&filePaths, "file", "file path to upload (repeatable)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview without sending")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if recipient == "" {
		return usageErr(errors.New("--recipient-id is required"))
	}
	if broadcast && threadTS == "" {
		return usageErr(errors.New("--broadcast requires --thread-ts"))
	}
	if broadcast && len(filePaths) > 0 {
		return usageErr(errors.New("--broadcast is not supported with --file"))
	}
	text, err := readMessageText(message, msgFile, env.stdin, len(filePaths) == 0)
	if err != nil {
		return err
	}

	if dryRun {
		if err := statFilesForUpload(filePaths); err != nil {
			return err
		}
		files := []string(filePaths)
		if files == nil {
			files = []string{}
		}
		payload := map[string]any{
			"dry_run":      true,
			"action":       "messages.send",
			"recipient_id": recipient,
			"text":         text,
			"thread_ts":    threadTS,
			"broadcast":    broadcast,
			"files":        files,
		}
		if jsonOut {
			return writeJSON(env.stdout, payload)
		}
		fmt.Fprintf(env.stdout, "[dry-run] Would send to %s", recipient)
		if threadTS != "" {
			fmt.Fprintf(env.stdout, " (thread %s)", threadTS)
		}
		if len(filePaths) > 0 {
			fmt.Fprintf(env.stdout, " with %d file(s)", len(filePaths))
		}
		fmt.Fprintln(env.stdout)
		return nil
	}

	uploads, cleanup, err := openFilesForUpload(filePaths)
	if err != nil {
		return err
	}
	defer cleanup()

	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	channelID := recipient
	if strings.HasPrefix(recipient, "U") || strings.HasPrefix(recipient, "W") {
		chID, _, err := client.OpenConversation(ctx, []string{recipient})
		if err != nil {
			return fmt.Errorf("opening DM with %s: %w", recipient, err)
		}
		channelID = chID
	}

	if len(uploads) > 0 {
		if err := client.UploadFiles(ctx, channelID, threadTS, text, uploads, nil); err != nil {
			return err
		}
		if jsonOut {
			return writeJSON(env.stdout, map[string]any{
				"ok":        true,
				"channel":   channelID,
				"thread_ts": threadTS,
				"files":     len(uploads),
			})
		}
		fmt.Fprintf(env.stdout, "Uploaded %d file(s) to %s\n", len(uploads), channelID)
		return nil
	}

	var tsOut string
	if threadTS != "" {
		tsOut, _, err = client.SendReply(ctx, channelID, threadTS, text, broadcast)
	} else {
		tsOut, _, err = client.SendMessage(ctx, channelID, text)
	}
	if err != nil {
		return err
	}
	chOut := channelID
	permalink, _ := client.GetPermalink(ctx, chOut, tsOut, threadTS)
	if jsonOut {
		out := map[string]any{
			"ok":      true,
			"channel": chOut,
			"ts":      tsOut,
		}
		if threadTS != "" {
			out["thread_ts"] = threadTS
		}
		if permalink != "" {
			out["permalink"] = permalink
		}
		return writeJSON(env.stdout, out)
	}
	fmt.Fprintf(env.stdout, "Message timestamp: %s\n", tsOut)
	if permalink != "" {
		fmt.Fprintf(env.stdout, "Permalink: %s\n", permalink)
	}
	return nil
}

func cmdMessagesEdit(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		channelID string
		ts        string
		message   string
		msgFile   string
		dryRun    bool
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk messages edit", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&channelID, "channel-id", "", "channel or DM ID")
	fs.StringVar(&ts, "timestamp", "", "message timestamp")
	fs.StringVar(&message, "message", "", "new message text")
	fs.StringVar(&msgFile, "message-file", "", "read message text from file, or - for stdin")
	fs.BoolVar(&dryRun, "dry-run", false, "preview without editing")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if channelID == "" {
		return usageErr(errors.New("--channel-id is required"))
	}
	if ts == "" {
		return usageErr(errors.New("--timestamp is required"))
	}
	text, err := readMessageText(message, msgFile, env.stdin, true)
	if err != nil {
		return err
	}
	if dryRun {
		if jsonOut {
			return writeJSON(env.stdout, map[string]any{
				"dry_run":    true,
				"action":     "messages.edit",
				"channel_id": channelID,
				"timestamp":  ts,
				"text":       text,
			})
		}
		fmt.Fprintf(env.stdout, "[dry-run] Would edit %s in %s\n", ts, channelID)
		return nil
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	// EditMessage returns (mrkdwnText, err), not a timestamp.
	if _, err := client.EditMessage(ctx, channelID, ts, text); err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"ok": true, "channel": channelID, "ts": ts})
	}
	fmt.Fprintf(env.stdout, "Edited message %s in %s\n", ts, channelID)
	return nil
}

func cmdMessagesDelete(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		channelID string
		ts        string
		dryRun    bool
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk messages delete", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&channelID, "channel-id", "", "channel or DM ID")
	fs.StringVar(&ts, "timestamp", "", "message timestamp")
	fs.BoolVar(&dryRun, "dry-run", false, "preview without deleting")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if channelID == "" {
		return usageErr(errors.New("--channel-id is required"))
	}
	if ts == "" {
		return usageErr(errors.New("--timestamp is required"))
	}
	if dryRun {
		if jsonOut {
			return writeJSON(env.stdout, map[string]any{
				"dry_run":    true,
				"action":     "messages.delete",
				"channel_id": channelID,
				"timestamp":  ts,
			})
		}
		fmt.Fprintf(env.stdout, "[dry-run] Would delete %s in %s\n", ts, channelID)
		return nil
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	if err := client.RemoveMessage(ctx, channelID, ts); err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"ok": true, "channel": channelID, "ts": ts})
	}
	fmt.Fprintf(env.stdout, "Deleted message %s in %s\n", ts, channelID)
	return nil
}

func cmdMessagesReact(ctx context.Context, env cliEnv, args []string, add bool) error {
	verb := "react"
	action := "messages.react"
	if !add {
		verb = "unreact"
		action = "messages.unreact"
	}
	var (
		workspace string
		channelID string
		ts        string
		emoji     string
		dryRun    bool
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk messages "+verb, flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&channelID, "channel-id", "", "channel or DM ID")
	fs.StringVar(&ts, "timestamp", "", "message timestamp")
	fs.StringVar(&emoji, "emoji", "", "emoji name (with or without colons)")
	fs.BoolVar(&dryRun, "dry-run", false, "preview without modifying reaction")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	emoji = normalizeEmoji(emoji)
	if channelID == "" || ts == "" || emoji == "" {
		return usageErr(errors.New("--channel-id, --timestamp, and --emoji are required"))
	}
	if dryRun {
		if jsonOut {
			return writeJSON(env.stdout, map[string]any{
				"dry_run":    true,
				"action":     action,
				"channel_id": channelID,
				"timestamp":  ts,
				"emoji":      emoji,
			})
		}
		fmt.Fprintf(env.stdout, "[dry-run] Would %s :%s: on %s in %s\n", verb, emoji, ts, channelID)
		return nil
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	if add {
		err = client.AddReaction(ctx, channelID, ts, emoji)
	} else {
		err = client.RemoveReaction(ctx, channelID, ts, emoji)
	}
	if err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"ok": true, "channel": channelID, "ts": ts, "emoji": emoji})
	}
	fmt.Fprintf(env.stdout, "%sed :%s: on %s in %s\n", strings.ToUpper(verb[:1])+verb[1:], emoji, ts, channelID)
	return nil
}

// --- conversations ---

type cliConversation struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	IsPrivate  bool   `json:"is_private"`
	IsIM       bool   `json:"is_im,omitempty"`
	IsMPIM     bool   `json:"is_mpim,omitempty"`
	User       string `json:"user,omitempty"`
	IsArchived bool   `json:"is_archived,omitempty"`
}

func cmdConversationsList(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk conversations list", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	channels, err := listCLIConversations(ctx, client)
	if err != nil {
		return err
	}
	out := make([]cliConversation, 0, len(channels))
	for _, ch := range channels {
		out = append(out, cliConversation{
			ID:         ch.ID,
			Name:       ch.Name,
			IsPrivate:  ch.IsPrivate,
			IsIM:       ch.IsIM,
			IsMPIM:     ch.IsMpIM,
			User:       ch.User,
			IsArchived: ch.IsArchived,
		})
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"channels": out})
	}
	for _, ch := range out {
		label := ch.Name
		if label == "" {
			label = ch.User
		}
		if label == "" {
			label = ch.ID
		}
		fmt.Fprintf(env.stdout, "%s\t%s\n", ch.ID, label)
	}
	return nil
}

type cliUnreadChannel struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	User         string `json:"user,omitempty"`
	IsPrivate    *bool  `json:"is_private,omitempty"`
	HasUnreads   bool   `json:"has_unreads"`
	MentionCount int    `json:"mention_count"`
}

type cliUnreadThreads struct {
	HasUnreads   bool `json:"has_unreads"`
	MentionCount int  `json:"mention_count"`
}

func cmdConversationsUnread(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk conversations unread", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	var (
		unreads        []slackclient.UnreadInfo
		threads        slackclient.ThreadsAggregate
		orgClient      cliClient
		fromOrgSibling bool
	)
	if client.IsGridMember() {
		var orgErr error
		if env.openGridOrg != nil {
			orgClient, orgErr = env.openGridOrg(ctx, client.EnterpriseID(), client.UserID())
			if orgErr != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if orgClient != nil {
				unreads, threads, _, err = orgClient.GetUnreadCounts()
				if err != nil {
					return err
				}
				fromOrgSibling = true
			}
		}
		if !fromOrgSibling {
			unreads, threads, _, err = client.GetUnreadCounts()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if orgErr != nil {
					return fmt.Errorf("unread counts are unavailable for Enterprise Grid member workspace %s (%w); org session lookup also failed: %v", client.TeamName(), err, orgErr)
				}
				return fmt.Errorf("unread counts are unavailable for Enterprise Grid member workspace %s (%w); add the Enterprise Grid org session via 'slk --add-workspace' or pass --workspace with the org session", client.TeamName(), err)
			}
		}
	} else {
		unreads, threads, _, err = client.GetUnreadCounts()
		if err != nil {
			return err
		}
	}
	// client.counts returns every conversation, read and unread.
	active := make([]slackclient.UnreadInfo, 0, len(unreads))
	for _, u := range unreads {
		if u.HasUnread || u.MentionCount > 0 {
			active = append(active, u)
		}
	}
	chByID := map[string]slack.Channel{}
	if len(active) > 0 {
		channels, chErr := listCLIConversations(ctx, client)
		if chErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if fromOrgSibling {
				return fmt.Errorf("listing conversations for %s: %w", client.TeamName(), chErr)
			}
		} else {
			for _, ch := range channels {
				chByID[ch.ID] = ch
			}
		}
		if fromOrgSibling {
			var missingIDs []string
			for _, u := range active {
				if _, ok := chByID[u.ChannelID]; !ok {
					missingIDs = append(missingIDs, u.ChannelID)
				}
			}
			if err := recoverGridMemberUnreads(ctx, client, orgClient, chByID, missingIDs); err != nil {
				return err
			}
		}
	}
	items := make([]cliUnreadChannel, 0, len(active))
	for _, u := range active {
		ch, ok := chByID[u.ChannelID]
		if fromOrgSibling && !ok {
			continue
		}
		item := cliUnreadChannel{
			ID:           u.ChannelID,
			HasUnreads:   u.HasUnread,
			MentionCount: u.MentionCount,
		}
		if ok {
			isPriv := ch.IsPrivate
			item.Name = ch.Name
			item.User = ch.User
			item.IsPrivate = &isPriv
		}
		items = append(items, item)
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{
			"unread_channels": items,
			"threads": cliUnreadThreads{
				HasUnreads:   threads.HasUnreads,
				MentionCount: threads.MentionCount,
			},
		})
	}
	if len(items) == 0 && !threads.HasUnreads && threads.MentionCount == 0 {
		fmt.Fprintln(env.stdout, "All caught up! No unread messages.")
		return nil
	}
	for _, item := range items {
		label := item.Name
		if label == "" {
			label = item.User
		}
		if label == "" {
			label = item.ID
		}
		if item.MentionCount > 0 {
			fmt.Fprintf(env.stdout, "%s\t%s (%d mentions)\n", item.ID, label, item.MentionCount)
		} else {
			fmt.Fprintf(env.stdout, "%s\t%s\n", item.ID, label)
		}
	}
	if threads.HasUnreads || threads.MentionCount > 0 {
		fmt.Fprintf(env.stdout, "threads\tunread=%t mentions=%d\n", threads.HasUnreads, threads.MentionCount)
	}
	return nil
}

func cmdConversationsRead(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		channelID string
		threadTS  string
		limit     int
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk conversations read", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&channelID, "channel-id", "", "channel or DM ID")
	fs.StringVar(&threadTS, "thread-ts", "", "read replies for this thread timestamp")
	fs.IntVar(&limit, "limit", 20, "number of messages to fetch")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	var err error
	channelID, err = parseOptionalChannelArg(fs, channelID)
	if err != nil {
		return err
	}
	if limit <= 0 {
		return usageErr(errors.New("--limit must be positive"))
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	var msgs []slack.Message
	if threadTS != "" {
		msgs, err = client.GetReplies(ctx, channelID, threadTS)
		if err == nil && limit > 0 && len(msgs) > limit {
			msgs = msgs[len(msgs)-limit:]
		}
	} else {
		msgs, err = client.GetHistory(ctx, channelID, limit, "")
	}
	if err != nil {
		return err
	}
	if msgs == nil {
		msgs = []slack.Message{}
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"channel": channelID, "messages": msgs})
	}
	for _, m := range msgs {
		who := m.User
		if who == "" {
			who = m.Username
		}
		fmt.Fprintf(env.stdout, "[%s] %s: %s\n", m.Timestamp, who, m.Text)
	}
	return nil
}

func cmdConversationsMarkRead(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		channelID string
		ts        string
		threadTS  string
		dryRun    bool
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk conversations mark-read", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&channelID, "channel-id", "", "channel or DM ID")
	fs.StringVar(&ts, "ts", "", "timestamp to mark read (defaults to latest message)")
	fs.StringVar(&threadTS, "thread-ts", "", "mark thread replies read")
	fs.BoolVar(&dryRun, "dry-run", false, "preview without marking read")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	var err error
	channelID, err = parseOptionalChannelArg(fs, channelID)
	if err != nil {
		return err
	}
	if dryRun {
		if jsonOut {
			return writeJSON(env.stdout, map[string]any{
				"dry_run":    true,
				"action":     "conversations.mark-read",
				"channel_id": channelID,
				"ts":         ts,
				"thread_ts":  threadTS,
			})
		}
		fmt.Fprintf(env.stdout, "[dry-run] Would mark %s as read\n", channelID)
		return nil
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	if ts == "" {
		if threadTS != "" {
			replies, err := client.GetReplies(ctx, channelID, threadTS)
			if err != nil {
				return err
			}
			if len(replies) == 0 {
				return errors.New("no messages found in thread")
			}
			ts = replies[len(replies)-1].Timestamp
		} else {
			msgs, err := client.GetHistory(ctx, channelID, 1, "")
			if err != nil {
				return err
			}
			if len(msgs) == 0 {
				return errors.New("no messages found in channel")
			}
			ts = msgs[0].Timestamp
		}
	}
	if threadTS != "" {
		err = client.MarkThread(ctx, channelID, threadTS, ts)
	} else {
		err = client.MarkChannel(ctx, channelID, ts)
	}
	if err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"ok": true, "channel": channelID, "ts": ts, "thread_ts": threadTS})
	}
	fmt.Fprintf(env.stdout, "Marked %s read at %s\n", channelID, ts)
	return nil
}

// --- search ---

type cliPerson struct {
	ID          string `json:"id"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	IsExternal  bool   `json:"is_external,omitempty"`
}

func cmdSearchPeople(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk search people", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return usageErr(errors.New("search query is required"))
	}
	client, searcher, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	if searcher == nil {
		return errors.New("people search is unavailable for this workspace")
	}
	users, err := searcher.UsersSearch(ctx, query, "", nil)
	if err != nil {
		return err
	}
	teamID := client.TeamID()
	out := make([]cliPerson, 0, len(users))
	for _, u := range users {
		if u.Deleted {
			continue
		}
		out = append(out, cliPerson{
			ID:          u.ID,
			Username:    u.Name,
			DisplayName: username.FromProfile(u.Profile.DisplayName, u.Profile.RealName, u.Name),
			IsExternal:  u.TeamID != "" && u.TeamID != teamID,
		})
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"people": out})
	}
	for _, p := range out {
		ext := ""
		if p.IsExternal {
			ext = " [external]"
		}
		fmt.Fprintf(env.stdout, "%s\t@%s\t%s%s\n", p.ID, p.Username, p.DisplayName, ext)
	}
	return nil
}

func cmdSearchMessages(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		limit     int
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk search messages", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.IntVar(&limit, "limit", 20, "maximum matches to return")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if limit <= 0 {
		return usageErr(errors.New("--limit must be positive"))
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return usageErr(errors.New("search query is required"))
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	res, err := client.SearchMessages(ctx, query, limit)
	if err != nil {
		return err
	}
	if res == nil {
		res = &slack.SearchMessages{Matches: []slack.SearchMessage{}}
	} else if res.Matches == nil {
		res.Matches = []slack.SearchMessage{}
	}
	if jsonOut {
		return writeJSON(env.stdout, res)
	}
	for _, m := range res.Matches {
		fmt.Fprintf(env.stdout, "%s\t[%s] %s: %s\n", m.Channel.ID, m.Timestamp, m.Username, m.Text)
	}
	return nil
}

// --- workspace ---

type cliWorkspaceInfo struct {
	TeamID string `json:"team_id"`
	Slug   string `json:"slug,omitempty"`
	Name   string `json:"name,omitempty"`
	Domain string `json:"domain,omitempty"`
}

func cmdWorkspaceList(env cliEnv, args []string) error {
	var jsonOut bool
	fs := flag.NewFlagSet("slk workspace list", flag.ContinueOnError)
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if env.listWorkspaces == nil {
		return errors.New("workspace store unavailable")
	}
	ordered, err := env.listWorkspaces()
	if err != nil {
		return err
	}
	out := make([]cliWorkspaceInfo, 0, len(ordered))
	for _, ot := range ordered {
		out = append(out, cliWorkspaceInfo{
			TeamID: ot.Token.TeamID,
			Slug:   ot.Slug,
			Name:   ot.Token.TeamName,
			Domain: ot.Token.Domain,
		})
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{"workspaces": out})
	}
	for _, w := range out {
		fmt.Fprintf(env.stdout, "%s\t%s\t%s\n", w.TeamID, w.Slug, w.Name)
	}
	return nil
}

func cmdWorkspaceWhoami(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk workspace whoami", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{
			"ok":        true,
			"team_id":   client.TeamID(),
			"team_name": client.TeamName(),
			"user_id":   client.UserID(),
			"user_name": client.UserName(),
		})
	}
	fmt.Fprintf(env.stdout, "%s (%s) as @%s (%s)\n", client.TeamName(), client.TeamID(), client.UserName(), client.UserID())
	return nil
}
