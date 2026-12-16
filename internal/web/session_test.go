package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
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
	test *testing.T
	sess *Sessions
	iss  *authtest.Issuer
	pool *pgxpool.Pool
}

func newSessions(test *testing.T) *sessionHarness {
	test.Helper()
	ctx, logger := context.Background(), slog.New(slog.DiscardHandler)
	pool, err := postgres.Open(ctx, pgtest.NewDatabase(test), logger, time.Second)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(pool.Close)
	if err := postgres.Migrate(ctx, pool, Migrations(), Schema, logger); err != nil {
		test.Fatal(err)
	}
	iss := authtest.Start(test)
	provider, err := auth.Provider(ctx, iss.Config())
	if err != nil {
		test.Fatal(err)
	}
	sess, err := NewSessions(pool, provider, SessionConfig{ClientID: "calculator-web", ClientSecret: "secret", Key: make([]byte, 32), PublicURL: publicURL}, logger)
	if err != nil {
		test.Fatal(err)
	}
	return &sessionHarness{test: test, sess: sess, iss: iss, pool: pool}
}

func (harness *sessionHarness) serve(handler http.HandlerFunc, method, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if !strings.HasPrefix(target, "http") {
		req.Host = "gateway.test"
	}
	for _, sessCookie := range cookies {
		req.AddCookie(sessCookie)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func cookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, sessCookie := range rec.Result().Cookies() {
		if sessCookie.Name == name {
			return sessCookie
		}
	}
	return nil
}

// login runs the whole flow and returns the session cookie.
func (harness *sessionHarness) login() *http.Cookie {
	harness.test.Helper()
	rec := harness.serve(harness.sess.login, "GET", "/auth/login")
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("nonce") == "" {
		harness.test.Fatalf("login: %d %s", rec.Code, loc)
	}
	lc := cookie(rec, loginCookie)
	if lc == nil || lc.Path != "/auth/" || !lc.HttpOnly || lc.SameSite != http.SameSiteLaxMode {
		harness.test.Fatalf("login cookie %+v", lc)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(loc.String())
	if err != nil {
		harness.test.Fatal(err)
	}
	_ = resp.Body.Close()
	back := resp.Header.Get("Location")
	if !strings.HasPrefix(back, publicURL+"/auth/callback?") {
		harness.test.Fatalf("issuer sent the browser to %q", back)
	}
	rec = harness.serve(harness.sess.callback, "GET", back, lc)
	sc := cookie(rec, sessionCookie)
	if rec.Code != http.StatusSeeOther || sc == nil || !sc.HttpOnly || sc.Secure {
		harness.test.Fatalf("callback: %d %s, cookie %+v", rec.Code, rec.Body, sc)
	}
	return sc
}

// user serves a request with sessCookie through the middleware and returns its status and user.
func (harness *sessionHarness) user(sessCookie *http.Cookie) (int, *auth.User) {
	var got *auth.User
	mw := harness.sess.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if account, ok := auth.UserFrom(req.Context()); ok {
			got = &account
		}
	}))
	return harness.serve(mw.ServeHTTP, "GET", "/", sessCookie).Code, got
}

func (harness *sessionHarness) rows() int {
	var count int
	if err := harness.pool.QueryRow(context.Background(), "SELECT count(*) FROM gateway.sessions").Scan(&count); err != nil {
		harness.test.Fatal(err)
	}
	return count
}

func TestLoginAndLogout(test *testing.T) {
	harness := newSessions(test)
	sessCookie := harness.login()
	if code, user := harness.user(sessCookie); code != 200 || user == nil || user.ID != "user-1" || user.Name != "demo" {
		test.Fatalf("user %d %+v", code, user)
	}
	if _, user := harness.user(harness.sess.cookie(sessionCookie, "guess", "/", 0)); user != nil {
		test.Errorf("an unknown cookie logged in as %+v", user)
	}
	// The row holds neither the cookie value nor a token in the clear.
	var id, sealed []byte
	if err := harness.pool.QueryRow(context.Background(), "SELECT id_hash, tokens FROM gateway.sessions").Scan(&id, &sealed); err != nil {
		test.Fatal(err)
	}
	if strings.Contains(string(id), sessCookie.Value) || strings.Contains(string(sealed), jwtStart) {
		test.Error("the row leaks the cookie or a token")
	}

	req := httptest.NewRequest("POST", "/auth/logout", nil)
	req.AddCookie(sessCookie)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	harness.sess.logout(rec, req)
	next, _ := url.Parse(rec.Header().Get("HX-Redirect"))
	if rec.Code != 204 || !strings.HasSuffix(next.Path, "/logout") || next.Query().Get("id_token_hint") == "" || next.Query().Get("post_logout_redirect_uri") != publicURL+"/" {
		test.Fatalf("logout: %d %s", rec.Code, next)
	}
	if harness.rows() != 0 || cookie(rec, sessionCookie).MaxAge >= 0 {
		test.Error("logout left the session")
	}
	if rec := harness.serve(harness.sess.logout, "POST", "/auth/logout"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		test.Errorf("plain logout: %d %v", rec.Code, rec.Header())
	}
}

func TestCallbackRefusesAStrangeState(test *testing.T) {
	harness := newSessions(test)
	rec := harness.serve(harness.sess.login, "GET", "/auth/login")
	lc := cookie(rec, loginCookie)
	for name, target := range map[string]string{
		"other state": "/auth/callback?code=x&state=other",
		"no state":    "/auth/callback?code=x",
	} {
		if rec := harness.serve(harness.sess.callback, "GET", target, lc); rec.Code != 400 {
			test.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := harness.serve(harness.sess.callback, "GET", "/auth/callback?code=x&state="+lc.Value); rec.Code != 400 {
		test.Errorf("no cookie: %d", rec.Code)
	}
}

func TestSessionExpires(test *testing.T) {
	harness := newSessions(test)
	sessCookie := harness.login()
	if _, err := harness.pool.Exec(context.Background(), "UPDATE gateway.sessions SET expires_at = now() - interval '1 second'"); err != nil {
		test.Fatal(err)
	}
	if code, user := harness.user(sessCookie); code != 200 || user != nil {
		test.Fatalf("expired session: %d %+v", code, user)
	}
}

func TestRefresh(test *testing.T) {
	harness := newSessions(test)
	harness.iss.AccessTTL = 10 * time.Second // below refreshBefore, so every request refreshes
	sessCookie := harness.login()
	_, before := harness.user(sessCookie)
	_, after := harness.user(sessCookie)
	if harness.iss.Refreshes != 2 || before == nil || after == nil || before.Token == after.Token || after.Name != "demo" {
		test.Fatalf("refreshes %d, users %+v %+v", harness.iss.Refreshes, before, after)
	}
}

// A request cancelled while the issuer answers still stores the new tokens:
// the issuer may have rotated the refresh token already.
func TestRefreshOutlivesCancelledRequest(test *testing.T) {
	harness := newSessions(test)
	harness.iss.AccessTTL = 10 * time.Second
	sessCookie := harness.login()
	sealed := func() []byte {
		var tokens []byte
		if err := harness.pool.QueryRow(context.Background(), "SELECT tokens FROM gateway.sessions").Scan(&tokens); err != nil {
			test.Fatal(err)
		}
		return tokens
	}
	before := sealed()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := must(url.Parse(harness.sess.oauth.Endpoint.TokenURL))
	forward := &httputil.ReverseProxy{Rewrite: func(out *httputil.ProxyRequest) { out.Out.URL, out.Out.Host = target, target.Host }}
	cancelling := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		cancel() // the browser goes away while the issuer answers
		forward.ServeHTTP(res, req)
	}))
	defer cancelling.Close()
	harness.sess.oauth.Endpoint.TokenURL = cancelling.URL

	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	req.AddCookie(sessCookie)
	harness.sess.Middleware(http.NotFoundHandler()).ServeHTTP(httptest.NewRecorder(), req)
	if harness.iss.Refreshes != 1 || string(sealed()) == string(before) {
		test.Fatalf("refreshes %d, tokens stored: %v", harness.iss.Refreshes, string(sealed()) != string(before))
	}
}

func TestRefreshRefused(test *testing.T) {
	harness := newSessions(test)
	harness.iss.AccessTTL = 10 * time.Second
	harness.iss.RefuseRefresh = true
	sessCookie := harness.login()
	if code, user := harness.user(sessCookie); code != 200 || user != nil || harness.rows() != 0 {
		test.Fatalf("refused refresh: %d %+v, %d rows", code, user, harness.rows())
	}
}

func TestRefreshUnreachable(test *testing.T) {
	harness := newSessions(test)
	harness.iss.AccessTTL = 10 * time.Second
	sessCookie := harness.login()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	harness.sess.oauth.Endpoint.TokenURL = gone.URL
	code, user := harness.user(sessCookie)
	if code != 503 || user != nil || harness.rows() != 1 {
		test.Fatalf("issuer down: %d %+v, %d rows", code, user, harness.rows())
	}
}

func TestSealIsBoundToTheSession(test *testing.T) {
	block, _ := aes.NewCipher(make([]byte, 32))
	sess := &Sessions{aead: must(cipher.NewGCMWithRandomNonce(block))}
	sealed := sess.seal([]byte("a"), tokens{Access: "x"})
	if _, err := sess.open([]byte("b"), sealed); err == nil {
		test.Error("tokens opened under another session's id")
	}
	if got, err := sess.open([]byte("a"), sealed); err != nil || got.Access != "x" {
		test.Errorf("open: %+v %v", got, err)
	}
}

func must[Type any](val Type, err error) Type {
	if err != nil {
		panic(err)
	}
	return val
}

func TestLoginMovesToThePublicHost(test *testing.T) {
	harness := newSessions(test)
	rec := harness.serve(harness.sess.login, "GET", "http://127.0.0.1:8080/auth/login")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != publicURL+"/auth/login" || cookie(rec, loginCookie) != nil {
		test.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// Sweep deletes expired logins and sessions with no login to trigger it.
func TestSweepDeletesExpired(test *testing.T) {
	harness := newSessions(test)
	harness.login()
	harness.serve(harness.sess.login, "GET", "/auth/login") // never finished
	count := func(table string) int {
		var rows int
		if err := harness.pool.QueryRow(context.Background(), "SELECT count(*) FROM gateway."+table).Scan(&rows); err != nil {
			test.Fatal(err)
		}
		return rows
	}
	if _, err := harness.pool.Exec(context.Background(), "UPDATE gateway.logins SET expires_at = now() - interval '1 second'"); err != nil {
		test.Fatal(err)
	}
	if _, err := harness.pool.Exec(context.Background(), "UPDATE gateway.sessions SET expires_at = now() - interval '1 second'"); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); harness.sess.Sweep(ctx, time.Hour) }()
	deadline := time.Now().Add(10 * time.Second)
	for count("logins")+count("sessions") != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if logins, sessions := count("logins"), count("sessions"); logins != 0 || sessions != 0 {
		test.Fatalf("left %d logins and %d sessions", logins, sessions)
	}
}

// DeleteUserSessions ends every session of the user and no one else's.
func TestDeleteUserSessions(test *testing.T) {
	harness := newSessions(test)
	first, second := harness.login(), harness.login()
	if _, err := harness.pool.Exec(context.Background(), `
		INSERT INTO gateway.sessions (id_hash, user_id, username, tokens, access_expires_at, expires_at)
		VALUES ('\x01', 'user-2', 'other', '\x02', now() + interval '1 hour', now() + interval '1 hour')`); err != nil {
		test.Fatal(err)
	}
	for range 2 {
		if err := harness.sess.DeleteUserSessions(context.Background(), "user-1"); err != nil {
			test.Fatal(err)
		}
	}
	for _, sessCookie := range []*http.Cookie{first, second} {
		if _, user := harness.user(sessCookie); user != nil {
			test.Errorf("a session of user-1 is left: %+v", user)
		}
	}
	if harness.rows() != 1 {
		test.Errorf("%d sessions left, want user-2's", harness.rows())
	}
}
