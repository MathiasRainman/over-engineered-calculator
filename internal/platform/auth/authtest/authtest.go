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
	// Roles are the realm roles of the access tokens the token endpoint issues.
	Roles []string
	// RefuseRefresh makes the token endpoint refuse refresh tokens.
	RefuseRefresh bool
	// Refreshes counts the refresh grants answered.
	Refreshes int
	// DiscoveryTimeout, when set, shortens how long a service waits for this issuer.
	DiscoveryTimeout time.Duration

	mu     sync.Mutex
	down   bool
	signer jose.Signer
	key    *rsa.PrivateKey
	nonces map[string]string // code -> nonce
}

// Start runs an Issuer until the test ends.
func Start(test *testing.T) *Issuer {
	test.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		test.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "test"}}, nil)
	if err != nil {
		test.Fatal(err)
	}
	iss := &Issuer{Sub: "user-1", Name: "demo", AccessTTL: 5 * time.Minute, signer: signer, key: key, nonces: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", iss.discovery)
	mux.HandleFunc("GET /keys", iss.keys)
	mux.HandleFunc("GET /authorize", iss.authorize)
	mux.HandleFunc("POST /token", iss.token)
	srv := httptest.NewServer(mux)
	test.Cleanup(srv.Close)
	iss.URL = srv.URL
	return iss
}

// Config is the services' configuration for this issuer.
func (iss *Issuer) Config() auth.Config {
	return auth.Config{IssuerURL: iss.URL, DiscoveryURL: iss.URL, Audience: Audience, DiscoveryTimeout: iss.DiscoveryTimeout}
}

// Verifier returns a verifier of this issuer's access tokens.
func (iss *Issuer) Verifier(test *testing.T) *auth.Verifier {
	test.Helper()
	provider, err := auth.Provider(test.Context(), iss.Config())
	if err != nil {
		test.Fatal(err)
	}
	return auth.NewVerifier(provider, Audience)
}

// Token returns an access token for sub and name, valid for AccessTTL.
func (iss *Issuer) Token(test *testing.T, sub, name string) string {
	test.Helper()
	return iss.Sign(test, iss.claims(sub, name, Audience, time.Now().Add(iss.AccessTTL)))
}

// TokenWithRoles is Token with realm roles, as the issuer puts them in
// realm_access.roles.
func (iss *Issuer) TokenWithRoles(test *testing.T, sub, name string, roles ...string) string {
	test.Helper()
	claims := iss.claims(sub, name, Audience, time.Now().Add(iss.AccessTTL))
	claims["realm_access"] = map[string]any{"roles": roles}
	return iss.Sign(test, claims)
}

// Sign returns a token with the claims, signed by the issuer's key.
func (iss *Issuer) Sign(test *testing.T, claims map[string]any) string {
	test.Helper()
	str, err := iss.sign(claims)
	if err != nil {
		test.Fatal(err)
	}
	return str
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

// SetDown makes discovery answer 503 while down is true, like an issuer that
// has not started yet.
func (iss *Issuer) SetDown(down bool) {
	iss.mu.Lock()
	defer iss.mu.Unlock()
	iss.down = down
}

func (iss *Issuer) discovery(res http.ResponseWriter, _ *http.Request) {
	iss.mu.Lock()
	down := iss.down
	iss.mu.Unlock()
	if down {
		http.Error(res, "not started yet", http.StatusServiceUnavailable)
		return
	}
	writeJSON(res, http.StatusOK, map[string]any{
		"issuer":                                iss.URL,
		"authorization_endpoint":                iss.URL + "/authorize",
		"token_endpoint":                        iss.URL + "/token",
		"jwks_uri":                              iss.URL + "/keys",
		"end_session_endpoint":                  iss.URL + "/logout",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (iss *Issuer) keys(res http.ResponseWriter, _ *http.Request) {
	writeJSON(res, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &iss.key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"},
	}})
}

// authorize logs Sub in at once and redirects back with a code.
func (iss *Issuer) authorize(res http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	code := rand.Text()
	iss.mu.Lock()
	iss.nonces[code] = query.Get("nonce")
	iss.mu.Unlock()
	back, err := url.Parse(query.Get("redirect_uri"))
	if err != nil || query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" {
		http.Error(res, "bad authorization request", http.StatusBadRequest)
		return
	}
	back.RawQuery = url.Values{"code": {code}, "state": {query.Get("state")}}.Encode()
	http.Redirect(res, req, back.String(), http.StatusFound) //nolint:gosec // a test issuer: the redirect_uri is the test's own
}

func (iss *Issuer) token(res http.ResponseWriter, req *http.Request) {
	iss.mu.Lock()
	defer iss.mu.Unlock()
	var nonce string
	switch req.PostFormValue("grant_type") {
	case "authorization_code":
		expected, ok := iss.nonces[req.PostFormValue("code")]
		delete(iss.nonces, req.PostFormValue("code"))
		if !ok || req.PostFormValue("code_verifier") == "" {
			writeJSON(res, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		nonce = expected
	case "refresh_token":
		if iss.RefuseRefresh {
			writeJSON(res, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		iss.Refreshes++
	default:
		writeJSON(res, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	clientID, _, _ := req.BasicAuth()
	exp := time.Now().Add(iss.AccessTTL)
	accessClaims := iss.claims(iss.Sub, iss.Name, Audience, exp)
	if iss.Roles != nil {
		accessClaims["realm_access"] = map[string]any{"roles": iss.Roles}
	}
	access, err := iss.sign(accessClaims)
	if err != nil {
		http.Error(res, err.Error(), http.StatusInternalServerError)
		return
	}
	idClaims := iss.claims(iss.Sub, iss.Name, clientID, exp)
	idClaims["nonce"] = nonce
	id, err := iss.sign(idClaims)
	if err != nil {
		http.Error(res, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(res, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(iss.AccessTTL.Seconds()),
		"refresh_token": rand.Text(), "refresh_expires_in": 1800, "id_token": id,
	})
}

func writeJSON(res http.ResponseWriter, status int, val any) {
	res.Header().Set("Content-Type", "application/json")
	res.WriteHeader(status)
	_ = json.NewEncoder(res).Encode(val)
}
