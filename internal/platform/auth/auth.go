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
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/envconfig"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/problem"
)

// The timings of discovery at start (ADR 0007).
const (
	// DefaultDiscoveryTimeout is how long Provider retries the issuer.
	DefaultDiscoveryTimeout = 30 * time.Second

	discoveryRetryEvery = time.Second
	discoveryAttempt    = 5 * time.Second
)

// Config names the issuer and the audience its access tokens must carry.
type Config struct {
	IssuerURL    string
	DiscoveryURL string
	Audience     string
	// DiscoveryTimeout defaults to DefaultDiscoveryTimeout when zero.
	DiscoveryTimeout time.Duration
}

// ReadConfig reads OIDC_ISSUER_URL, OIDC_DISCOVERY_URL (default: the issuer URL) and OIDC_AUDIENCE.
func ReadConfig(reader *envconfig.Reader) Config {
	cfg := Config{IssuerURL: reader.Required("OIDC_ISSUER_URL"), Audience: reader.Required("OIDC_AUDIENCE")}
	cfg.DiscoveryURL = reader.String("OIDC_DISCOVERY_URL", cfg.IssuerURL)
	checkURL(reader, "OIDC_ISSUER_URL", cfg.IssuerURL)
	checkURL(reader, "OIDC_DISCOVERY_URL", cfg.DiscoveryURL)
	return cfg
}

func checkURL(reader *envconfig.Reader, name, val string) {
	if parsed, err := url.Parse(val); val != "" && (err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "") {
		reader.Check(name, errors.New("must be an http or https URL"))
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
func (user User) HasRole(role string) bool {
	return slices.Contains(user.Roles, role)
}

type userKey struct{}

// WithUser returns ctx carrying user.
func WithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// UserFrom returns the user in ctx; ok is false for an anonymous request.
func UserFrom(ctx context.Context) (user User, ok bool) {
	user, ok = ctx.Value(userKey{}).(User)
	return user, ok
}

// Provider discovers the issuer at cfg.DiscoveryURL, which differs from
// cfg.IssuerURL when this process reaches the issuer by another host than the
// browser does. It retries for cfg.DiscoveryTimeout, since the issuer may
// start after this process, and fails when no attempt succeeded by then or
// ctx ended first.
func Provider(ctx context.Context, cfg Config) (*oidc.Provider, error) {
	timeout := cfg.DiscoveryTimeout
	if timeout == 0 {
		timeout = DefaultDiscoveryTimeout
	}
	if cfg.DiscoveryURL != cfg.IssuerURL {
		ctx = oidc.InsecureIssuerURLContext(ctx, cfg.IssuerURL)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		provider, err := discover(waitCtx, cfg.DiscoveryURL)
		if err == nil {
			return provider, nil
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return nil, fmt.Errorf("discover the issuer: stopped before it answered: %w", err)
			}
			return nil, fmt.Errorf("discover the issuer: no answer within %s: %w", timeout, err)
		case <-time.After(discoveryRetryEvery):
		}
	}
}

// discover makes one attempt. The provider keeps no reference to ctx.
func discover(ctx context.Context, discoveryURL string) (*oidc.Provider, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryAttempt)
	defer cancel()
	return oidc.NewProvider(ctx, discoveryURL)
}

// Verifier checks access tokens: signature from the issuer's keys, issuer, audience and expiry.
type Verifier struct {
	verifier *oidc.IDTokenVerifier
}

// NewVerifier returns a Verifier for tokens of provider meant for audience.
func NewVerifier(provider *oidc.Provider, audience string) *Verifier {
	return &Verifier{verifier: provider.Verifier(&oidc.Config{ClientID: audience})}
}

// Verify returns the user a raw access token names.
func (verifier *Verifier) Verify(ctx context.Context, raw string) (User, error) {
	tok, err := verifier.verifier.Verify(ctx, raw)
	if err != nil {
		return User{}, err
	}
	var claims struct {
		Name        string `json:"preferred_username"`
		RealmAccess struct {
			Roles []string `json:"roles"`
		} `json:"realm_access"`
	}
	if err := tok.Claims(&claims); err != nil {
		return User{}, err
	}
	return User{ID: tok.Subject, Name: claims.Name, Token: raw, Roles: claims.RealmAccess.Roles}, nil
}

// Middleware puts the user of a valid bearer token in the context. A request
// without one goes on anonymous; a bad one is a 401 problem.
func (verifier *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		header := req.Header.Get("Authorization")
		if header == "" {
			next.ServeHTTP(res, req)
			return
		}
		scheme, raw, _ := strings.Cut(header, " ")
		user, err := verifier.Verify(req.Context(), raw)
		if !strings.EqualFold(scheme, "Bearer") || err != nil {
			res.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			problem.Write(res, req, http.StatusUnauthorized, "the bearer token is not valid")
			return
		}
		next.ServeHTTP(res, req.WithContext(WithUser(req.Context(), user)))
	})
}

// Forward sets the bearer token of the user in ctx on req; it fits the generated clients' request editors.
func Forward(ctx context.Context, req *http.Request) error {
	if user, ok := UserFrom(ctx); ok {
		req.Header.Set("Authorization", "Bearer "+user.Token)
	}
	return nil
}
