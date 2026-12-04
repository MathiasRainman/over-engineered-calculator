package auth_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth/authtest"
)

func TestMiddleware(t *testing.T) {
	iss := authtest.Start(t)
	p, err := auth.Provider(t.Context(), auth.Config{IssuerURL: iss.URL, DiscoveryURL: iss.URL})
	if err != nil {
		t.Fatal(err)
	}
	h := auth.NewVerifier(p, authtest.Audience).Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		_ = json.NewEncoder(w).Encode(u)
	}))
	good := iss.Token(t, "u-1", "alice")
	writer := iss.TokenWithRoles(t, "u-2", "bob", "config-writer", "default-roles-calculator")
	claims := func(aud string, exp time.Duration) map[string]any {
		return map[string]any{"iss": iss.URL, "sub": "u-1", "aud": aud, "exp": time.Now().Add(exp).Unix()}
	}
	other := authtest.Start(t) // the same claims signed by another key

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
		{"expired", "Bearer " + iss.Sign(t, claims(authtest.Audience, -time.Minute)), 401, auth.User{}},
		{"other audience", "Bearer " + iss.Sign(t, claims("account", time.Minute)), 401, auth.User{}},
		{"other key", "Bearer " + other.Sign(t, claims(authtest.Audience, time.Minute)), 401, auth.User{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if tc.status == 401 {
				if w.Header().Get("WWW-Authenticate") == "" || w.Header().Get("Content-Type") != "application/problem+json" {
					t.Fatalf("401 headers: %v", w.Header())
				}
				return
			}
			var u auth.User
			if err := json.NewDecoder(w.Body).Decode(&u); err != nil || !reflect.DeepEqual(u, tc.user) {
				t.Fatalf("user %+v, want %+v (%v)", u, tc.user, err)
			}
		})
	}
}

func TestHasRole(t *testing.T) {
	u := auth.User{Roles: []string{"a", "config-writer"}}
	if !u.HasRole("config-writer") || u.HasRole("config") || (auth.User{}).HasRole("a") {
		t.Fatal("HasRole")
	}
}

func TestProviderUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	if _, err := auth.Provider(t.Context(), auth.Config{IssuerURL: srv.URL, DiscoveryURL: srv.URL}); err == nil {
		t.Fatal("no error for an unreachable issuer")
	}
}

func TestForward(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	_ = auth.Forward(t.Context(), r)
	if r.Header.Get("Authorization") != "" {
		t.Fatal("anonymous request got a token")
	}
	_ = auth.Forward(auth.WithUser(t.Context(), auth.User{Token: "t"}), r)
	if r.Header.Get("Authorization") != "Bearer t" {
		t.Fatalf("Authorization %q", r.Header.Get("Authorization"))
	}
}
