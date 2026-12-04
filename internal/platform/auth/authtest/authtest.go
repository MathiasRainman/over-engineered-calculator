// Package authtest runs a small OpenID provider for tests: discovery, keys,
// an authorization endpoint that logs in at once, and a token endpoint.
package authtest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

// Audience is the audience of the access tokens, as the services expect it.
const Audience = "calculator-api"

// Issuer is a running test provider. Change its fields before the flow they affect.
type Issuer struct {
	URL string
	// Sub and Name are the user the authorization endpoint logs in.
	Sub, Name string
	// AccessTTL is the lifetime of issued access tokens.
	AccessTTL time.Duration
	// RefuseRefresh makes the token endpoint refuse refresh tokens.
	RefuseRefresh bool
	// Refreshes counts the refresh grants answered.
	Refreshes int

	mu     sync.Mutex
	signer jose.Signer
	key    *rsa.PrivateKey
	nonces map[string]string // code -> nonce
}

// Start runs an Issuer until the test ends.
func Start(t *testing.T) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "test"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	iss := &Issuer{Sub: "user-1", Name: "demo", AccessTTL: 5 * time.Minute, signer: signer, key: key, nonces: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", iss.discovery)
	mux.HandleFunc("GET /keys", iss.keys)
	mux.HandleFunc("GET /authorize", iss.authorize)
	mux.HandleFunc("POST /token", iss.token)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	iss.URL = srv.URL
	return iss
}

// Config is the services' configuration for this issuer.
func (iss *Issuer) Config() auth.Config {
	return auth.Config{IssuerURL: iss.URL, DiscoveryURL: iss.URL, Audience: Audience}
}

// Verifier returns a verifier of this issuer's access tokens.
func (iss *Issuer) Verifier(t *testing.T) *auth.Verifier {
	t.Helper()
	p, err := auth.Provider(t.Context(), iss.Config())
	if err != nil {
		t.Fatal(err)
	}
	return auth.NewVerifier(p, Audience)
}

// Token returns an access token for sub and name, valid for AccessTTL.
func (iss *Issuer) Token(t *testing.T, sub, name string) string {
	t.Helper()
	return iss.Sign(t, iss.claims(sub, name, Audience, time.Now().Add(iss.AccessTTL)))
}

// TokenWithRoles is Token with realm roles, as the issuer puts them in
// realm_access.roles.
func (iss *Issuer) TokenWithRoles(t *testing.T, sub, name string, roles ...string) string {
	t.Helper()
	c := iss.claims(sub, name, Audience, time.Now().Add(iss.AccessTTL))
	c["realm_access"] = map[string]any{"roles": roles}
	return iss.Sign(t, c)
}

// Sign returns a token with the claims, signed by the issuer's key.
func (iss *Issuer) Sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	s, err := iss.sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (iss *Issuer) sign(claims map[string]any) (string, error) {
	return jwt.Signed(iss.signer).Claims(claims).Serialize()
}

func (iss *Issuer) claims(sub, name, aud string, exp time.Time) map[string]any {
	return map[string]any{
		"iss": iss.URL, "sub": sub, "aud": aud, "preferred_username": name,
		"iat": time.Now().Unix(), "exp": exp.Unix(), "jti": rand.Text(),
	}
}

func (iss *Issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                iss.URL,
		"authorization_endpoint":                iss.URL + "/authorize",
		"token_endpoint":                        iss.URL + "/token",
		"jwks_uri":                              iss.URL + "/keys",
		"end_session_endpoint":                  iss.URL + "/logout",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (iss *Issuer) keys(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &iss.key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"},
	}})
}

// authorize logs Sub in at once and redirects back with a code.
func (iss *Issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code := rand.Text()
	iss.mu.Lock()
	iss.nonces[code] = q.Get("nonce")
	iss.mu.Unlock()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound) //nolint:gosec // a test issuer: the redirect_uri is the test's own
}

func (iss *Issuer) token(w http.ResponseWriter, r *http.Request) {
	iss.mu.Lock()
	defer iss.mu.Unlock()
	var nonce string
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		n, ok := iss.nonces[r.PostFormValue("code")]
		delete(iss.nonces, r.PostFormValue("code"))
		if !ok || r.PostFormValue("code_verifier") == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		nonce = n
	case "refresh_token":
		if iss.RefuseRefresh {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		iss.Refreshes++
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	clientID, _, _ := r.BasicAuth()
	exp := time.Now().Add(iss.AccessTTL)
	access, err := iss.sign(iss.claims(iss.Sub, iss.Name, Audience, exp))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idClaims := iss.claims(iss.Sub, iss.Name, clientID, exp)
	idClaims["nonce"] = nonce
	id, err := iss.sign(idClaims)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(iss.AccessTTL.Seconds()),
		"refresh_token": rand.Text(), "refresh_expires_in": 1800, "id_token": id,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
