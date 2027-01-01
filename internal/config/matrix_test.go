package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMatrixAccounts(t *testing.T) {
	cfg := loadConfigString(t, "[matrix]\naccounts = [\"personal\", \"work\"]\n")
	if want := []string{"personal", "work"}; !slices.Equal(cfg.Matrix.Accounts, want) {
		t.Errorf("got %v, want %v", cfg.Matrix.Accounts, want)
	}
	if cfg := loadConfigString(t, ""); len(cfg.Matrix.Accounts) != 0 {
		t.Errorf("unset: got %v", cfg.Matrix.Accounts)
	}
}

// An account name is a directory name: Load refuses one that is not, or
// one listed twice.
func TestMatrixAccountsRejected(t *testing.T) {
	for _, accounts := range [][]string{{""}, {"a/b"}, {`a\b`}, {".."}, {".hidden"}, {"work", "work"}} {
		if err := (Matrix{Accounts: accounts}).validate(); err == nil {
			t.Errorf("accounts %q: accepted", accounts)
		}
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[matrix]\naccounts = [\"../x\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("Load accepted a bad account name")
	}
}
