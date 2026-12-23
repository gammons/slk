//go:build goolm && sqlite_fts5

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/matrix"
)

// matrixPrompter reads answers from the terminal before the TUI starts.
type matrixPrompter struct {
	in *bufio.Reader
}

func newMatrixPrompter() *matrixPrompter { return &matrixPrompter{in: bufio.NewReader(os.Stdin)} }

func (p *matrixPrompter) line(prompt, def string) (string, error) {
	if def != "" {
		fmt.Printf("%s [%s]: ", prompt, def)
	} else {
		fmt.Printf("%s: ", prompt)
	}
	s, err := p.in.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		s = def
	}
	return s, nil
}

func (p *matrixPrompter) secret(prompt string) (string, error) {
	fmt.Printf("%s: ", prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return strings.TrimSpace(string(b)), err
}

func (p *matrixPrompter) yes(prompt string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	s, err := p.line(prompt+" ("+hint+")", "")
	if err != nil {
		return false, err
	}
	if s == "" {
		return def, nil
	}
	return strings.HasPrefix(strings.ToLower(s), "y"), nil
}

// matrixLogin runs the interactive login: through the browser (OAuth device
// code) when the homeserver offers it, otherwise with a password, which is
// also the fallback when the browser login cannot start. The password is
// returned for verify, empty after a browser login.
func matrixLogin(ctx context.Context, b *matrix.Backend, p *matrixPrompter) (password string, err error) {
	fmt.Println("Log in to Matrix.")
	raw, err := p.line("User ID (e.g. @you:example.com)", "")
	if err != nil {
		return "", err
	}
	userID := id.UserID(raw)
	if !strings.HasPrefix(raw, "@") {
		return "", fmt.Errorf("user ID must look like @name:server")
	}
	discovered, err := matrix.DiscoverHomeserver(ctx, userID)
	if err != nil {
		return "", err
	}
	hsURL, err := p.line("Homeserver URL", discovered)
	if err != nil {
		return "", err
	}
	methods, err := b.LoginMethods(ctx, hsURL)
	if err != nil {
		return "", fmt.Errorf("asking %s how to log in: %w", hsURL, err)
	}
	switch {
	case methods.OAuthDeviceCode:
		d, err := b.StartDeviceLogin(ctx, hsURL, userID)
		if err == nil {
			return "", matrixDeviceLogin(ctx, b, d)
		}
		// Some servers advertise the device code flow but refuse to register
		// a client that only uses it (Tuwunel answers 422).
		if !methods.Password {
			return "", err
		}
		fmt.Printf("Browser login is not available (%v).\nLogging in with your password instead.\n", err)
	case methods.Password:
	case methods.OAuth || methods.SSO:
		return "", errors.New("this homeserver only offers browser login without a device code (SSO), which slk does not support yet")
	default:
		return "", errors.New("this homeserver offers no login method slk supports")
	}
	password, err = p.secret("Password")
	if err != nil {
		return "", err
	}
	if err := b.Login(ctx, hsURL, userID, password); err != nil {
		return "", fmt.Errorf("login failed: %w", err)
	}
	fmt.Println("Logged in.")
	return password, nil
}

// matrixDeviceLogin finishes a login started through the homeserver's
// authorization server: the user approves it in any browser, on any device.
func matrixDeviceLogin(ctx context.Context, b *matrix.Backend, d *matrix.DeviceLogin) error {
	fmt.Println()
	fmt.Println("Approve this login in a browser (on any device):")
	fmt.Println()
	fmt.Println("    " + d.URL)
	fmt.Println()
	if d.CodeInURL {
		fmt.Printf("and check that it shows the code %s.\n", d.Code)
	} else {
		fmt.Printf("and enter the code %s.\n", d.Code)
	}
	fmt.Println("Waiting for approval (Ctrl-C to cancel)...")
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if err := b.FinishDeviceLogin(ctx, d); err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	fmt.Println("Logged in.")
	return nil
}

// matrixVerify makes this device trusted: it unlocks secret storage with the
// recovery key, or sets up encryption for an account that has none. An
// identity without a recovery key is replaced only if the user says so.
// password is empty when the session was restored rather than logged in.
func matrixVerify(ctx context.Context, b *matrix.Backend, p *matrixPrompter, password string) error {
	state := b.Verification()
	if state.IsVerified {
		return nil
	}
	if !state.HasSSSS {
		fmt.Println()
		question := "Set up cross-signing and key backup now"
		if state.HasCrossSigning {
			fmt.Println("This account already has an encryption identity (cross-signing), set up by")
			fmt.Println("another client, but no recovery key that slk could verify this device with.")
			fmt.Println()
			fmt.Println("To keep it, answer no, set up recovery in that client (in Element: Settings →")
			fmt.Println("Encryption), then start slk again and enter the recovery key.")
			fmt.Println()
			fmt.Println("Replacing it creates a new identity and an empty key backup. You will have to")
			fmt.Println("verify your other devices again, and older encrypted messages stay unreadable")
			fmt.Println("here until one of those devices shares their keys.")
			question = "Replace the existing encryption identity"
		} else {
			fmt.Println("This account has no encryption backup (secret storage) set up yet.")
		}
		ok, err := p.yes(question, !state.HasCrossSigning)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("encryption setup declined; slk needs a verified device to read encrypted rooms")
		}
		key, err := matrixBootstrap(ctx, b, p, password)
		if err != nil {
			return fmt.Errorf("setting up encryption: %w", err)
		}
		fmt.Println()
		fmt.Println("Encryption is set up. Your recovery key is:")
		fmt.Println()
		fmt.Println("    " + key)
		fmt.Println()
		fmt.Println("Store it somewhere safe (a password manager). You need it to verify")
		fmt.Println("new devices and to restore message history if you lose all devices.")
		_, err = p.line("Press Enter once you have saved it", "")
		return err
	}
	fmt.Println()
	fmt.Println("Verify this device with your recovery key (or security passphrase).")
	fmt.Println("It is the key Element calls \"Recovery key\" under Settings → Encryption.")
	for attempt := 1; attempt <= 3; attempt++ {
		key, err := p.secret("Recovery key")
		if err != nil {
			return err
		}
		if err = b.Verify(ctx, key); err == nil {
			fmt.Println("Device verified.")
			return nil
		}
		fmt.Printf("Verification failed: %v\n", err)
	}
	return errors.New("device verification failed")
}

// matrixBootstrap sets up cross-signing and key backup. The server must
// authorize publishing the cross-signing keys: a password session
// proves it with the password, an OAuth session by the user allowing
// it on the authorization server's account page. A brand-new account
// needs neither, so an OAuth session tries without first.
func matrixBootstrap(ctx context.Context, b *matrix.Backend, p *matrixPrompter, password string) (string, error) {
	if !b.UsesOAuth() {
		if password == "" {
			var err error
			if password, err = p.secret("Account password (to authorize the setup)"); err != nil {
				return "", err
			}
		}
		return b.Bootstrap(ctx, password)
	}
	key, err := b.Bootstrap(ctx, "")
	if err == nil {
		return key, nil
	}
	resetURL := b.CrossSigningResetURL(ctx)
	if resetURL == "" || !matrix.NeedsApproval(err) {
		return "", err
	}
	fmt.Println()
	fmt.Println("Your homeserver needs you to allow this in the browser first:")
	fmt.Println()
	fmt.Println("    " + resetURL)
	fmt.Println()
	if _, err := p.line("Press Enter once you have allowed it", ""); err != nil {
		return "", err
	}
	return b.Bootstrap(ctx, "")
}
