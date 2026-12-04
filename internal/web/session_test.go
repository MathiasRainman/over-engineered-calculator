package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/pgtest"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/postgres"
)

const publicURL = "http://gateway.test"

// jwtStart is how every signed token begins: the base64 of `{"alg":`.
const jwtStart = "eyJhbGciOi"

type sessionHarness struct {
	t    *testing.T
	s    *Sessions
	iss  *authtest.Issuer
	pool *pgxpool.Pool
}

func newSessions(t *testing.T) *sessionHarness {
	t.Helper()
	ctx, logger := context.Background(), slog.New(slog.DiscardHandler)
	pool, err := postgres.Open(ctx, pgtest.NewDatabase(t), logger, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := postgres.Migrate(ctx, pool, Migrations(), Schema, logger); err != nil {
		t.Fatal(err)
	}
	iss := authtest.Start(t)
	p, err := auth.Provider(ctx, iss.Config())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSessions(pool, p, SessionConfig{ClientID: "calculator-web", ClientSecret: "secret", Key: make([]byte, 32), PublicURL: publicURL}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return &sessionHarness{t: t, s: s, iss: iss, pool: pool}
}

func (h *sessionHarness) serve(f http.HandlerFunc, method, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if !strings.HasPrefix(target, "http") {
		r.Host = "gateway.test"
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f(w, r)
	return w
}

func cookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// login runs the whole flow and returns the session cookie.
func (h *sessionHarness) login() *http.Cookie {
	h.t.Helper()
	w := h.serve(h.s.login, "GET", "/auth/login")
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusFound || loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("nonce") == "" {
		h.t.Fatalf("login: %d %s", w.Code, loc)
	}
	lc := cookie(w, loginCookie)
	if lc == nil || lc.Path != "/auth/" || !lc.HttpOnly || lc.SameSite != http.SameSiteLaxMode {
		h.t.Fatalf("login cookie %+v", lc)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(loc.String())
	if err != nil {
		h.t.Fatal(err)
	}
	_ = resp.Body.Close()
	back := resp.Header.Get("Location")
	if !strings.HasPrefix(back, publicURL+"/auth/callback?") {
		h.t.Fatalf("issuer sent the browser to %q", back)
	}
	w = h.serve(h.s.callback, "GET", back, lc)
	sc := cookie(w, sessionCookie)
	if w.Code != http.StatusSeeOther || sc == nil || !sc.HttpOnly || sc.Secure {
		h.t.Fatalf("callback: %d %s, cookie %+v", w.Code, w.Body, sc)
	}
	return sc
}

// user serves a request with c through the middleware and returns its status and user.
func (h *sessionHarness) user(c *http.Cookie) (int, *auth.User) {
	var got *auth.User
	mw := h.s.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if u, ok := auth.UserFrom(r.Context()); ok {
			got = &u
		}
	}))
	return h.serve(mw.ServeHTTP, "GET", "/", c).Code, got
}

func (h *sessionHarness) rows() int {
	var n int
	if err := h.pool.QueryRow(context.Background(), "SELECT count(*) FROM gateway.sessions").Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func TestLoginAndLogout(t *testing.T) {
	h := newSessions(t)
	c := h.login()
	if code, u := h.user(c); code != 200 || u == nil || u.ID != "user-1" || u.Name != "demo" {
		t.Fatalf("user %d %+v", code, u)
	}
	if _, u := h.user(h.s.cookie(sessionCookie, "guess", "/", 0)); u != nil {
		t.Errorf("an unknown cookie logged in as %+v", u)
	}
	// The row holds neither the cookie value nor a token in the clear.
	var id, sealed []byte
	if err := h.pool.QueryRow(context.Background(), "SELECT id_hash, tokens FROM gateway.sessions").Scan(&id, &sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(id), c.Value) || strings.Contains(string(sealed), jwtStart) {
		t.Error("the row leaks the cookie or a token")
	}

	r := httptest.NewRequest("POST", "/auth/logout", nil)
	r.AddCookie(c)
	r.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	h.s.logout(w, r)
	next, _ := url.Parse(w.Header().Get("HX-Redirect"))
	if w.Code != 204 || !strings.HasSuffix(next.Path, "/logout") || next.Query().Get("id_token_hint") == "" || next.Query().Get("post_logout_redirect_uri") != publicURL+"/" {
		t.Fatalf("logout: %d %s", w.Code, next)
	}
	if h.rows() != 0 || cookie(w, sessionCookie).MaxAge >= 0 {
		t.Error("logout left the session")
	}
	if w := h.serve(h.s.logout, "POST", "/auth/logout"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("plain logout: %d %v", w.Code, w.Header())
	}
}

func TestCallbackRefusesAStrangeState(t *testing.T) {
	h := newSessions(t)
	w := h.serve(h.s.login, "GET", "/auth/login")
	lc := cookie(w, loginCookie)
	for name, target := range map[string]string{
		"other state": "/auth/callback?code=x&state=other",
		"no state":    "/auth/callback?code=x",
	} {
		if w := h.serve(h.s.callback, "GET", target, lc); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := h.serve(h.s.callback, "GET", "/auth/callback?code=x&state="+lc.Value); w.Code != 400 {
		t.Errorf("no cookie: %d", w.Code)
	}
}

func TestSessionExpires(t *testing.T) {
	h := newSessions(t)
	c := h.login()
	if _, err := h.pool.Exec(context.Background(), "UPDATE gateway.sessions SET expires_at = now() - interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if code, u := h.user(c); code != 200 || u != nil {
		t.Fatalf("expired session: %d %+v", code, u)
	}
}

func TestRefresh(t *testing.T) {
	h := newSessions(t)
	h.iss.AccessTTL = 10 * time.Second // below refreshBefore, so every request refreshes
	c := h.login()
	_, before := h.user(c)
	_, after := h.user(c)
	if h.iss.Refreshes != 2 || before == nil || after == nil || before.Token == after.Token || after.Name != "demo" {
		t.Fatalf("refreshes %d, users %+v %+v", h.iss.Refreshes, before, after)
	}
}

func TestRefreshRefused(t *testing.T) {
	h := newSessions(t)
	h.iss.AccessTTL = 10 * time.Second
	h.iss.RefuseRefresh = true
	c := h.login()
	if code, u := h.user(c); code != 200 || u != nil || h.rows() != 0 {
		t.Fatalf("refused refresh: %d %+v, %d rows", code, u, h.rows())
	}
}

func TestRefreshUnreachable(t *testing.T) {
	h := newSessions(t)
	h.iss.AccessTTL = 10 * time.Second
	c := h.login()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	h.s.oauth.Endpoint.TokenURL = gone.URL
	code, u := h.user(c)
	if code != 503 || u != nil || h.rows() != 1 {
		t.Fatalf("issuer down: %d %+v, %d rows", code, u, h.rows())
	}
}

func TestSealIsBoundToTheSession(t *testing.T) {
	block, _ := aes.NewCipher(make([]byte, 32))
	s := &Sessions{aead: must(cipher.NewGCMWithRandomNonce(block))}
	sealed := s.seal([]byte("a"), tokens{Access: "x"})
	if _, err := s.open([]byte("b"), sealed); err == nil {
		t.Error("tokens opened under another session's id")
	}
	if got, err := s.open([]byte("a"), sealed); err != nil || got.Access != "x" {
		t.Errorf("open: %+v %v", got, err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestLoginMovesToThePublicHost(t *testing.T) {
	h := newSessions(t)
	w := h.serve(h.s.login, "GET", "http://127.0.0.1:8080/auth/login")
	if w.Code != http.StatusFound || w.Header().Get("Location") != publicURL+"/auth/login" || cookie(w, loginCookie) != nil {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("Location"))
	}
}
