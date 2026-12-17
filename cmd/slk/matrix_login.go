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

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"
	"maunium.net/go/mautrix/id"

	"github.com/gammons/slk/internal/matrix"
)

// matrixPrompter reads answers from the terminal before the TUI starts.
type matrixPrompter struct {
	in  *bufio.Reader
	st  onboardingStyles
	tty func() bool // nil means ask whether stdin is a terminal
}

func newMatrixPrompter() *matrixPrompter {
	return &matrixPrompter{in: bufio.NewReader(os.Stdin), st: newOnboardingStyles()}
}

// interactive reports whether prompts can use huh's styled terminal forms.
// Without a terminal (pipes, scripts, tests) answers are read as plain lines.
func (p *matrixPrompter) interactive() bool {
	if p.tty != nil {
		return p.tty()
	}
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func matrixForm(fields ...huh.Field) *huh.Form {
	return huh.NewForm(huh.NewGroup(fields...)).
		WithTheme(huh.ThemeFunc(huh.ThemeDracula))
}

func (p *matrixPrompter) line(prompt, def string) (string, error) {
	return p.lineValid(prompt, def, nil)
}

func (p *matrixPrompter) lineValid(prompt, def string, validate func(string) error) (string, error) {
	if p.interactive() {
		value := def
		field := huh.NewInput().Title(prompt).Value(&value)
		if validate != nil {
			field.Validate(validate)
		}
		if err := matrixForm(field).Run(); err != nil {
			return "", err
		}
		value = strings.TrimSpace(value)
		if value == "" {
			value = def
		}
		return value, nil
	}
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
	if validate != nil {
		if err := validate(s); err != nil {
			return "", err
		}
	}
	return s, nil
}

func (p *matrixPrompter) secret(prompt string) (string, error) {
	if p.interactive() {
		var value string
		field := huh.NewInput().Title(prompt).EchoMode(huh.EchoModePassword).Value(&value)
		if err := matrixForm(field).Run(); err != nil {
			return "", err
		}
		return strings.TrimSpace(value), nil
	}
	fmt.Printf("%s: ", prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return strings.TrimSpace(string(b)), err
}

func (p *matrixPrompter) yes(prompt string, def bool) (bool, error) {
	if p.interactive() {
		value := def
		field := huh.NewConfirm().Title(prompt).
			Affirmative("Yes").Negative("No").Value(&value)
		if err := matrixForm(field).Run(); err != nil {
			return false, err
		}
		return value, nil
	}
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

func (p *matrixPrompter) errorLine(msg string) {
	fmt.Println(p.st.errorText.Render("  " + msg))
}

// printMatrixOnboardingHeader draws the same title/subtitle frame as the
// Slack onboarding (slk -- Add Workspace).
func printMatrixOnboardingHeader(st onboardingStyles, subtitle string) {
	fmt.Println()
	fmt.Println(st.title.Render("slk -- Matrix"))
	fmt.Println(st.subtitle.Render(subtitle))
	fmt.Println()
}

func validateMatrixUserID(s string) error {
	if !strings.HasPrefix(strings.TrimSpace(s), "@") {
		return errors.New("user ID must look like @name:server")
	}
	return nil
}

// loginCredentials asks for the user ID and homeserver. On a terminal both
// fields share one huh form; without one they are two prompts, with the
// discovered homeserver as the default answer to the second.
func (p *matrixPrompter) loginCredentials(ctx context.Context) (id.UserID, string, error) {
	if p.interactive() {
		var raw, hsURL string
		err := matrixForm(
			huh.NewInput().Title("User ID (e.g. @you:example.com)").
				Placeholder("@you:example.com").
				Validate(validateMatrixUserID).
				Value(&raw),
			huh.NewInput().Title("Homeserver URL").
				Description("Leave empty to discover it from your user ID.").
				Placeholder("https://matrix.example.com").
				Value(&hsURL),
		).Run()
		if err != nil {
			return "", "", err
		}
		userID := id.UserID(strings.TrimSpace(raw))
		hsURL = strings.TrimSpace(hsURL)
		if hsURL == "" {
			hsURL, err = matrix.DiscoverHomeserver(ctx, userID)
			if err != nil {
				p.errorLine(err.Error())
				return "", "", err
			}
		}
		return userID, hsURL, nil
	}
	raw, err := p.lineValid("User ID (e.g. @you:example.com)", "", validateMatrixUserID)
	if err != nil {
		return "", "", err
	}
	userID := id.UserID(raw)
	discovered, err := matrix.DiscoverHomeserver(ctx, userID)
	if err != nil {
		p.errorLine(err.Error())
		return "", "", err
	}
	hsURL, err := p.line("Homeserver URL", discovered)
	if err != nil {
		return "", "", err
	}
	return userID, hsURL, nil
}

// matrixLogin runs the interactive login: through the browser (OAuth device
// code) when the homeserver offers it, otherwise with a password, which is
// also the fallback when the browser login cannot start. The password is
// returned for verify, empty after a browser login.
func matrixLogin(ctx context.Context, b *matrix.Backend, p *matrixPrompter) (password string, err error) {
	userID, hsURL, err := p.loginCredentials(ctx)
	if err != nil {
		return "", err
	}
	fmt.Println(p.st.step.Render("Connecting..."))
	methods, err := b.LoginMethods(ctx, hsURL)
	if err != nil {
		p.errorLine(fmt.Sprintf("Asking %s how to log in: %v", hsURL, err))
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
		err := errors.New("this homeserver only offers browser login without a device code (SSO), which slk does not support yet")
		p.errorLine(err.Error())
		return "", err
	default:
		err := errors.New("this homeserver offers no login method slk supports")
		p.errorLine(err.Error())
		return "", err
	}
	password, err = p.secret("Password")
	if err != nil {
		return "", err
	}
	fmt.Println(p.st.step.Render("Logging in..."))
	if err := b.Login(ctx, hsURL, userID, password); err != nil {
		p.errorLine("Login failed: " + err.Error())
		return "", fmt.Errorf("login failed: %w", err)
	}
	fmt.Println(p.st.success.Render("  Logged in."))
	return password, nil
}

// matrixDeviceLogin finishes a login started through the homeserver's
// authorization server: the user approves it in any browser, on any device.
func matrixDeviceLogin(ctx context.Context, b *matrix.Backend, d *matrix.DeviceLogin) error {
	st := newOnboardingStyles()
	fmt.Println()
	fmt.Println(st.step.Render("Approve this login in a browser (on any device):"))
	fmt.Println()
	fmt.Println("    " + d.URL)
	fmt.Println()
	if d.CodeInURL {
		fmt.Printf("and check that it shows the code %s.\n", d.Code)
	} else {
		fmt.Printf("and enter the code %s.\n", d.Code)
	}
	fmt.Println(st.dim.Render("Waiting for approval (Ctrl-C to cancel)..."))
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if err := b.FinishDeviceLogin(ctx, d); err != nil {
		fmt.Println(st.errorText.Render("  Login failed: " + err.Error()))
		return fmt.Errorf("login failed: %w", err)
	}
	fmt.Println(st.success.Render("  Logged in."))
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
			fmt.Println(p.st.subtitle.Render("This account has no encryption backup (secret storage) set up yet."))
		}
		ok, err := p.yes(question, !state.HasCrossSigning)
		if err != nil {
			return err
		}
		if !ok {
			err := errors.New("encryption setup declined; slk needs a verified device to read encrypted rooms")
			p.errorLine(err.Error())
			return err
		}
		key, err := matrixBootstrap(ctx, b, p, password)
		if err != nil {
			p.errorLine("Setting up encryption: " + err.Error())
			return fmt.Errorf("setting up encryption: %w", err)
		}
		fmt.Println()
		fmt.Println(p.st.success.Render("  Encryption is set up."))
		fmt.Println(p.st.dim.Render("  Your recovery key is:"))
		fmt.Println()
		fmt.Println("    " + lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#4A9EFF")).Render(key))
		fmt.Println()
		fmt.Println(p.st.dim.Render("  Store it somewhere safe (a password manager). You need it to verify"))
		fmt.Println(p.st.dim.Render("  new devices and to restore message history if you lose all devices."))
		_, err = p.line("Press Enter once you have saved it", "")
		return err
	}
	fmt.Println()
	fmt.Println(p.st.subtitle.Render("Verify this device with your recovery key (or security passphrase)."))
	fmt.Println(p.st.dim.Render("It is the key Element calls \"Recovery key\" under Settings → Encryption."))
	for attempt := 1; attempt <= 3; attempt++ {
		key, err := p.secret("Recovery key")
		if err != nil {
			return err
		}
		if err = b.Verify(ctx, key); err == nil {
			fmt.Println(p.st.success.Render("  Device verified."))
			return nil
		}
		if errors.Is(err, matrix.ErrStaleSecretStorage) {
			for _, line := range []string{
				"Verification failed: the key is right, but the cross-signing keys it",
				"unlocks are older than the ones your homeserver publishes (the",
				"identity was reset without updating secret storage). Retyping it",
				"will not help. In a client that is still verified (Element: Settings",
				"→ Encryption), set up a new recovery key, then enter that one here.",
			} {
				p.errorLine(line)
			}
			continue
		}
		p.errorLine(fmt.Sprintf("Verification failed: %v", err))
	}
	err := errors.New("device verification failed")
	p.errorLine(err.Error())
	return err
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
	fmt.Println(p.st.step.Render("Your homeserver needs you to allow this in the browser first:"))
	fmt.Println()
	fmt.Println("    " + resetURL)
	fmt.Println()
	if _, err := p.line("Press Enter once you have allowed it", ""); err != nil {
		return "", err
	}
	return b.Bootstrap(ctx, "")
}
