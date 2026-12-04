// Package auth verifies the bearer tokens of the issuer and puts their user in the request context.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// Config names the issuer and the audience its access tokens must carry.
type Config struct {
	IssuerURL    string
	DiscoveryURL string
	Audience     string
}

// ReadConfig reads OIDC_ISSUER_URL, OIDC_DISCOVERY_URL (default: the issuer URL) and OIDC_AUDIENCE.
func ReadConfig(r *envconfig.Reader) Config {
	c := Config{IssuerURL: r.Required("OIDC_ISSUER_URL"), Audience: r.Required("OIDC_AUDIENCE")}
	c.DiscoveryURL = r.String("OIDC_DISCOVERY_URL", c.IssuerURL)
	checkURL(r, "OIDC_ISSUER_URL", c.IssuerURL)
	checkURL(r, "OIDC_DISCOVERY_URL", c.DiscoveryURL)
	return c
}

func checkURL(r *envconfig.Reader, name, v string) {
	if u, err := url.Parse(v); v != "" && (err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "") {
		r.Check(name, errors.New("must be an http or https URL"))
	}
}

// User is the caller a verified token names.
type User struct {
	ID    string   // the token's sub
	Name  string   // the token's preferred_username
	Token string   // the raw access token, forwarded to other services; never logged
	Roles []string // the token's realm_access.roles, the issuer's realm roles
}

// HasRole reports whether the user has the realm role.
func (u User) HasRole(role string) bool {
	return slices.Contains(u.Roles, role)
}

type userKey struct{}

// WithUser returns ctx carrying u.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

// UserFrom returns the user in ctx; ok is false for an anonymous request.
func UserFrom(ctx context.Context) (u User, ok bool) {
	u, ok = ctx.Value(userKey{}).(User)
	return u, ok
}

// Provider discovers the issuer at c.DiscoveryURL, which differs from
// c.IssuerURL when this process reaches the issuer by another host than the
// browser does. It fails when the issuer cannot be reached.
func Provider(ctx context.Context, c Config) (*oidc.Provider, error) {
	if c.DiscoveryURL != c.IssuerURL {
		ctx = oidc.InsecureIssuerURLContext(ctx, c.IssuerURL)
	}
	p, err := oidc.NewProvider(ctx, c.DiscoveryURL)
	if err != nil {
		return nil, fmt.Errorf("discover the issuer: %w", err)
	}
	return p, nil
}

// Verifier checks access tokens: signature from the issuer's keys, issuer, audience and expiry.
type Verifier struct {
	v *oidc.IDTokenVerifier
}

// NewVerifier returns a Verifier for tokens of p meant for audience.
func NewVerifier(p *oidc.Provider, audience string) *Verifier {
	return &Verifier{v: p.Verifier(&oidc.Config{ClientID: audience})}
}

// Verify returns the user a raw access token names.
func (v *Verifier) Verify(ctx context.Context, raw string) (User, error) {
	tok, err := v.v.Verify(ctx, raw)
	if err != nil {
		return User{}, err
	}
	var c struct {
		Name        string `json:"preferred_username"`
		RealmAccess struct {
			Roles []string `json:"roles"`
		} `json:"realm_access"`
	}
	if err := tok.Claims(&c); err != nil {
		return User{}, err
	}
	return User{ID: tok.Subject, Name: c.Name, Token: raw, Roles: c.RealmAccess.Roles}, nil
}

// Middleware puts the user of a valid bearer token in the context. A request
// without one goes on anonymous; a bad one is a 401 problem.
func (v *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if h == "" {
			next.ServeHTTP(w, r)
			return
		}
		scheme, raw, _ := strings.Cut(h, " ")
		u, err := v.Verify(r.Context(), raw)
		if !strings.EqualFold(scheme, "Bearer") || err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(w, r, http.StatusUnauthorized, "the bearer token is not valid")
			return
		}
		next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), u)))
	})
}

// Forward sets the bearer token of the user in ctx on req; it fits the generated clients' request editors.
func Forward(ctx context.Context, req *http.Request) error {
	if u, ok := UserFrom(ctx); ok {
		req.Header.Set("Authorization", "Bearer "+u.Token)
	}
	return nil
}
