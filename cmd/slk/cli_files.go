// This file implements `slk files download`: it looks a file up with
// files.info and saves it with the same downloader and workspace
// credentials as the TUI's `d` key.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/gammons/slk/internal/filedl"
	"github.com/gammons/slk/internal/slackhttp"
)

// fileDownloader saves one Slack file and returns its local path.
type fileDownloader interface {
	Download(ctx context.Context, rawURL, name string) (string, error)
}

func newCLIFileDownloader(resolver *slackhttp.AuthResolver, dir string) fileDownloader {
	return filedl.New(resolver, dir)
}

func cmdFilesDownload(ctx context.Context, env cliEnv, args []string) error {
	var (
		workspace string
		fileID    string
		output    string
		jsonOut   bool
	)
	fs := flag.NewFlagSet("slk files download", flag.ContinueOnError)
	fs.StringVar(&workspace, "workspace", "", "workspace slug, team ID or name")
	fs.StringVar(&fileID, "file-id", "", "file ID, as in messages[].files[].id of conversations read --json (required)")
	fs.StringVar(&output, "output", ".", "directory to save into, created if missing")
	fs.BoolVar(&jsonOut, "json", false, "output JSON")
	if err := parseCLIFlags(fs, env, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if fileID == "" {
		return usageErr(errors.New("--file-id is required"))
	}
	// Absolute, so the printed path is unambiguous (a name can start
	// with "-").
	dir, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	client, _, err := env.open(ctx, env.resolveWorkspace(workspace))
	if err != nil {
		return err
	}
	f, err := client.GetFileInfo(ctx, fileID)
	if err != nil {
		return err
	}
	// The resolver gets every workspace's credentials, as for the TUI's
	// `d`: the file's URL can name another team (Slack Connect, Grid). The
	// selected one's come from the client, which may hold a token open
	// refreshed but couldn't save.
	own := client.FileAuth()
	tokens, err := env.listWorkspaces()
	if err != nil {
		return err
	}
	auths := make([]slackhttp.TeamAuth, 0, len(tokens))
	for _, ot := range tokens {
		a := slackhttp.TeamAuth{TeamID: ot.Token.TeamID, Token: ot.Token.AccessToken, DCookie: ot.Token.Cookie}
		if a.TeamID == own.TeamID {
			a = own
		}
		auths = append(auths, a)
	}
	// The name keeps the extension; a title can be a description.
	path, err := env.newDownloader(slackhttp.NewAuthResolver(auths), dir).Download(ctx, f.URLPrivate, f.Name)
	if err != nil {
		return err
	}
	if jsonOut {
		return writeJSON(env.stdout, map[string]any{
			"ok":      true,
			"file_id": f.ID,
			"name":    f.Name,
			"path":    path,
		})
	}
	fmt.Fprintln(env.stdout, path)
	return nil
}
