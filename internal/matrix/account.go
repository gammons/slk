//go:build goolm && sqlite_fts5

package matrix

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/ssss"
	"maunium.net/go/mautrix/id"
)

// DiscoverHomeserver resolves the client API base URL for a user ID via
// .well-known, falling back to https://<server name>.
func DiscoverHomeserver(ctx context.Context, userID id.UserID) (string, error) {
	_, server, err := userID.Parse()
	if err != nil {
		return "", fmt.Errorf("invalid user ID %q (expected @name:server): %w", userID, err)
	}
	if wk, err := mautrix.DiscoverClientAPI(ctx, server); err == nil && wk != nil && wk.Homeserver.BaseURL != "" {
		return wk.Homeserver.BaseURL, nil
	}
	return "https://" + server, nil
}

// Login logs in with a password and registers this device's encryption
// keys.
func (b *Backend) Login(ctx context.Context, homeserverURL string, userID id.UserID, password string) error {
	return b.cli.LoginPassword(ctx, strings.TrimRight(homeserverURL, "/"), string(userID), password)
}

// Verification reports the device's cross-signing state.
func (b *Backend) Verification() jsoncmd.VerificationState {
	return b.cli.VerificationState
}

// ErrStaleSecretStorage means the recovery key unlocked secret storage,
// but the cross-signing keys stored there are not the ones the server
// publishes: the identity was reset without secret storage being
// updated. No recovery key for that storage can verify the device; a
// client that holds the current keys has to save them again (a new
// recovery key), or the identity has to be reset.
var ErrStaleSecretStorage = errors.New("secret storage holds an older cross-signing identity than the server publishes")

// Verify unlocks secret storage with a recovery key (or passphrase),
// imports the cross-signing keys and key backup key, signs this device,
// and starts syncing. When the server refuses the signature because
// the imported keys are stale, the error wraps ErrStaleSecretStorage.
func (b *Backend) Verify(ctx context.Context, recoveryKey string) error {
	err := b.cli.Verify(ctx, strings.TrimSpace(recoveryKey))
	return explainVerifyError(err, func() bool { return b.importedKeysStale(ctx) })
}

// explainVerifyError wraps a refused device signature in
// ErrStaleSecretStorage when stale says the imported keys are why. Any
// other result of a verification is returned as is, without asking.
func explainVerifyError(err error, stale func() bool) error {
	if errors.Is(err, crypto.ErrSignatureUploadFail) && stale() {
		return fmt.Errorf("%w: %w", ErrStaleSecretStorage, err)
	}
	return err
}

// importedKeysStale reports whether the cross-signing keys hicli just
// imported from secret storage differ from the ones the server
// publishes for this account, fetched fresh. On a difference it drops
// the imported private keys, so nothing goes on signing with them; a
// later Verify imports again.
func (b *Backend) importedKeysStale(ctx context.Context) bool {
	mach := b.cli.Crypto
	if mach == nil || mach.CrossSigningKeys == nil {
		return false
	}
	own := mach.Client.UserID
	if _, err := mach.FetchKeys(ctx, []id.UserID{own}, true); err != nil {
		return false
	}
	published, err := mach.GetCrossSigningPublicKeys(ctx, own)
	if err != nil || published == nil {
		return false
	}
	if !identityDiffers(mach.CrossSigningKeys.PublicKeys(), published) {
		return false
	}
	mach.CrossSigningKeys = nil
	return true
}

// identityDiffers reports whether two sets of cross-signing public keys
// name different identities. Only the master and self-signing keys
// matter for signing this device; an unpublished key (empty) is not a
// difference.
func identityDiffers(imported, published *crypto.CrossSigningPublicKeysCache) bool {
	differs := func(a, b id.Ed25519) bool { return a != "" && b != "" && a != b }
	return differs(imported.MasterKey, published.MasterKey) ||
		differs(imported.SelfSigningKey, published.SelfSigningKey)
}

// Bootstrap sets up cross-signing, secret storage and key backup for an
// account that has none, and returns the new recovery key. password
// authorizes publishing the cross-signing keys.
//
// On an account that already has cross-signing this replaces it and the
// key backup, so other devices have to be verified again and message keys
// in the old backup are out of reach. Callers must only offer it when
// Verification().HasSSSS is false, and must say what is lost when
// HasCrossSigning is true.
func (b *Backend) Bootstrap(ctx context.Context, password string) (string, error) {
	key, err := ssss.NewKey("")
	if err != nil {
		return "", err
	}
	recoveryKey := key.RecoveryKey()
	var seeds crypto.CrossSigningSeeds
	for _, k := range []*[]byte{(*[]byte)(&seeds.MasterKey), (*[]byte)(&seeds.SelfSigningKey), (*[]byte)(&seeds.UserSigningKey)} {
		*k = make([]byte, 32)
		if _, err := rand.Read(*k); err != nil {
			return "", err
		}
	}
	if err := b.cli.ResetEncryption(ctx, recoveryKey, nil, seeds, password); err != nil {
		return "", err
	}
	return recoveryKey, nil
}
