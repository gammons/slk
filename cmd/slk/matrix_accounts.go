//go:build goolm && sqlite_fts5

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gammons/slk/internal/matrix"
)

// A matrixAccount is one Matrix account slk --matrix connects: [matrix]
// accounts names them, each with its own data directory (database,
// encryption keys, recent emoji) under matrixDataDir. With no names
// configured there is one unnamed account, kept directly in
// matrixDataDir as before accounts could be named.
type matrixAccount struct {
	name string // "" for the unnamed account
	dir  string
	b    *matrix.Backend
}

// label names the account in prompts and errors.
func (a matrixAccount) label() string {
	if a.name == "" {
		return "Matrix account"
	}
	return fmt.Sprintf("Matrix account %q", a.name)
}

// matrixAccountFiles are an account's files in its data directory.
var matrixAccountFiles = append(slices.Clone(matrixDBFiles), "pickle.key", "recent-emoji.json")

// matrixAccounts lists the accounts names configures, with their data
// directories under root. Before the first start with names, the
// unnamed account's files move into the first named account's directory
// (adoptUnnamedMatrixAccount), so naming accounts keeps that session.
func matrixAccounts(root string, names []string) ([]matrixAccount, error) {
	if len(names) == 0 {
		return []matrixAccount{{dir: root}}, nil
	}
	accts := make([]matrixAccount, len(names))
	for i, name := range names {
		accts[i] = matrixAccount{name: name, dir: filepath.Join(root, name)}
	}
	if moved, err := adoptUnnamedMatrixAccount(root, accts[0].dir); err != nil {
		return nil, fmt.Errorf("moving the Matrix account in %s to %s: %w", root, accts[0].dir, err)
	} else if moved {
		fmt.Printf("Moved the existing Matrix account into %s (%s).\n", accts[0].dir, accts[0].label())
	}
	return accts, nil
}

// adoptUnnamedMatrixAccount moves the unnamed account's files from root
// into dir. It does nothing when root holds no database or dir already
// does, and reports whether it moved anything. The database moves last:
// while it is still in root the move is unfinished, so one that was
// interrupted carries on at the next start instead of opening the
// database without its key.
func adoptUnnamedMatrixAccount(root, dir string) (bool, error) {
	if !fileExists(filepath.Join(root, matrixDBFiles[0])) || fileExists(filepath.Join(dir, matrixDBFiles[0])) {
		return false, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	for _, name := range append(slices.Clone(matrixAccountFiles[1:]), matrixDBFiles[0]) {
		err := os.Rename(filepath.Join(root, name), filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

// pickMatrixAccount is the account args names (slk --matrix-logout
// [name]); with no name, the only account.
func pickMatrixAccount(accts []matrixAccount, args []string) (matrixAccount, error) {
	names := make([]string, 0, len(accts))
	for _, a := range accts {
		names = append(names, a.name)
	}
	if len(args) == 0 {
		if len(accts) == 1 {
			return accts[0], nil
		}
		return matrixAccount{}, fmt.Errorf("name the Matrix account to log out: one of %s", strings.Join(names, ", "))
	}
	for _, a := range accts {
		if a.name == args[0] && a.name != "" {
			return a, nil
		}
	}
	if len(accts) == 1 && accts[0].name == "" {
		return matrixAccount{}, fmt.Errorf("no Matrix account is named %q: [matrix] accounts is not set, so run slk --matrix-logout without a name", args[0])
	}
	return matrixAccount{}, fmt.Errorf("no Matrix account is named %q: [matrix] accounts lists %s", args[0], strings.Join(names, ", "))
}

// matrixFetchImage downloads a media reference through the account on
// screen first, then the others: an event's media is reachable only from
// an account in its room, and any account can fetch an mxc:// avatar.
func matrixFetchImage(accts []matrixAccount, active func() int) func(ctx context.Context, ref string) ([]byte, string, error) {
	return func(ctx context.Context, ref string) ([]byte, string, error) {
		first := active()
		order := []int{first}
		for i := range accts {
			if i != first {
				order = append(order, i)
			}
		}
		var lastErr error
		for _, i := range order {
			body, mime, err := accts[i].b.FetchImage(ctx, ref)
			if err == nil {
				return body, mime, nil
			}
			lastErr = err
		}
		return nil, "", lastErr
	}
}

// matrixAvatars answers the avatar pipeline for every account: a user's
// avatar and name from the account on screen, else from any account that
// knows the user.
type matrixAvatars struct {
	accts  []matrixAccount
	active func() int
}

func (m matrixAvatars) AvatarURL(userID string) string {
	if url := m.accts[m.active()].b.AvatarURL(userID); url != "" {
		return url
	}
	for _, a := range m.accts {
		if url := a.b.AvatarURL(userID); url != "" {
			return url
		}
	}
	return ""
}

func (m matrixAvatars) DisplayName(userID string) string {
	return m.accts[m.active()].b.DisplayName(userID)
}
