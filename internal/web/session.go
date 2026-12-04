package web

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
	"github.com/MathiasRainman/over-engineered-calculator/internal/web/webdb"
)

const (
	sessionCookie = "session"
	loginCookie   = "login"
	loginFor      = 10 * time.Minute
	// refreshBefore is how long before its expiry an access token is refreshed.
	refreshBefore = 30 * time.Second
	// sessionIdle is the session's lifetime when the issuer does not send refresh_expires_in.
	sessionIdle = 30 * time.Minute
)

// SessionConfig is the login client: who the gateway is to the issuer and where browsers reach it.
type SessionConfig struct {
	ClientID     string
	ClientSecret string // never logged
	Key          []byte // 32 bytes; seals the tokens with AES-256-GCM
	PublicURL    string
}

// Sessions logs users in at the issuer and keeps their sessions in schema gateway (ADR 0007).
type Sessions struct {
	pool       *pgxpool.Pool
	q          *webdb.Queries
	aead       cipher.AEAD
	oauth      oauth2.Config
	idTokens   *oidc.IDTokenVerifier
	endSession string
	publicURL  string
	logger     *slog.Logger
}

// tokens is what a session row seals.
type tokens struct {
	Access, Refresh, ID string
}

// NewSessions returns Sessions stored in pool for users of the issuer p.
func NewSessions(pool *pgxpool.Pool, p *oidc.Provider, c SessionConfig, logger *slog.Logger) (*Sessions, error) {
	block, err := aes.NewCipher(c.Key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&meta); err != nil {
		return nil, err
	}
	return &Sessions{
		pool: pool, q: webdb.New(pool), aead: aead,
		oauth: oauth2.Config{
			ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: p.Endpoint(),
			RedirectURL: c.PublicURL + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "profile"},
		},
		idTokens:   p.Verifier(&oidc.Config{ClientID: c.ClientID}),
		endSession: meta.EndSession,
		publicURL:  c.PublicURL,
		logger:     logger,
	}, nil
}

// Middleware puts the user of the session cookie in the context, refreshing
// the tokens near their expiry. Without a session the request goes on anonymous.
func (s *Sessions) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		u, ok, err := s.user(r, hash(c.Value))
		switch {
		case err != nil:
			s.fail(w, r, http.StatusServiceUnavailable, "The login could not be checked. Try again.", err)
		case !ok:
			http.SetCookie(w, s.cookie(sessionCookie, "", "/", -1))
			next.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), u)))
		}
	})
}

// user returns the session's user; ok is false when the session is gone or its refresh was refused.
func (s *Sessions) user(r *http.Request, id []byte) (u auth.User, ok bool, err error) {
	row, err := s.q.GetSession(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, false, nil
	}
	if err != nil {
		return u, false, err
	}
	if time.Until(row.AccessExpiresAt) < refreshBefore {
		if row, ok, err = s.refresh(r, id); !ok || err != nil {
			return u, false, err
		}
	}
	t, err := s.open(id, row.Tokens)
	if err != nil {
		return u, false, err
	}
	return auth.User{ID: row.UserID, Name: row.Username, Token: t.Access, Roles: realmRoles(t.Access)}, true, nil
}

// refresh renews the session's tokens under a row lock, so concurrent requests refresh once.
func (s *Sessions) refresh(r *http.Request, id []byte) (row webdb.GatewaySession, ok bool, err error) {
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		row, err = q.LockSession(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ok = true
		if time.Until(row.AccessExpiresAt) >= refreshBefore {
			return nil // another request refreshed it
		}
		t, err := s.open(id, row.Tokens)
		if err != nil {
			return err
		}
		tok, err := s.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: t.Refresh}).Token()
		if refused(err) {
			ok = false
			_, err = q.DeleteSession(ctx, id)
			return err
		}
		if err != nil {
			return fmt.Errorf("refresh the session: %w", err)
		}
		t.Access, t.Refresh = tok.AccessToken, tok.RefreshToken
		if raw, _ := tok.Extra("id_token").(string); raw != "" {
			t.ID = raw
		}
		row.Tokens, row.AccessExpiresAt, row.ExpiresAt = s.seal(id, t), tok.Expiry, sessionEnd(tok)
		return q.UpdateSession(ctx, webdb.UpdateSessionParams{IDHash: id, Tokens: row.Tokens, AccessExpiresAt: row.AccessExpiresAt, ExpiresAt: row.ExpiresAt})
	})
	return row, ok, err
}

// login starts the authorization-code flow with PKCE; state, nonce and verifier stay in a logins row.
func (s *Sessions) login(w http.ResponseWriter, r *http.Request) {
	// The issuer returns the browser to PUBLIC_URL; the login cookie must be set on that host.
	if u, err := url.Parse(s.publicURL); err == nil && r.Host != u.Host {
		http.Redirect(w, r, s.publicURL+"/auth/login", http.StatusFound)
		return
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	err := s.q.DeleteExpired(r.Context())
	if err == nil {
		err = s.q.InsertLogin(r.Context(), webdb.InsertLoginParams{StateHash: hash(state), Nonce: nonce, Verifier: verifier, ExpiresAt: time.Now().Add(loginFor)})
	}
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "The login could not be started. Try again.", err)
		return
	}
	http.SetCookie(w, s.cookie(loginCookie, state, "/auth/", int(loginFor.Seconds())))
	http.Redirect(w, r, s.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

// callback ends the flow: it checks the state, trades the code for tokens and starts a session.
func (s *Sessions) callback(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	c, err := r.Cookie(loginCookie)
	if err != nil || q.Get("state") != c.Value {
		s.fail(w, r, http.StatusBadRequest, "This login does not match one started here. Log in again.", nil)
		return
	}
	http.SetCookie(w, s.cookie(loginCookie, "", "/auth/", -1))
	l, err := s.q.TakeLogin(ctx, hash(c.Value))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		s.fail(w, r, http.StatusBadRequest, "The login took too long. Log in again.", nil)
		return
	case err != nil:
		s.fail(w, r, http.StatusServiceUnavailable, "The login could not be finished. Try again.", err)
		return
	case q.Get("error") != "":
		http.Redirect(w, r, "/", http.StatusSeeOther) // cancelled at the issuer
		return
	}
	tok, err := s.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(l.Verifier))
	if refused(err) {
		s.fail(w, r, http.StatusBadRequest, "The login was refused. Log in again.", nil)
		return
	}
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "The login service did not answer. Try again.", err)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	idt, err := s.idTokens.Verify(ctx, rawID)
	var claims struct {
		Name string `json:"preferred_username"`
	}
	if err == nil {
		err = idt.Claims(&claims)
	}
	if err != nil || idt.Nonce != l.Nonce {
		s.fail(w, r, http.StatusBadRequest, "The login could not be verified. Log in again.", nil)
		return
	}
	sid := rand.Text()
	id := hash(sid)
	err = s.q.InsertSession(ctx, webdb.InsertSessionParams{
		IDHash: id, UserID: idt.Subject, Username: claims.Name,
		Tokens: s.seal(id, tokens{Access: tok.AccessToken, Refresh: tok.RefreshToken, ID: rawID}), AccessExpiresAt: tok.Expiry, ExpiresAt: sessionEnd(tok),
	})
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "The login could not be finished. Try again.", err)
		return
	}
	http.SetCookie(w, s.cookie(sessionCookie, sid, "/", 0))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// logout deletes the session, then sends htmx on to the issuer's end-session
// page. A plain form post goes home instead: the CSP's form-action keeps it on this site.
func (s *Sessions) logout(w http.ResponseWriter, r *http.Request) {
	next := s.publicURL + "/"
	if c, err := r.Cookie(sessionCookie); err == nil {
		id := hash(c.Value)
		row, err := s.q.DeleteSession(r.Context(), id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			s.fail(w, r, http.StatusServiceUnavailable, "The logout could not be finished. Try again.", err)
			return
		}
		if t, err := s.open(id, row.Tokens); err == nil && s.endSession != "" {
			next = s.endSession + "?" + url.Values{"client_id": {s.oauth.ClientID}, "id_token_hint": {t.ID}, "post_logout_redirect_uri": {next}}.Encode()
		}
	}
	http.SetCookie(w, s.cookie(sessionCookie, "", "/", -1))
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", next)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Sessions) cookie(name, value, path string, maxAge int) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure only over https, so the local http demo can log in
		Name: name, Value: value, Path: path, MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(s.publicURL, "https:"), SameSite: http.SameSiteLaxMode,
	}
}

// fail logs err, when there is one, and answers with a problem.
func (s *Sessions) fail(w http.ResponseWriter, r *http.Request, status int, msg string, err error) {
	if err != nil {
		s.logger.ErrorContext(r.Context(), "request failed", logging.KeyError, err.Error(), "route", r.Pattern)
	}
	problem.Write(w, r, status, msg)
}

// seal encrypts t, bound to the session's id hash.
func (s *Sessions) seal(id []byte, t tokens) []byte {
	b, _ := json.Marshal(t)             // three strings cannot fail
	return s.aead.Seal(nil, nil, b, id) //nolint:gosec // NewGCMWithRandomNonce makes the nonce
}

func (s *Sessions) open(id, sealed []byte) (t tokens, err error) {
	b, err := s.aead.Open(nil, nil, sealed, id)
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	return t, err
}

// refused reports whether the issuer answered and said no, rather than failing to answer.
func refused(err error) bool {
	re, ok := errors.AsType[*oauth2.RetrieveError](err)
	return ok && re.Response.StatusCode < http.StatusInternalServerError
}

// sessionEnd is when the refresh token, and so the session, expires.
func sessionEnd(tok *oauth2.Token) time.Time {
	if secs, ok := tok.Extra("refresh_expires_in").(float64); ok && secs > 0 {
		return time.Now().Add(time.Duration(secs) * time.Second)
	}
	return time.Now().Add(sessionIdle)
}

// hash is how a cookie value is stored, so a leaked table holds no live cookie.
func hash(v string) []byte {
	h := sha256.Sum256([]byte(v))
	return h[:]
}
