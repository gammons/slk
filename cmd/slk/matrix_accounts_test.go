//go:build goolm && sqlite_fts5

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// With no names there is one account in the data directory itself; with
// names, one directory each.
func TestMatrixAccountsDirs(t *testing.T) {
	root := t.TempDir()
	accts, err := matrixAccounts(root, nil)
	if err != nil || len(accts) != 1 || accts[0].dir != root || accts[0].name != "" {
		t.Fatalf("unnamed: %+v, %v", accts, err)
	}
	accts, err = matrixAccounts(root, []string{"personal", "work"})
	if err != nil || len(accts) != 2 {
		t.Fatalf("named: %+v, %v", accts, err)
	}
	if accts[1].dir != filepath.Join(root, "work") || accts[1].name != "work" {
		t.Errorf("second account: %+v", accts[1])
	}
}

// Naming accounts moves the unnamed account's files into the first
// named directory, once; it never overwrites an account already there.
func TestMatrixAccountsAdoptUnnamed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "matrix.db"), "db")
	writeFile(t, filepath.Join(root, "pickle.key"), "key")
	writeFile(t, filepath.Join(root, "recent-emoji.json"), "[]")

	accts, err := matrixAccounts(root, []string{"personal", "work"})
	if err != nil {
		t.Fatal(err)
	}
	dir := accts[0].dir
	for name, want := range map[string]string{"matrix.db": "db", "pickle.key": "key", "recent-emoji.json": "[]"} {
		if got := readFile(t, filepath.Join(dir, name)); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
		if fileExists(filepath.Join(root, name)) {
			t.Errorf("%s left in the data directory", name)
		}
	}

	// A second unnamed database (a run without names in between) does
	// not replace the named account's.
	writeFile(t, filepath.Join(root, "matrix.db"), "other")
	if _, err := matrixAccounts(root, []string{"personal", "work"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "matrix.db")); got != "db" {
		t.Errorf("named account overwritten: %q", got)
	}
}

// A move that stops partway leaves the database where it was, and the
// next start finishes it, so the database never opens without its key.
func TestMatrixAccountsAdoptResumes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "personal")
	files := map[string]string{"matrix.db": "db", "matrix.db-wal": "wal", "pickle.key": "key", "recent-emoji.json": "[]"}
	for name, body := range files {
		writeFile(t, filepath.Join(root, name), body)
	}
	// A directory in the way of one file stops the move there.
	blocker := filepath.Join(dir, "recent-emoji.json", "x")
	writeFile(t, blocker, "")
	if _, err := matrixAccounts(root, []string{"personal"}); err == nil {
		t.Fatal("the blocked move reported no error")
	}
	if !fileExists(filepath.Join(root, "matrix.db")) || fileExists(filepath.Join(dir, "matrix.db")) {
		t.Fatal("the database moved before the other files")
	}

	if err := os.RemoveAll(filepath.Dir(blocker)); err != nil {
		t.Fatal(err)
	}
	if _, err := matrixAccounts(root, []string{"personal"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if got := readFile(t, filepath.Join(dir, name)); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestPickMatrixAccount(t *testing.T) {
	unnamed := []matrixAccount{{dir: "/d"}}
	named := []matrixAccount{{name: "personal"}, {name: "work"}}

	if a, err := pickMatrixAccount(unnamed, nil); err != nil || a.dir != "/d" {
		t.Errorf("unnamed, no arg: %+v, %v", a, err)
	}
	if _, err := pickMatrixAccount(unnamed, []string{"work"}); err == nil {
		t.Error("unnamed, a name: accepted")
	}
	if a, err := pickMatrixAccount(named, []string{"work"}); err != nil || a.name != "work" {
		t.Errorf("named: %+v, %v", a, err)
	}
	if _, err := pickMatrixAccount(named, nil); err == nil || !strings.Contains(err.Error(), "personal, work") {
		t.Errorf("several, no arg: %v", err)
	}
	if _, err := pickMatrixAccount(named, []string{"nope"}); err == nil {
		t.Error("unknown name accepted")
	}
}
