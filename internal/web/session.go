package web

import (
	"context"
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
	// refreshFor bounds a refresh, which runs on even when its request is cancelled.
	refreshFor = 10 * time.Second
)

// SweepInterval is how often Sweep deletes expired logins and sessions.
const SweepInterval = time.Minute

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
	queries    *webdb.Queries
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

// NewSessions returns Sessions stored in pool for users of the issuer provider.
func NewSessions(pool *pgxpool.Pool, provider *oidc.Provider, cfg SessionConfig, logger *slog.Logger) (*Sessions, error) {
	block, err := aes.NewCipher(cfg.Key)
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
	if err := provider.Claims(&meta); err != nil {
		return nil, err
	}
	return &Sessions{
		pool: pool, queries: webdb.New(pool), aead: aead,
		oauth: oauth2.Config{
			ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: provider.Endpoint(),
			RedirectURL: cfg.PublicURL + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "profile"},
		},
		idTokens:   provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		endSession: meta.EndSession,
		publicURL:  cfg.PublicURL,
		logger:     logger,
	}, nil
}

// Middleware puts the user of the session cookie in the context, refreshing
// the tokens near their expiry. Without a session the request goes on anonymous.
func (sess *Sessions) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		sessCookie, err := req.Cookie(sessionCookie)
		if err != nil {
			next.ServeHTTP(res, req)
			return
		}
		user, ok, err := sess.user(req, hash(sessCookie.Value))
		switch {
		case err != nil:
			sess.fail(res, req, http.StatusServiceUnavailable, "The login could not be checked. Try again.", err)
		case !ok:
			http.SetCookie(res, sess.cookie(sessionCookie, "", "/", -1))
			next.ServeHTTP(res, req)
		default:
			next.ServeHTTP(res, req.WithContext(auth.WithUser(req.Context(), user)))
		}
	})
}

// user returns the session's user; ok is false when the session is gone or its refresh was refused.
func (sess *Sessions) user(req *http.Request, id []byte) (account auth.User, ok bool, err error) {
	row, err := sess.queries.GetSession(req.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return account, false, nil
	}
	if err != nil {
		return account, false, err
	}
	if time.Until(row.AccessExpiresAt) < refreshBefore {
		if row, ok, err = sess.refresh(req, id); !ok || err != nil {
			return account, false, err
		}
	}
	toks, err := sess.open(id, row.Tokens)
	if err != nil {
		return account, false, err
	}
	return auth.User{ID: row.UserID, Name: row.Username, Token: toks.Access, Roles: realmRoles(toks.Access)}, true, nil
}

// refresh renews the session's tokens under a row lock, so concurrent requests refresh once.
// It outlives a cancelled request: the issuer may already have rotated the
// refresh token, and only the stored answer holds the new one.
func (sess *Sessions) refresh(req *http.Request, id []byte) (row webdb.GatewaySession, ok bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), refreshFor)
	defer cancel()
	err = pgx.BeginFunc(ctx, sess.pool, func(tx pgx.Tx) error {
		queries := sess.queries.WithTx(tx)
		row, err = queries.LockSession(ctx, id)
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
		toks, err := sess.open(id, row.Tokens)
		if err != nil {
			return err
		}
		tok, err := sess.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: toks.Refresh}).Token()
		if refused(err) {
			ok = false
			_, err = queries.DeleteSession(ctx, id)
			return err
		}
		if err != nil {
			return fmt.Errorf("refresh the session: %w", err)
		}
		toks.Access, toks.Refresh = tok.AccessToken, tok.RefreshToken
		if raw, _ := tok.Extra("id_token").(string); raw != "" {
			toks.ID = raw
		}
		row.Tokens, row.AccessExpiresAt, row.ExpiresAt = sess.seal(id, toks), tok.Expiry, sessionEnd(tok)
		return queries.UpdateSession(ctx, webdb.UpdateSessionParams{IDHash: id, Tokens: row.Tokens, AccessExpiresAt: row.AccessExpiresAt, ExpiresAt: row.ExpiresAt})
	})
	return row, ok, err
}

// login starts the authorization-code flow with PKCE; state, nonce and verifier stay in a logins row.
func (sess *Sessions) login(res http.ResponseWriter, req *http.Request) {
	// The issuer returns the browser to PUBLIC_URL; the login cookie must be set on that host.
	if parsed, err := url.Parse(sess.publicURL); err == nil && req.Host != parsed.Host {
		http.Redirect(res, req, sess.publicURL+"/auth/login", http.StatusFound)
		return
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	if err := sess.queries.InsertLogin(req.Context(), webdb.InsertLoginParams{StateHash: hash(state), Nonce: nonce, Verifier: verifier, ExpiresAt: time.Now().Add(loginFor)}); err != nil {
		sess.fail(res, req, http.StatusServiceUnavailable, "The login could not be started. Try again.", err)
		return
	}
	http.SetCookie(res, sess.cookie(loginCookie, state, "/auth/", int(loginFor.Seconds())))
	http.Redirect(res, req, sess.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

// callback ends the flow: it checks the state, trades the code for tokens and starts a session.
func (sess *Sessions) callback(res http.ResponseWriter, req *http.Request) {
	ctx, query := req.Context(), req.URL.Query()
	stateCookie, err := req.Cookie(loginCookie)
	if err != nil || query.Get("state") != stateCookie.Value {
		sess.fail(res, req, http.StatusBadRequest, "This login does not match one started here. Log in again.", nil)
		return
	}
	http.SetCookie(res, sess.cookie(loginCookie, "", "/auth/", -1))
	login, err := sess.queries.TakeLogin(ctx, hash(stateCookie.Value))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		sess.fail(res, req, http.StatusBadRequest, "The login took too long. Log in again.", nil)
		return
	case err != nil:
		sess.fail(res, req, http.StatusServiceUnavailable, "The login could not be finished. Try again.", err)
		return
	case query.Get("error") != "":
		http.Redirect(res, req, "/", http.StatusSeeOther) // cancelled at the issuer
		return
	}
	tok, err := sess.oauth.Exchange(ctx, query.Get("code"), oauth2.VerifierOption(login.Verifier))
	if refused(err) {
		sess.fail(res, req, http.StatusBadRequest, "The login was refused. Log in again.", nil)
		return
	}
	if err != nil {
		sess.fail(res, req, http.StatusServiceUnavailable, "The login service did not answer. Try again.", err)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	idt, err := sess.idTokens.Verify(ctx, rawID)
	var claims struct {
		Name string `json:"preferred_username"`
	}
	if err == nil {
		err = idt.Claims(&claims)
	}
	if err != nil || idt.Nonce != login.Nonce {
		sess.fail(res, req, http.StatusBadRequest, "The login could not be verified. Log in again.", nil)
		return
	}
	sid := rand.Text()
	id := hash(sid)
	err = sess.queries.InsertSession(ctx, webdb.InsertSessionParams{
		IDHash: id, UserID: idt.Subject, Username: claims.Name,
		Tokens: sess.seal(id, tokens{Access: tok.AccessToken, Refresh: tok.RefreshToken, ID: rawID}), AccessExpiresAt: tok.Expiry, ExpiresAt: sessionEnd(tok),
	})
	if err != nil {
		sess.fail(res, req, http.StatusServiceUnavailable, "The login could not be finished. Try again.", err)
		return
	}
	http.SetCookie(res, sess.cookie(sessionCookie, sid, "/", 0))
	http.Redirect(res, req, "/", http.StatusSeeOther)
}

// logout deletes the session, then sends htmx on to the issuer's end-session
// page. A plain form post goes home instead: the CSP's form-action keeps it on this site.
func (sess *Sessions) logout(res http.ResponseWriter, req *http.Request) {
	next := sess.publicURL + "/"
	if sessCookie, err := req.Cookie(sessionCookie); err == nil {
		id := hash(sessCookie.Value)
		row, err := sess.queries.DeleteSession(req.Context(), id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			sess.fail(res, req, http.StatusServiceUnavailable, "The logout could not be finished. Try again.", err)
			return
		}
		if toks, err := sess.open(id, row.Tokens); err == nil && sess.endSession != "" {
			next = sess.endSession + "?" + url.Values{"client_id": {sess.oauth.ClientID}, "id_token_hint": {toks.ID}, "post_logout_redirect_uri": {next}}.Encode()
		}
	}
	http.SetCookie(res, sess.cookie(sessionCookie, "", "/", -1))
	if req.Header.Get("HX-Request") == "true" {
		res.Header().Set("HX-Redirect", next)
		res.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(res, req, "/", http.StatusSeeOther)
}

// DeleteUserSessions ends every web session of userID, on any browser.
func (sess *Sessions) DeleteUserSessions(ctx context.Context, userID string) error {
	return sess.queries.DeleteUserSessions(ctx, userID)
}

func (sess *Sessions) cookie(name, value, path string, maxAge int) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure only over https, so the local http demo can log in
		Name: name, Value: value, Path: path, MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(sess.publicURL, "https:"), SameSite: http.SameSiteLaxMode,
	}
}

// fail logs err, when there is one, and answers with a problem.
func (sess *Sessions) fail(res http.ResponseWriter, req *http.Request, status int, msg string, err error) {
	if err != nil {
		sess.logger.ErrorContext(req.Context(), "request failed", logging.KeyError, err.Error(), "route", req.Pattern)
	}
	problem.Write(res, req, status, msg)
}

// seal encrypts toks, bound to the session's id hash.
func (sess *Sessions) seal(id []byte, toks tokens) []byte {
	buf, _ := json.Marshal(toks)             // three strings cannot fail
	return sess.aead.Seal(nil, nil, buf, id) //nolint:gosec // NewGCMWithRandomNonce makes the nonce
}

func (sess *Sessions) open(id, sealed []byte) (toks tokens, err error) {
	buf, err := sess.aead.Open(nil, nil, sealed, id)
	if err == nil {
		err = json.Unmarshal(buf, &toks)
	}
	return toks, err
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
func hash(val string) []byte {
	digest := sha256.Sum256([]byte(val))
	return digest[:]
}

// Sweep deletes expired logins and sessions at once and then every interval
// until ctx is done, so rows from logins never finished do not wait for the
// next one to start.
func (sess *Sessions) Sweep(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := sess.queries.DeleteExpired(ctx); err != nil && ctx.Err() == nil {
			sess.logger.ErrorContext(ctx, "sweeping expired logins and sessions failed; retrying at the next run", logging.KeyError, err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
