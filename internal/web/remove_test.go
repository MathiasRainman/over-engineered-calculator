package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/logging"
)

var remover = &auth.User{ID: "user-1", Name: "ada", Token: "t"}

// fakeRemover counts the removals and answers with err.
type fakeRemover struct {
	calls int
	users []string
	err   error
}

func (fake *fakeRemover) RemoveUserData(ctx context.Context) error {
	fake.calls++
	if user, ok := auth.UserFrom(ctx); ok {
		fake.users = append(fake.users, user.ID)
	}
	return fake.err
}

// removalServer is the page with user logged in, or anonymous when nil.
func removalServer(user *auth.User, fake *fakeRemover) (http.Handler, *bytes.Buffer) {
	var logs bytes.Buffer
	mux := http.NewServeMux()
	handler := (&Handler{calc: &CalculatorMock{}, history: history(nil), sessions: &Sessions{publicURL: publicURL},
		logger: logging.New(&logs, logging.Options{Level: slog.LevelInfo})}).WithRemover(fake)
	handler.session = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			if user != nil {
				req = req.WithContext(auth.WithUser(req.Context(), *user))
			}
			next.ServeHTTP(res, req)
		})
	}
	handler.Register(mux)
	return mux, &logs
}

func removePost(handler http.Handler, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/web/me/data/remove", nil)
	req.Header.Set("Sec-Fetch-Site", site)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// The page asks first; the form posts without script, and the CSP holds.
func TestRemovalPage(test *testing.T) {
	handler, _ := removalServer(remover, &fakeRemover{})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remove-my-data", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `<form class="remove-form" method="post" action="/web/me/data/remove">`) ||
		!strings.Contains(body, "<title>Remove my data · ") || !strings.Contains(body, `href="#remove-page"`) {
		test.Fatalf("page: %d %s", rec.Code, body)
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, " style=") || strings.Contains(body, " onclick=") {
		test.Error("the page has an inline script or style")
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "form-action 'self'") {
		test.Errorf("CSP %q", rec.Header().Get("Content-Security-Policy"))
	}

	// The footer links the page for a logged-in user only.
	home := httptest.NewRecorder()
	handler.ServeHTTP(home, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(home.Body.String(), `href="/remove-my-data"`) {
		test.Error("no link to the page for a logged-in user")
	}
	anonymous, _ := removalServer(nil, &fakeRemover{})
	home = httptest.NewRecorder()
	anonymous.ServeHTTP(home, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(home.Body.String(), `href="/remove-my-data"`) {
		test.Error("a link to the page for an anonymous visitor")
	}
	page := httptest.NewRecorder()
	anonymous.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/remove-my-data", nil))
	if strings.Contains(page.Body.String(), "remove-form") || !strings.Contains(page.Body.String(), `href="/auth/login"`) {
		test.Errorf("anonymous page: %s", page.Body)
	}
}

// A removal ends on the front page with the session cookie dropped.
func TestRemoveData(test *testing.T) {
	fake := &fakeRemover{}
	handler, _ := removalServer(remover, fake)
	rec := removePost(handler, "same-origin")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		test.Fatalf("got %d %v", rec.Code, rec.Header())
	}
	if dropped := cookie(rec, sessionCookie); dropped == nil || dropped.MaxAge >= 0 {
		test.Errorf("session cookie %+v, want it dropped", dropped)
	}
	if fake.calls != 1 || fake.users[0] != "user-1" {
		test.Errorf("removals %d for %v", fake.calls, fake.users)
	}
}

// A failure shows the page again with a 503 and keeps the session, so the user can repeat.
func TestRemoveDataFails(test *testing.T) {
	handler, logs := removalServer(remover, &fakeRemover{err: errors.New("game answered 500")})
	rec := removePost(handler, "same-origin")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "trying again finishes the job") || cookie(rec, sessionCookie) != nil {
		test.Fatalf("got %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if strings.Count(logs.String(), "game answered 500") != 1 {
		test.Errorf("want the error logged once: %s", logs)
	}
}

func TestRemoveDataRefused(test *testing.T) {
	fake := &fakeRemover{}
	anonymous, _ := removalServer(nil, fake)
	if rec := removePost(anonymous, "same-origin"); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), removeLogin) {
		test.Errorf("anonymous: %d", rec.Code)
	}
	handler, _ := removalServer(remover, fake)
	if rec := removePost(handler, "cross-site"); rec.Code != http.StatusForbidden {
		test.Errorf("cross-site: %d", rec.Code)
	}
	if fake.calls != 0 {
		test.Errorf("%d removals, want none", fake.calls)
	}
}
