package browserbridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxCookieLen bounds the cookie the listener accepts; a Slack `d` cookie
	// is a few hundred bytes.
	MaxCookieLen = 8192
	// MaxTokenLen bounds each xoxc token the listener accepts.
	MaxTokenLen = 4096
	// MaxTokens bounds how many workspace tokens one session may carry.
	MaxTokens = 100
	// MaxSessionBody bounds the whole JSON POST body.
	MaxSessionBody = 1 << 20
)

// Session is the Slack browser session the extension hands to slk: the `d`
// cookie plus the xoxc tokens Slack's web client keeps in localStorage
// (localConfig_v2). Modern Slack no longer embeds the token in workspace page
// HTML, so the browser's own client is the source of both credentials.
type Session struct {
	Cookie string
	Tokens map[string]string
}

// Server is a short-lived loopback listener that receives Slack sessions from
// the paired browser extension.
type Server struct {
	secret   string
	httpSrv  *http.Server
	ln       net.Listener
	sessions chan Session
	once     sync.Once
}

// Listen binds a bridge listener on 127.0.0.1 at port. It only listens while
// slk is waiting for a sign-in/renewal; call Close when done.
func Listen(port int, secret string) (*Server, error) {
	if secret == "" {
		return nil, errors.New("browser bridge: empty secret")
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("browser bridge: invalid port %d", port)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("browser bridge: listening on 127.0.0.1:%d: %w", port, err)
	}
	s := &Server{
		secret:   secret,
		ln:       ln,
		sessions: make(chan Session, 1),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", s.handleHello)
	mux.HandleFunc("/session", s.handleSession)
	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	go func() { _ = s.httpSrv.Serve(ln) }()
	return s, nil
}

// Addr is the listener address, e.g. "127.0.0.1:38917".
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Sessions receives browser sessions, newest only.
func (s *Server) Sessions() <-chan Session { return s.sessions }

// Close stops the listener. Safe to call more than once.
func (s *Server) Close() error {
	var err error
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = s.httpSrv.Shutdown(ctx)
		if err != nil {
			_ = s.httpSrv.Close()
		}
	})
	return err
}

func cookieHeader(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	// Chrome's Local Network Access preflight asks for this before a request
	// from an extension to loopback; harmless where it is not needed.
	w.Header().Set("Access-Control-Allow-Private-Network", "true")
	w.Header().Set("Cache-Control", "no-store")
}

func (s *Server) handleHello(w http.ResponseWriter, r *http.Request) {
	cookieHeader(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nonce := r.URL.Query().Get("nonce")
	if nonce == "" || len(nonce) > 256 || strings.ContainsAny(nonce, "\r\n") {
		http.Error(w, "bad nonce", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, serverProof(s.secret, nonce))
}

type sessionPost struct {
	Cookie string            `json:"cookie"`
	Tokens map[string]string `json:"tokens"`
	Nonce  string            `json:"nonce"`
	Proof  string            `json:"proof"`
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	cookieHeader(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var p sessionPost
	dec := json.NewDecoder(io.LimitReader(r.Body, MaxSessionBody))
	if err := dec.Decode(&p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if p.Nonce == "" || len(p.Nonce) > 256 || strings.ContainsAny(p.Nonce, "\r\n") {
		http.Error(w, "bad nonce", http.StatusBadRequest)
		return
	}
	if !validCookie(p.Cookie) {
		http.Error(w, "not a Slack d cookie", http.StatusBadRequest)
		return
	}
	if !validTokens(p.Tokens) {
		http.Error(w, "bad workspace tokens", http.StatusBadRequest)
		return
	}
	want := sessionProof(s.secret, p.Nonce, p.Cookie, p.Tokens)
	if !hmac.Equal([]byte(p.Proof), []byte(want)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.deliver(Session{Cookie: p.Cookie, Tokens: cloneTokens(p.Tokens)})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok")
}

func validCookie(c string) bool {
	if !strings.HasPrefix(c, "xoxd-") || len(c) > MaxCookieLen || len(c) <= len("xoxd-") {
		return false
	}
	for _, r := range c {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func validTeamID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func validToken(tok string) bool {
	const prefix = "xoxc-"
	if !strings.HasPrefix(tok, prefix) || len(tok) <= len(prefix) || len(tok) > MaxTokenLen {
		return false
	}
	for _, r := range tok[len(prefix):] {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func validTokens(tokens map[string]string) bool {
	if len(tokens) > MaxTokens {
		return false
	}
	for id, tok := range tokens {
		if !validTeamID(id) || !validToken(tok) {
			return false
		}
	}
	return true
}

func cloneTokens(tokens map[string]string) map[string]string {
	if len(tokens) == 0 {
		return nil
	}
	out := make(map[string]string, len(tokens))
	for id, tok := range tokens {
		out[id] = tok
	}
	return out
}

// deliver keeps only the newest session; intermediate stale values are not
// useful once a newer one has arrived.
func (s *Server) deliver(session Session) {
	for {
		select {
		case s.sessions <- session:
			return
		default:
			select {
			case <-s.sessions:
			default:
			}
		}
	}
}

func sign(secret, message string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, message)
	return hex.EncodeToString(mac.Sum(nil))
}

func serverProof(secret, nonce string) string {
	return sign(secret, "slk-bridge-server:"+nonce)
}

// sessionProofMessage binds the nonce, cookie and workspace token map. Token
// keys are sorted so both sides sign the same bytes regardless of JSON map
// order; team IDs are restricted to [A-Za-z0-9_-] and tokens to
// `xoxc-[A-Za-z0-9_-]+`, so newlines and `=` cannot make two maps collide.
func sessionProofMessage(nonce, cookie string, tokens map[string]string) string {
	var b strings.Builder
	b.WriteString("slk-bridge-session:")
	b.WriteString(nonce)
	b.WriteString("\n")
	b.WriteString(cookie)
	keys := make([]string, 0, len(tokens))
	for id := range tokens {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		b.WriteString("\n")
		b.WriteString(id)
		b.WriteString("=")
		b.WriteString(tokens[id])
	}
	return b.String()
}

func sessionProof(secret, nonce, cookie string, tokens map[string]string) string {
	return sign(secret, sessionProofMessage(nonce, cookie, tokens))
}

// Proof helpers exported for the extension's counterpart tests and tools.
// ServerProof is the value the extension checks before sending a session;
// SessionProof is what it signs with the shared secret.
func ServerProof(secret, nonce string) string { return serverProof(secret, nonce) }
func SessionProof(secret, nonce, cookie string, tokens map[string]string) string {
	return sessionProof(secret, nonce, cookie, tokens)
}
