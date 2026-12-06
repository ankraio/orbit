package app

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Sign in with Ankra is OpenID Connect against the Ankra platform's Auth0 tenant (auth.platform.ankra.app), the
// identity people use on platform.ankra.app, the same way Ankra Cloud signs in. A verified email listed in
// AdminEmails, or under one of AdminEmailDomains, receives the administrator session the workspace password grants.

const ankraLoginLifetime = 10 * time.Minute

type ankraLogin struct {
	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
}

func (s *Server) ankraLoginConfigured() bool {
	return s.cfg.OIDCIssuer != "" && s.cfg.OIDCClientID != "" && s.cfg.OIDCClientSecret != ""
}

// ankraLoginClient discovers the issuer on first use and keeps the result, so a provider that is briefly unreachable
// at startup does not disable the button until a restart.
func (s *Server) ankraLoginClient(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	s.ankraSignIn.mu.Lock()
	defer s.ankraSignIn.mu.Unlock()
	if s.ankraSignIn.oauth != nil {
		return s.ankraSignIn.oauth, s.ankraSignIn.verifier, nil
	}
	discoveryContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	provider, discoveryError := oidc.NewProvider(discoveryContext, s.cfg.OIDCIssuer)
	if discoveryError != nil {
		return nil, nil, discoveryError
	}
	s.ankraSignIn.oauth = &oauth2.Config{
		ClientID:     s.cfg.OIDCClientID,
		ClientSecret: s.cfg.OIDCClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  strings.TrimRight(s.cfg.Origin, "/") + "/api/auth/ankra/callback",
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
	s.ankraSignIn.verifier = provider.Verifier(&oidc.Config{ClientID: s.cfg.OIDCClientID})
	return s.ankraSignIn.oauth, s.ankraSignIn.verifier, nil
}

// ankraLoginCookieName is host-only and, on HTTPS, __Host- prefixed, so a sibling *.ankra.app site cannot plant the
// state that the callback trusts.
func (s *Server) ankraLoginCookieName() string {
	if strings.HasPrefix(s.cfg.Origin, "https://") {
		return "__Host-orbit_ankra_login"
	}
	return "orbit_ankra_login"
}

// setAnkraLoginCookie is SameSite=Lax rather than Strict: the callback is a top-level navigation back from Auth0,
// which a Strict cookie would not accompany.
func (s *Server) setAnkraLoginCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.ankraLoginCookieName(), Value: value, Path: "/", HttpOnly: true, Secure: strings.HasPrefix(s.cfg.Origin, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

func (s *Server) authOptions(w http.ResponseWriter, r *http.Request) {
	write(w, 200, map[string]bool{"ankra": s.ankraLoginConfigured(), "signup": s.cfg.SignupEnabled})
}

func (s *Server) ankraLoginStart(w http.ResponseWriter, r *http.Request) {
	if !s.ankraLoginConfigured() {
		fail(w, 404, "Sign in with Ankra is not configured")
		return
	}
	oauthConfig, _, clientError := s.ankraLoginClient(r.Context())
	if clientError != nil {
		s.ankraLoginFailed(w, r, "unavailable")
		return
	}
	state, nonce, codeVerifier := token(), token(), oauth2.GenerateVerifier()
	s.setAnkraLoginCookie(w, strings.Join([]string{state, nonce, codeVerifier}, "."), int(ankraLoginLifetime.Seconds()))
	http.Redirect(w, r, oauthConfig.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(codeVerifier)), http.StatusFound)
}

func (s *Server) ankraLoginCallback(w http.ResponseWriter, r *http.Request) {
	if !s.ankraLoginConfigured() {
		fail(w, 404, "Sign in with Ankra is not configured")
		return
	}
	stateCookie, cookieError := r.Cookie(s.ankraLoginCookieName())
	s.setAnkraLoginCookie(w, "", -1)
	if cookieError != nil {
		s.ankraLoginFailed(w, r, "expired")
		return
	}
	parts := strings.Split(stateCookie.Value, ".")
	query := r.URL.Query()
	if len(parts) != 3 || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(query.Get("state"))) != 1 {
		s.ankraLoginFailed(w, r, "expired")
		return
	}
	if query.Get("error") != "" || query.Get("code") == "" {
		s.ankraLoginFailed(w, r, "cancelled")
		return
	}
	email, verificationError := s.verifyAnkraLogin(r.Context(), query.Get("code"), parts[1], parts[2])
	if verificationError != nil {
		s.ankraLoginFailed(w, r, "failed")
		return
	}
	if !s.ankraAdminEmail(email) {
		s.ankraLoginFailed(w, r, "not_allowed")
		return
	}
	s.startAdminSession(w, email)
	http.Redirect(w, r, "/", http.StatusFound)
}

var errAnkraLoginUnverifiedEmail = errors.New("the identity has no verified email")

func (s *Server) verifyAnkraLogin(ctx context.Context, code, nonce, codeVerifier string) (string, error) {
	oauthConfig, idTokenVerifier, clientError := s.ankraLoginClient(ctx)
	if clientError != nil {
		return "", clientError
	}
	exchangeContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tokens, exchangeError := oauthConfig.Exchange(exchangeContext, code, oauth2.VerifierOption(codeVerifier))
	if exchangeError != nil {
		return "", exchangeError
	}
	rawIDToken, hasIDToken := tokens.Extra("id_token").(string)
	if !hasIDToken {
		return "", errors.New("the token response carries no id_token")
	}
	idToken, verifyError := idTokenVerifier.Verify(exchangeContext, rawIDToken)
	if verifyError != nil {
		return "", verifyError
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return "", errors.New("the id_token nonce does not match this sign-in")
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if claimsError := idToken.Claims(&claims); claimsError != nil {
		return "", claimsError
	}
	if claims.Email == "" || !claims.EmailVerified {
		return "", errAnkraLoginUnverifiedEmail
	}
	return strings.ToLower(claims.Email), nil
}

func (s *Server) ankraAdminEmail(email string) bool {
	for _, allowed := range strings.Split(s.cfg.AdminEmails, ",") {
		if strings.EqualFold(strings.TrimSpace(allowed), email) {
			return true
		}
	}
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	for _, domain := range strings.Split(s.cfg.AdminEmailDomains, ",") {
		if domain = strings.TrimSpace(domain); domain != "" && strings.EqualFold(email[at+1:], domain) {
			return true
		}
	}
	return false
}

func (s *Server) ankraLoginFailed(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, "/?login_error="+url.QueryEscape(reason), http.StatusFound)
}
