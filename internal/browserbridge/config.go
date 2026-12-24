// Package browserbridge connects slk to the user's normal browser for Slack
// sign-in. The browser holds the session (and the user's SSO session); a tiny
// browser extension reads Slack's HttpOnly `d` cookie and the xoxc workspace
// tokens Slack's web client keeps in localStorage (localConfig_v2), and hands
// them to slk over a loopback listener while slk is waiting to sign in or
// renew.
//
// Nothing here drives a browser. The extension hands over the browser's own
// session; slk validates and saves it.
package browserbridge

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultPort is the loopback port the extension posts to. Both sides agree
// on it so the extension needs no discovery mechanism; the handshake's HMAC
// with the pairing secret protects against another local process on the port.
const DefaultPort = 38917

// ErrNotPaired means no pairing secret has been created for this data dir.
var ErrNotPaired = errors.New("browser bridge is not paired")

// Config is the shared secret between slk and its browser extension.
type Config struct {
	Port   int    `json:"port"`
	Secret string `json:"secret"`
}

// Load reads a bridge config from path. A missing file is ErrNotPaired.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, ErrNotPaired
		}
		return Config{}, fmt.Errorf("reading browser bridge config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parsing browser bridge config: %w", err)
	}
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save writes cfg owner-only (0600), creating its directory 0700 if needed.
func Save(path string, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating browser bridge directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding browser bridge config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing browser bridge config: %w", err)
	}
	return nil
}

// Ensure loads the config at path, creating a random pairing secret when it
// does not exist yet. created reports whether a new secret was generated.
func Ensure(path string) (cfg Config, created bool, err error) {
	cfg, err = Load(path)
	if err == nil {
		return cfg, false, nil
	}
	if !errors.Is(err, ErrNotPaired) {
		return Config{}, false, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Config{}, false, fmt.Errorf("generating browser bridge secret: %w", err)
	}
	cfg = Config{Port: DefaultPort, Secret: base64.RawURLEncoding.EncodeToString(secret)}
	if err := Save(path, cfg); err != nil {
		return Config{}, false, err
	}
	return cfg, true, nil
}

func (c Config) validate() error {
	if c.Secret == "" {
		return errors.New("browser bridge config has no secret")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("browser bridge config has invalid port %d", c.Port)
	}
	return nil
}
