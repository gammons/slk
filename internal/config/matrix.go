package config

import (
	"fmt"
	"strings"
)

// Matrix is the [matrix] table, read by slk --matrix.
type Matrix struct {
	// Accounts names the Matrix accounts to connect at once, in rail
	// order; the first opens at startup. Each name is the account's
	// directory under the Matrix data directory, so it is a plain file
	// name. Empty means one account, kept directly in the data
	// directory, as before accounts could be named.
	Accounts []string `toml:"accounts"`
}

// validate checks the account names: each a distinct file name.
func (m Matrix) validate() error {
	seen := map[string]bool{}
	for _, name := range m.Accounts {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
			return fmt.Errorf("[matrix] accounts: %q is not a usable account name (it names a directory: no slashes, not starting with a dot)", name)
		}
		if seen[name] {
			return fmt.Errorf("[matrix] accounts: %q is listed twice", name)
		}
		seen[name] = true
	}
	return nil
}
