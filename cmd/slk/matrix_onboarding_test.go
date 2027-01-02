//go:build goolm && sqlite_fts5

package main

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// Prompts read from a pipe or test reader must stay line-based, keep the
// default answer, and validate only when asked.
func TestMatrixPrompterPlainFallback(t *testing.T) {
	p := &matrixPrompter{
		in:  bufio.NewReader(strings.NewReader("@you:example.com\n\n\n")),
		tty: func() bool { return false },
	}
	got, err := p.lineValid("User ID", "", validateMatrixUserID)
	if err != nil || got != "@you:example.com" {
		t.Fatalf("lineValid = (%q, %v), want the typed user ID", got, err)
	}
	hs, err := p.line("Homeserver URL", "https://matrix.example.com")
	if err != nil || hs != "https://matrix.example.com" {
		t.Fatalf("line default = (%q, %v), want the default homeserver", hs, err)
	}
	yes, err := p.yes("Set up encryption", true)
	if err != nil || !yes {
		t.Fatalf("yes default = (%v, %v), want true", yes, err)
	}
}

func TestMatrixPrompterPlainFallbackValidationAndNo(t *testing.T) {
	p := &matrixPrompter{
		in:  bufio.NewReader(strings.NewReader("not-a-user\nn\n")),
		tty: func() bool { return false },
	}
	errBadUser := errors.New("user ID must look like @name:server")
	if _, err := p.lineValid("User ID", "", validateMatrixUserID); err == nil || err.Error() != errBadUser.Error() {
		t.Fatalf("lineValid error = %v, want %v", err, errBadUser)
	}
	yes, err := p.yes("Set up encryption", true)
	if err != nil || yes {
		t.Fatalf("yes answer = (%v, %v), want false", yes, err)
	}
}

// Huh validates the raw form value before loginCredentials trims it, so the
// validator itself must accept a pasted ID with surrounding whitespace.
func TestValidateMatrixUserIDTrimsWhitespace(t *testing.T) {
	for _, ok := range []string{"@you:example.com", " @you:example.com", "@you:example.com\n"} {
		if err := validateMatrixUserID(ok); err != nil {
			t.Errorf("validateMatrixUserID(%q) = %v, want nil", ok, err)
		}
	}
	if err := validateMatrixUserID("  not-a-user"); err == nil {
		t.Error("validateMatrixUserID accepted an ID without @")
	}
}

func TestMatrixPrompterSecretExactReadsStdinWithoutTrimming(t *testing.T) {
	p := &matrixPrompter{
		in:  bufio.NewReader(strings.NewReader("  spaced passphrase  \n")),
		tty: func() bool { return false },
	}
	got, err := p.secretExact("Key export passphrase")
	if err != nil {
		t.Fatalf("secretExact: %v", err)
	}
	want := "  spaced passphrase  "
	if got != want {
		t.Fatalf("secretExact = %q, want %q", got, want)
	}
}

func TestMatrixOnboardingHeader(t *testing.T) {
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	printMatrixOnboardingHeader(newOnboardingStyles(), "Sign in with your Matrix account.")
	_ = w.Close()
	os.Stdout = old
	b, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{"slk -- Matrix", "Sign in with your Matrix account."} {
		if !strings.Contains(out, want) {
			t.Errorf("header output %q does not contain %q", out, want)
		}
	}
}
