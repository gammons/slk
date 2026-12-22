//go:build goolm && sqlite_fts5

package main

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/gammons/slk/internal/matrix"
)

// A homeserver that advertises the device code flow but refuses to register
// slk as a client must not block a password login it also offers.
func TestMatrixLoginFallsBackToPassword(t *testing.T) {
	for _, tc := range []struct {
		name, flows  string
		wantPassword bool
	}{
		{"password offered", `{"type":"m.login.password"}`, true},
		{"browser only", `{"type":"m.login.token"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registrations := 0
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/versions"):
					fmt.Fprint(w, `{"versions":["v1.1","v1.15"]}`)
				case strings.HasSuffix(r.URL.Path, "/login"):
					fmt.Fprintf(w, `{"flows":[%s]}`, tc.flows)
				case strings.HasSuffix(r.URL.Path, "/auth_metadata"):
					fmt.Fprintf(w, `{"issuer":"%[1]s/","registration_endpoint":"%[1]s/register",`+
						`"device_authorization_endpoint":"%[1]s/device","token_endpoint":"%[1]s/token",`+
						`"grant_types_supported":["urn:ietf:params:oauth:grant-type:device_code"]}`, srv.URL)
				case r.URL.Path == "/register":
					registrations++
					w.WriteHeader(http.StatusUnprocessableEntity)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			b, err := matrix.Open(filepath.Join(t.TempDir(), "matrix.db"), make([]byte, 32), zerolog.Nop())
			if err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			p := &matrixPrompter{in: bufio.NewReader(strings.NewReader("@u:localhost:1\n" + srv.URL + "\n"))}
			out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			// A file as stdin makes reading the password fail even when the test
			// runs in a terminal, so both cases return an error.
			stdin, stdout := os.Stdin, os.Stdout
			os.Stdin, os.Stdout = out, out
			_, err = matrixLogin(t.Context(), b, p)
			os.Stdin, os.Stdout = stdin, stdout
			if err == nil {
				t.Fatal("login succeeded without a password")
			}
			if registrations != 1 {
				t.Fatalf("client registrations = %d, want 1 (err: %v)", registrations, err)
			}
			printed, readErr := os.ReadFile(out.Name())
			if readErr != nil {
				t.Fatal(readErr)
			}
			if asked := strings.Contains(string(printed), "Password: "); asked != tc.wantPassword {
				t.Errorf("asked for password = %v, want %v (err: %v)", asked, tc.wantPassword, err)
			}
			if refused := strings.Contains(err.Error(), "registering with"); refused == tc.wantPassword {
				t.Errorf("returned the registration error = %v, want %v (err: %v)", refused, !tc.wantPassword, err)
			}
		})
	}
}
