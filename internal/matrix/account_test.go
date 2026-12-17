//go:build goolm && sqlite_fts5

package matrix

import (
	"errors"
	"fmt"
	"testing"

	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/id"
)

func TestIdentityDiffers(t *testing.T) {
	keys := func(master, self string) *crypto.CrossSigningPublicKeysCache {
		return &crypto.CrossSigningPublicKeysCache{MasterKey: id.Ed25519(master), SelfSigningKey: id.Ed25519(self), UserSigningKey: "u"}
	}
	for _, tc := range []struct {
		name                string
		imported, published *crypto.CrossSigningPublicKeysCache
		want                bool
	}{
		{"same", keys("m", "s"), keys("m", "s"), false},
		{"self-signing reset", keys("m", "s1"), keys("m", "s2"), true},
		{"whole identity reset", keys("m1", "s1"), keys("m2", "s2"), true},
		{"nothing published", keys("m", "s"), keys("", ""), false},
		{"user-signing ignored", keys("m", "s"), &crypto.CrossSigningPublicKeysCache{MasterKey: "m", SelfSigningKey: "s", UserSigningKey: "other"}, false},
	} {
		if got := identityDiffers(tc.imported, tc.published); got != tc.want {
			t.Errorf("%s: identityDiffers = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The login prompt recognises the stale case through errors.Is, and the
// server's refusal stays in the chain for the log.
func TestStaleSecretStorageWrapsRefusal(t *testing.T) {
	refusal := fmt.Errorf("failed to sign own device: %w", fmt.Errorf("%w: 400", crypto.ErrSignatureUploadFail))
	err := fmt.Errorf("%w: %w", ErrStaleSecretStorage, refusal)
	if !errors.Is(err, ErrStaleSecretStorage) || !errors.Is(err, crypto.ErrSignatureUploadFail) {
		t.Fatalf("chain lost: %v", err)
	}
}
