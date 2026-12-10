package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
)

func TestMiddleware(test *testing.T) {
	iss := authtest.Start(test)
	provider, err := auth.Provider(test.Context(), auth.Config{IssuerURL: iss.URL, DiscoveryURL: iss.URL})
	if err != nil {
		test.Fatal(err)
	}
	handler := auth.NewVerifier(provider, authtest.Audience).Middleware(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		user, _ := auth.UserFrom(req.Context())
		_ = json.NewEncoder(res).Encode(user)
	}))
	good := iss.Token(test, "u-1", "alice")
	writer := iss.TokenWithRoles(test, "u-2", "bob", "config-writer", "default-roles-calculator")
	claims := func(aud string, exp time.Duration) map[string]any {
		return map[string]any{"iss": iss.URL, "sub": "u-1", "aud": aud, "exp": time.Now().Add(exp).Unix()}
	}
	other := authtest.Start(test) // the same claims signed by another key

	for _, tc := range []struct {
		name, header string
		status       int
		user         auth.User
	}{
		{"anonymous", "", 200, auth.User{}},
		{"valid", "Bearer " + good, 200, auth.User{ID: "u-1", Name: "alice", Token: good}},
		{"scheme in any case", "bearer " + good, 200, auth.User{ID: "u-1", Name: "alice", Token: good}},
		{"realm roles", "Bearer " + writer, 200, auth.User{ID: "u-2", Name: "bob", Token: writer, Roles: []string{"config-writer", "default-roles-calculator"}}},
		{"not bearer", "Basic " + good, 401, auth.User{}},
		{"garbage", "Bearer x.y.z", 401, auth.User{}},
		{"expired", "Bearer " + iss.Sign(test, claims(authtest.Audience, -time.Minute)), 401, auth.User{}},
		{"other audience", "Bearer " + iss.Sign(test, claims("account", time.Minute)), 401, auth.User{}},
		{"other key", "Bearer " + other.Sign(test, claims(authtest.Audience, time.Minute)), 401, auth.User{}},
	} {
		test.Run(tc.name, func(test *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				test.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status == 401 {
				if rec.Header().Get("WWW-Authenticate") == "" || rec.Header().Get("Content-Type") != "application/problem+json" {
					test.Fatalf("401 headers: %v", rec.Header())
				}
				return
			}
			var user auth.User
			if err := json.NewDecoder(rec.Body).Decode(&user); err != nil || !reflect.DeepEqual(user, tc.user) {
				test.Fatalf("user %+v, want %+v (%v)", user, tc.user, err)
			}
		})
	}
}

func TestHasRole(test *testing.T) {
	user := auth.User{Roles: []string{"a", "config-writer"}}
	if !user.HasRole("config-writer") || user.HasRole("config") || (auth.User{}).HasRole("a") {
		test.Fatal("HasRole")
	}
}

func TestProviderUnreachable(test *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	cfg := auth.Config{IssuerURL: srv.URL, DiscoveryURL: srv.URL, DiscoveryTimeout: 1500 * time.Millisecond}
	if _, err := auth.Provider(test.Context(), cfg); err == nil || !strings.Contains(err.Error(), "no answer within 1.5s") {
		test.Fatalf("err = %v, want the timeout named", err)
	}
}

// An issuer that starts after the service is waited for.
func TestProviderWaitsForIssuer(test *testing.T) {
	iss := authtest.Start(test)
	iss.SetDown(true)
	time.AfterFunc(500*time.Millisecond, func() { iss.SetDown(false) })
	if _, err := auth.Provider(test.Context(), iss.Config()); err != nil {
		test.Fatalf("an issuer that came up late: %v", err)
	}
}

func TestProviderStopsWithContext(test *testing.T) {
	iss := authtest.Start(test)
	iss.SetDown(true)
	ctx, cancel := context.WithTimeout(test.Context(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := auth.Provider(ctx, iss.Config()); err == nil || !strings.Contains(err.Error(), "stopped before it answered") {
		test.Fatalf("err = %v, want a stop", err)
	}
	if waited := time.Since(started); waited > 5*time.Second {
		test.Fatalf("waited %s after the context ended", waited)
	}
}

func TestForward(test *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	_ = auth.Forward(test.Context(), req)
	if req.Header.Get("Authorization") != "" {
		test.Fatal("anonymous request got a token")
	}
	_ = auth.Forward(auth.WithUser(test.Context(), auth.User{Token: "t"}), req)
	if req.Header.Get("Authorization") != "Bearer t" {
		test.Fatalf("Authorization %q", req.Header.Get("Authorization"))
	}
}
