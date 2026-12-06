package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ankraio/orbit/internal/ankra"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Password, Origin, FrontendURL, OrgID, ClusterID, RuntimeMode, RuntimeImage, ModelBaseURL, ModelKey, Model, AnkraURL, AnkraToken string
	ModelContextLength, RuntimeNamespace, RuntimeStorageClass, RuntimeStorageSize, RuntimePullSecretFile                            string
	OIDCIssuer, OIDCClientID, OIDCClientSecret, AdminEmails, AdminEmailDomains                                                      string
	LocalModel                                                                                                                      bool
	// SignupEnabled lets anyone create an account (ORBIT_SIGNUP, on unless "off"); MemberAgentLimit is how many agents
	// each account may own (ORBIT_MEMBER_AGENT_LIMIT, default 1).
	SignupEnabled    bool
	MemberAgentLimit int
	// MemberComputerLimit is how many member-owned computers run at once (ORBIT_MEMBER_COMPUTER_LIMIT, default 3);
	// MemberIdle stops one after that long without activity (ORBIT_MEMBER_IDLE_MINUTES, default 20; 0 never stops).
	MemberComputerLimit int
	MemberIdle          time.Duration
	// TrustedProxies are the peers whose X-Forwarded-For names the client (ORBIT_TRUSTED_PROXY_CIDRS).
	TrustedProxies []netip.Prefix
}
type session struct {
	Expires                          time.Time
	Role, Email, AccountID, Username string
}
type Lease struct {
	// Started is when the latest task began; browser activity older than it belongs to an earlier task.
	Started time.Time `json:"started"`
	Owner   string    `json:"-"`
	Until   time.Time `json:"until"`
	Mine    bool      `json:"mine"`
	Busy    bool      `json:"busy"`
	Run     bool      `json:"run"`
	// ChatError says why the last task failed; empty while it runs or after it succeeded.
	ChatError string `json:"chatError,omitempty"`
	// Handoff is set when the last task ended by asking the user to take over; the next task clears it.
	Handoff *Handoff `json:"handoff,omitempty"`
}

// Handoff is the agent asking the user to do a step only they should do, such as signing in, paying or solving a
// CAPTCHA, on the computer's screen rather than in chat.
type Handoff struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}
type Server struct {
	store    *Store
	cfg      Config
	ankra    *ankra.Client
	mu       sync.Mutex
	sessions map[string]session
	leases   map[string]Lease
	// runs cancels each agent's task in flight; the user's Stop cancels with errStoppedByUser.
	runs map[string]context.CancelCauseFunc
	// memberComputers holds each running member-owned computer's last activity.
	memberComputers map[string]time.Time
	stopComputer    func(context.Context, Agent) error
	limits          attemptLimits
	kubernetes      *kubernetesCluster
	ankraSignIn     ankraLogin
	// agentReadyTimeout bounds how long a chat waits for a computer still bringing its agent up; agentPollInterval
	// is how often Orbit re-checks it.
	agentReadyTimeout, agentPollInterval time.Duration
}
type identity struct{ Key, Role, AgentID, Email, AccountID, Username string }

func New(s *Store, c Config) *Server {
	server := &Server{store: s, cfg: c, ankra: &ankra.Client{BaseURL: c.AnkraURL, Token: c.AnkraToken}, sessions: map[string]session{}, leases: map[string]Lease{}, runs: map[string]context.CancelCauseFunc{}, memberComputers: map[string]time.Time{}, limits: newAttemptLimits(), agentReadyTimeout: 90 * time.Second, agentPollInterval: time.Second}
	server.stopComputer = server.stopRuntimeComputer
	server.seedMemberComputers(time.Now())
	if c.RuntimeMode == "kubernetes" {
		cluster, clusterError := inClusterKubernetes()
		logError(clusterError)
		server.kubernetes = cluster
	}
	return server
}
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { write(w, 200, map[string]string{"status": "ok"}) })
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/signup", s.signup)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/auth/options", s.authOptions)
	m.HandleFunc("GET /api/auth/ankra", s.ankraLoginStart)
	m.HandleFunc("GET /api/auth/ankra/callback", s.ankraLoginCallback)
	m.HandleFunc("POST /api/share-session", s.shareSession)
	m.HandleFunc("GET /api/me", s.me)
	m.HandleFunc("GET /api/customers", s.customers)
	m.HandleFunc("POST /api/customers", s.createCustomer)
	m.HandleFunc("POST /api/customers/{id}/playground", s.playground)
	m.HandleFunc("GET /api/profiles", s.profiles)
	m.HandleFunc("GET /api/agents", s.agents)
	m.HandleFunc("POST /api/agents", s.createAgent)
	m.HandleFunc("GET /api/agents/{id}", s.agent)
	m.HandleFunc("POST /api/agents/{id}/connect", s.connect)
	m.HandleFunc("POST /api/agents/{id}/start", s.start)
	m.HandleFunc("POST /api/agents/{id}/draft", s.draft)
	m.HandleFunc("GET /api/agents/{id}/messages", s.messages)
	m.HandleFunc("DELETE /api/agents/{id}/messages", s.newConversation)
	m.HandleFunc("GET /api/agents/{id}/steps", s.steps)
	m.HandleFunc("GET /api/agents/{id}/steps/{step}/shot", s.stepShot)
	m.HandleFunc("POST /api/agents/{id}/chat", s.chat)
	m.HandleFunc("POST /api/agents/{id}/stop", s.stop)
	m.HandleFunc("GET /api/agents/{id}/lease", s.lease)
	m.HandleFunc("POST /api/agents/{id}/lease", s.lease)
	m.HandleFunc("DELETE /api/agents/{id}/lease", s.lease)
	m.HandleFunc("GET /api/agents/{id}/screen", s.screen)
	m.HandleFunc("GET /api/agents/{id}/activity", s.activity)
	m.HandleFunc("POST /api/agents/{id}/input", s.input)
	m.HandleFunc("GET /api/agents/{id}/stream", s.liveStream)
	m.HandleFunc("GET /api/agents/{id}/control", s.liveControl)
	m.HandleFunc("GET /api/agents/{id}/terminal", s.terminal)
	m.HandleFunc("GET /api/agents/{id}/files", s.files)
	m.HandleFunc("GET /api/agents/{id}/file", s.downloadFile)
	m.HandleFunc("/api/agents/{id}/ide/", s.ide)
	m.HandleFunc("GET /api/agents/{id}/shares", s.shares)
	m.HandleFunc("POST /api/agents/{id}/shares", s.shares)
	m.HandleFunc("DELETE /api/agents/{id}/shares/{share}", s.revoke)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "Endpoint not found") })
	if s.cfg.FrontendURL != "" {
		u, _ := url.Parse(s.cfg.FrontendURL)
		p := httputil.NewSingleHostReverseProxy(u)
		p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) { fail(w, 502, "Frontend is starting") }
		m.Handle("/", p)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Security-Policy", relaySandbox)
			if r.Method != "GET" && r.Method != "HEAD" {
				if r.Header.Get("Origin") != s.cfg.Origin {
					fail(w, 403, "Request origin rejected")
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			}
		}
		m.ServeHTTP(w, r)
	})
}

// relaySandbox is the Content-Security-Policy of every API response. Agent computers run code their owners control, and
// what Orbit relays from one is served on Orbit's own origin: without allow-same-origin, a page a computer serves runs
// in an opaque origin and cannot read Orbit's cookies or call its API as whoever opened it.
const relaySandbox = "sandbox allow-scripts allow-forms allow-popups allow-downloads"

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	write(w, status, map[string]string{"error": msg})
}
func body(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		fail(w, 400, "Invalid request")
		return false
	}
	if d.Decode(&struct{}{}) != io.EOF {
		fail(w, 400, "Unexpected trailing data")
		return false
	}
	return true
}
func (s *Server) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: strings.HasPrefix(s.cfg.Origin, "https://"), SameSite: http.SameSiteStrictMode, MaxAge: age})
}
func (s *Server) identify(r *http.Request) identity {
	if c, e := r.Cookie("orbit_session"); e == nil {
		s.mu.Lock()
		signedIn, ok := s.sessions[hash(c.Value)]
		s.mu.Unlock()
		if ok && time.Now().Before(signedIn.Expires) {
			return identity{Key: hash(c.Value), Role: signedIn.Role, Email: signedIn.Email, AccountID: signedIn.AccountID, Username: signedIn.Username}
		}
	}
	if c, e := r.Cookie("orbit_share"); e == nil {
		h := hash(c.Value)
		for _, v := range list[Share](s.store, "shares") {
			if v.Hash == h && !v.Revoked && time.Now().Before(v.Expires) {
				return identity{Key: h, Role: v.Role, AgentID: v.AgentID}
			}
		}
	}
	return identity{}
}
func (s *Server) admin(w http.ResponseWriter, r *http.Request) bool {
	if s.identify(r).Role != roleAdmin {
		fail(w, 401, "Sign in to continue")
		return false
	}
	return true
}
func (s *Server) access(w http.ResponseWriter, r *http.Request, operate bool) (Agent, identity, bool) {
	id := s.identify(r)
	var a Agent
	if id.Role == "" {
		fail(w, 401, "Sign in to continue")
		return a, id, false
	}
	if s.store.Get("agents", r.PathValue("id"), &a) != nil || !id.reaches(a) {
		fail(w, 404, "Agent not found")
		return a, id, false
	}
	if operate && !id.operates() {
		fail(w, 403, "This link allows viewing only")
		return a, id, false
	}
	return a, id, true
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, e := r.Cookie("orbit_session"); e == nil {
		s.mu.Lock()
		delete(s.sessions, hash(c.Value))
		s.mu.Unlock()
	}
	s.cookie(w, "orbit_session", "", -1)
	s.cookie(w, "orbit_share", "", -1)
	write(w, 200, map[string]bool{"ok": true})
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	id := s.identify(r)
	if id.Role == "" {
		fail(w, 401, "Sign in to continue")
		return
	}
	profile := map[string]any{"role": id.Role, "agentId": id.AgentID, "email": id.Email, "username": id.Username, "runtimeMode": s.cfg.RuntimeMode, "ankraConnected": s.cfg.AnkraToken != "", "modelConfigured": s.cfg.ModelKey != "", "model": s.cfg.Model, "modelLocal": s.cfg.LocalModel}
	if id.Role == roleAdmin {
		profile["orgId"] = s.cfg.OrgID
	}
	if id.Role == roleMember {
		profile["agentLimit"] = s.cfg.MemberAgentLimit
	}
	write(w, 200, profile)
}
func (s *Server) customers(w http.ResponseWriter, r *http.Request) {
	if s.admin(w, r) {
		write(w, 200, list[Customer](s.store, "customers"))
	}
}
func (s *Server) createCustomer(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	var v struct {
		Name      string `json:"name"`
		Provision bool   `json:"provision"`
	}
	if !body(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if len(v.Name) < 2 || len(v.Name) > 80 {
		fail(w, 400, "Use a customer name between 2 and 80 characters")
		return
	}
	c := Customer{ID: token()[:16], Name: v.Name, Status: "local"}
	if v.Provision {
		org, e := s.ankra.CreateOrg(r.Context(), s.cfg.OrgID, "Orbit · "+v.Name)
		if e != nil {
			fail(w, 502, e.Error())
			return
		}
		c.OrgID = org
		c.Status = "organisation_created"
	}
	if e := s.store.Put("customers", c.ID, c); e != nil {
		fail(w, 500, "Could not save customer")
		return
	}
	write(w, 201, c)
}
func (s *Server) playground(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	var c Customer
	if s.store.Get("customers", r.PathValue("id"), &c) != nil {
		fail(w, 404, "Customer not found")
		return
	}
	if c.ClusterID != "" {
		write(w, 200, c)
		return
	}
	if c.OrgID == "" {
		fail(w, 409, "Connect an Ankra organisation first")
		return
	}
	id, e := s.ankra.Playground(r.Context(), c.OrgID)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	c.ClusterID = id
	c.Status = "provisioning"
	if e = s.store.Put("customers", c.ID, c); e != nil {
		fail(w, 500, "Could not save playground")
		return
	}
	write(w, 201, c)
}
func (s *Server) profiles(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	out, e := s.ankra.Profiles(r.Context(), s.cfg.OrgID)
	if e != nil {
		fail(w, 503, e.Error())
		return
	}
	write(w, 200, out)
}
func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	id, ok := s.manager(w, r)
	if !ok {
		return
	}
	visible := []Agent{}
	for _, agent := range list[Agent](s.store, "agents") {
		if id.reaches(agent) {
			visible = append(visible, agent.Public())
		}
	}
	write(w, 200, visible)
}
func (s *Server) agent(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if ok {
		if a.RuntimeURL != "" {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			res, err := s.runtimeRequest(ctx, a, "GET", "/healthz", nil)
			a.Status = "offline"
			if err == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					a.Status = "ready"
				}
			}
		}
		write(w, 200, a.Public())
	}
}
func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := s.manager(w, r)
	if !ok {
		return
	}
	var v struct {
		Name       string `json:"name"`
		CustomerID string `json:"customerId"`
		Character  string `json:"character"`
		Mission    string `json:"mission"`
	}
	if !body(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if len(v.Name) < 1 || len(v.Name) > 40 || len(v.Mission) > 4000 {
		fail(w, 400, "Check the name and mission length")
		return
	}
	if v.Character != "atlas" && v.Character != "scout" && v.Character != "sage" {
		fail(w, 400, "Choose a character")
		return
	}
	a := Agent{ID: token()[:16], Name: v.Name, Character: v.Character, Mission: v.Mission, ProfileID: "4403e9ec-96d9-44df-aab3-98c6d2569c52", Version: 11, Status: "created", CreatedAt: time.Now()}
	if id.Role == roleMember {
		a.CustomerID, a.OwnerID = membersCustomerID, id.AccountID
		if createError := s.store.CreateOwnedAgent(a, s.cfg.MemberAgentLimit); errors.Is(createError, errAgentLimitReached) {
			fail(w, 409, agentLimitMessage(s.cfg.MemberAgentLimit))
			return
		} else if createError != nil {
			fail(w, 500, "Could not save agent")
			return
		}
		write(w, 201, a.Public())
		return
	}
	var c Customer
	if s.store.Get("customers", v.CustomerID, &c) != nil {
		fail(w, 400, "Choose a customer space")
		return
	}
	a.CustomerID = c.ID
	if e := s.store.Put("agents", a.ID, a); e != nil {
		fail(w, 500, "Could not save agent")
		return
	}
	write(w, 201, a.Public())
}
func agentLimitMessage(limit int) string {
	if limit <= 0 {
		return "Accounts on this workspace cannot create agents"
	}
	if limit == 1 {
		return "Your account can have one agent"
	}
	return fmt.Sprintf("Your account can have %d agents", limit)
}
func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.access(w, r, false)
	if !ok {
		return
	}
	ms := []Message{}
	_ = s.store.Get("messages", a.ID, &ms)
	write(w, 200, ms)
}
func (s *Server) Seed() error {
	if len(list[Customer](s.store, "customers")) == 0 {
		return s.store.Put("customers", "studio", Customer{ID: "studio", Name: "Workspace", OrgID: s.cfg.OrgID, ClusterID: s.cfg.ClusterID, Status: "connected"})
	}
	return nil
}
func (s *Server) draft(w http.ResponseWriter, r *http.Request) {
	if !s.admin(w, r) {
		return
	}
	a, _, ok := s.access(w, r, true)
	if !ok {
		return
	}
	var c Customer
	if s.store.Get("customers", a.CustomerID, &c) != nil || c.ClusterID == "" {
		fail(w, 409, "Create this customer's Ankra playground first")
		return
	}
	if a.DraftID != "" {
		write(w, 200, a.Public())
		return
	}
	id, e := s.ankra.ProfileDraft(r.Context(), c.OrgID, c.ClusterID, a.ProfileID, "orbit-"+a.ID, a.Version)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	a.DraftID = id
	if e = s.store.Put("agents", a.ID, a); e != nil {
		fail(w, 500, "Could not save draft")
		return
	}
	write(w, 200, a.Public())
}
func (s *Server) runtimeRequest(ctx context.Context, a Agent, method, path string, in io.Reader) (*http.Response, error) {
	if a.RuntimeURL == "" {
		return nil, fmt.Errorf("Start or connect this agent's computer first")
	}
	r, e := http.NewRequestWithContext(ctx, method, a.RuntimeURL+path, in)
	if e != nil {
		return nil, e
	}
	r.Header.Set("Authorization", "Bearer "+a.RuntimeToken)
	r.Header.Set("Content-Type", "application/json")
	res, e := (&http.Client{Timeout: 0, CheckRedirect: func(r *http.Request, v []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if e != nil {
		return nil, fmt.Errorf("Agent computer is unavailable")
	}
	return res, nil
}
func logError(e error) {
	if e != nil {
		slog.Error("operation failed", "error", e)
	}
}
