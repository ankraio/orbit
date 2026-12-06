package app

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// The IDE can execute code, so both HTTP and WebSocket traffic require a live
// control lease. Cancelling the proxy context also closes upgraded connections.
func (s *Server) ide(w http.ResponseWriter, r *http.Request) {
	a, id, ok := s.access(w, r, true)
	if !ok {
		return
	}
	// code-server needs Orbit's origin (its cookie, its WebSockets), so it cannot run under relaySandbox. A member's
	// computer could serve its own page in its place, so Code is offered only for agents an administrator created.
	if a.OwnerID != "" {
		fail(w, 403, "Code is not available for this agent")
		return
	}
	if !s.controls(a.ID, id) {
		fail(w, 403, "Take control to open Code")
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.Header.Get("Origin") != s.cfg.Origin {
		fail(w, 403, "Request origin rejected")
		return
	}
	target, err := url.Parse(a.RuntimeURL)
	if err != nil || target.Host == "" {
		fail(w, 409, "Computer not connected")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !s.controls(a.ID, s.identify(r)) {
					cancel()
					return
				}
				s.touchComputer(a.ID)
			}
		}
	}()
	proxy := httputil.NewSingleHostReverseProxy(target)
	original := proxy.Director
	proxy.Director = func(req *http.Request) {
		original(req)
		req.URL.Path = "/ide/" + strings.TrimPrefix(r.URL.Path, "/api/agents/"+a.ID+"/ide/")
		req.URL.RawPath = ""
		req.Header.Set("Authorization", "Bearer "+a.RuntimeToken)
		req.Header.Del("Cookie")
	}
	proxy.ModifyResponse = func(res *http.Response) error {
		res.Header.Set("X-Frame-Options", "SAMEORIGIN")
		res.Header.Set("Cache-Control", "no-store")
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) {
		fail(w, 502, "Code is starting. Reopen it in a moment.")
	}
	w.Header().Del("X-Frame-Options")
	w.Header().Del("Content-Security-Policy")
	proxy.ServeHTTP(w, r.WithContext(ctx))
}
