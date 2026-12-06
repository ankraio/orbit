package app

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// fakeAnkraIdentityProvider is an OpenID provider that signs whatever email the test sets, standing in for the
// platform's Auth0 tenant.
type fakeAnkraIdentityProvider struct {
	server        *httptest.Server
	key           *rsa.PrivateKey
	email         string
	emailVerified bool
	nonce         string
}

func newFakeAnkraIdentityProvider(t *testing.T) *fakeAnkraIdentityProvider {
	t.Helper()
	key, keyError := rsa.GenerateKey(rand.Reader, 2048)
	if keyError != nil {
		t.Fatal(keyError)
	}
	provider := &fakeAnkraIdentityProvider{key: key, emailVerified: true}
	mux := http.NewServeMux()
	provider.server = httptest.NewServer(mux)
	t.Cleanup(provider.server.Close)
	issuer := provider.server.URL
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer + "/", "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/oauth/token",
			"jwks_uri": issuer + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || r.Form.Get("code") != "valid-code" || r.Form.Get("code_verifier") == "" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		signer, signerError := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "test"))
		if signerError != nil {
			t.Error(signerError)
			return
		}
		claims := map[string]any{
			"iss": issuer + "/", "sub": "auth0|test", "aud": "orbit-client", "exp": time.Now().Add(time.Hour).Unix(),
			"iat": time.Now().Unix(), "nonce": provider.nonce, "email": provider.email, "email_verified": provider.emailVerified,
		}
		idToken, buildError := jwt.Signed(signer).Claims(claims).Serialize()
		if buildError != nil {
			t.Error(buildError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
	})
	return provider
}

func ankraLoginFixture(t *testing.T, provider *fakeAnkraIdentityProvider) http.Handler {
	t.Helper()
	store, storeError := OpenStore(filepath.Join(t.TempDir(), "orbit.db"))
	if storeError != nil {
		t.Fatal(storeError)
	}
	t.Cleanup(func() { store.Close() })
	server := New(store, Config{
		Password: "long-development-password", Origin: "http://localhost:8080",
		OIDCIssuer: provider.server.URL + "/", OIDCClientID: "orbit-client", OIDCClientSecret: "orbit-secret",
		AdminEmails: "guest@example.com", AdminEmailDomains: "team.example, ops.example",
	})
	return server.Handler()
}

// startAnkraLogin begins a sign-in and returns the state cookie and the nonce the authorize redirect carries, which
// the fake provider then puts in its id_token.
func startAnkraLogin(t *testing.T, handler http.Handler, provider *fakeAnkraIdentityProvider) (*http.Cookie, string) {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/api/auth/ankra", nil))
	if response.Code != http.StatusFound {
		t.Fatalf("start = %d, want 302: %s", response.Code, response.Body)
	}
	authorize, parseError := url.Parse(response.Header().Get("Location"))
	if parseError != nil || !strings.HasPrefix(authorize.String(), provider.server.URL+"/authorize") {
		t.Fatalf("start redirected to %q, want the provider's authorize endpoint", authorize)
	}
	query := authorize.Query()
	if query.Get("code_challenge_method") != "S256" || query.Get("redirect_uri") != "http://localhost:8080/api/auth/ankra/callback" {
		t.Fatalf("authorize request lacks PKCE or the callback: %v", query)
	}
	provider.nonce = query.Get("nonce")
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "orbit_ankra_login" {
			return cookie, query.Get("state")
		}
	}
	t.Fatal("start set no sign-in state cookie")
	return nil, ""
}

func finishAnkraLogin(handler http.Handler, stateCookie *http.Cookie, state, code string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("GET", "/api/auth/ankra/callback?state="+url.QueryEscape(state)+"&code="+url.QueryEscape(code), nil)
	if stateCookie != nil {
		request.AddCookie(stateCookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func sessionCookie(response *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "orbit_session" && cookie.MaxAge > 0 {
			return cookie
		}
	}
	return nil
}

func TestAnkraLoginGrantsAnAdminSessionToAnAllowedDomain(t *testing.T) {
	provider := newFakeAnkraIdentityProvider(t)
	handler := ankraLoginFixture(t, provider)
	provider.email = "Admin@Team.Example"
	stateCookie, state := startAnkraLogin(t, handler, provider)

	response := finishAnkraLogin(handler, stateCookie, state, "valid-code")

	if response.Code != http.StatusFound || response.Header().Get("Location") != "/" {
		t.Fatalf("callback = %d to %q, want 302 to /", response.Code, response.Header().Get("Location"))
	}
	session := sessionCookie(response)
	if session == nil {
		t.Fatal("an allowed Ankra identity got no session")
	}
	me := call(handler, "GET", "/api/me", nil, session)
	if me.Code != 200 || !strings.Contains(me.Body.String(), `"role":"admin"`) || !strings.Contains(me.Body.String(), `"email":"admin@team.example"`) {
		t.Fatalf("/api/me = %d %s, want the admin role and the signed-in email", me.Code, me.Body)
	}
}

func TestAnkraLoginAdmitsAListedEmailOutsideTheDomains(t *testing.T) {
	provider := newFakeAnkraIdentityProvider(t)
	handler := ankraLoginFixture(t, provider)
	provider.email = "guest@example.com"
	stateCookie, state := startAnkraLogin(t, handler, provider)

	if sessionCookie(finishAnkraLogin(handler, stateCookie, state, "valid-code")) == nil {
		t.Fatal("an email listed in AdminEmails got no session")
	}
}

func TestAnkraLoginRefusesWithoutASession(t *testing.T) {
	for name, scenario := range map[string]struct {
		email, code, reason  string
		emailVerified        bool
		tamperState, noState bool
	}{
		"another domain":       {email: "someone@example.org", code: "valid-code", reason: "not_allowed", emailVerified: true},
		"unverified email":     {email: "admin@team.example", code: "valid-code", reason: "failed"},
		"rejected code":        {email: "admin@team.example", code: "stolen-code", reason: "failed", emailVerified: true},
		"mismatched state":     {email: "admin@team.example", code: "valid-code", reason: "expired", emailVerified: true, tamperState: true},
		"missing state cookie": {email: "admin@team.example", code: "valid-code", reason: "expired", emailVerified: true, noState: true},
	} {
		t.Run(name, func(t *testing.T) {
			provider := newFakeAnkraIdentityProvider(t)
			handler := ankraLoginFixture(t, provider)
			provider.email, provider.emailVerified = scenario.email, scenario.emailVerified
			stateCookie, state := startAnkraLogin(t, handler, provider)
			if scenario.tamperState {
				state = "forged-state"
			}
			if scenario.noState {
				stateCookie = nil
			}

			response := finishAnkraLogin(handler, stateCookie, state, scenario.code)

			if location := response.Header().Get("Location"); location != "/?login_error="+scenario.reason {
				t.Errorf("callback redirected to %q, want /?login_error=%s", location, scenario.reason)
			}
			if sessionCookie(response) != nil {
				t.Error("a refused sign-in issued a session")
			}
		})
	}
}

func TestAnkraLoginIsOffWithoutConfiguration(t *testing.T) {
	_, handler := fixture(t)

	options := call(handler, "GET", "/api/auth/options", nil, nil)
	if options.Code != 200 || !strings.Contains(options.Body.String(), `"ankra":false`) {
		t.Fatalf("options = %d %s, want ankra false", options.Code, options.Body)
	}
	if start := call(handler, "GET", "/api/auth/ankra", nil, nil); start.Code != http.StatusNotFound {
		t.Errorf("start without configuration = %d, want 404", start.Code)
	}
}
