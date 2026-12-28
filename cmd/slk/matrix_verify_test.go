//go:build goolm && sqlite_fts5

package main

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/gammons/slk/internal/matrix"
)

// Pressing Enter at the setup prompt sets up a new account, but must not
// replace the cross-signing identity another client already published.
func TestMatrixVerifyReplacesIdentityOnlyWhenTold(t *testing.T) {
	const identity = `"master_keys":{"@u:x":{"user_id":"@u:x","usage":["master"],"keys":{"ed25519:%[1]s":"%[1]s"}}},` +
		`"self_signing_keys":{"@u:x":{"user_id":"@u:x","usage":["self_signing"],"keys":{"ed25519:%[2]s":"%[2]s"}}},` +
		`"user_signing_keys":{"@u:x":{"user_id":"@u:x","usage":["user_signing"],"keys":{"ed25519:%[3]s":"%[3]s"}}}`
	existing := fmt.Sprintf(identity, strings.Repeat("A", 43), strings.Repeat("B", 43), strings.Repeat("C", 43))

	for _, tc := range []struct {
		name, keys, answer string
		wantUpload         bool
	}{
		{"new account, Enter", "", "\n", true},
		{"existing identity, Enter", existing, "\n", false},
		{"existing identity, yes", existing, "y\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uploads := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/versions"):
					fmt.Fprint(w, `{"versions":["v1.1","v1.15"]}`)
				case strings.HasSuffix(r.URL.Path, "/login"):
					fmt.Fprint(w, `{"user_id":"@u:x","device_id":"D1","access_token":"t"}`)
				case strings.HasSuffix(r.URL.Path, "/keys/upload"):
					fmt.Fprint(w, `{"one_time_key_counts":{"signed_curve25519":50}}`)
				case strings.HasSuffix(r.URL.Path, "/keys/query"):
					fmt.Fprintf(w, `{%s}`, tc.keys)
				case strings.HasSuffix(r.URL.Path, "/keys/device_signing/upload"):
					// Refused, so the setup stops here: the attempt is what counts.
					uploads++
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"errcode":"M_FORBIDDEN","error":"no"}`)
				default:
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, `{"errcode":"M_NOT_FOUND","error":"none"}`)
				}
			}))
			defer srv.Close()

			b, err := matrix.Open(filepath.Join(t.TempDir(), "matrix.db"), make([]byte, 32), zerolog.Nop())
			if err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			if _, err := b.Load(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := b.Login(t.Context(), srv.URL, "@u:x", "pw"); err != nil {
				t.Fatal(err)
			}
			if got := b.Verification().HasCrossSigning; got != (tc.keys != "") {
				t.Fatalf("HasCrossSigning = %v before the prompt", got)
			}

			p := &matrixPrompter{in: bufio.NewReader(strings.NewReader(tc.answer))}
			err = matrixVerify(t.Context(), b, p, "pw")
			if err == nil {
				t.Fatal("verified although no keys could be published")
			}
			if (uploads > 0) != tc.wantUpload {
				t.Errorf("new identity uploads = %d, want any: %v (err: %v)", uploads, tc.wantUpload, err)
			}
		})
	}
}
