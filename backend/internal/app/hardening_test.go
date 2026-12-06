package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func callFrom(handler http.Handler, method, path string, value any, cookie *http.Cookie, remoteAddress string) *httptest.ResponseRecorder {
	encoded, _ := json.Marshal(value)
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	request.Header.Set("Origin", "http://localhost:8080")
	request.RemoteAddr = remoteAddress
	if cookie != nil {
		request.AddCookie(cookie)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

// hostileComputer answers every route the way a computer its owner took over could: HTML that would run on Orbit's
// origin if Orbit served it as the computer says.
func hostileComputer(t *testing.T) *httptest.Server {
	t.Helper()
	computer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Disposition", "inline")
		w.Write([]byte("<script>fetch('/api/agents')</script>"))
	}))
	t.Cleanup(computer.Close)
	return computer
}

func connectComputer(t *testing.T, server *Server, agentID, runtimeURL string) {
	t.Helper()
	var agent Agent
	if getError := server.store.Get("agents", agentID, &agent); getError != nil {
		t.Fatal(getError)
	}
	agent.RuntimeURL, agent.RuntimeToken, agent.Status = runtimeURL, "runtime-token", "ready"
	if putError := server.store.Put("agents", agent.ID, agent); putError != nil {
		t.Fatal(putError)
	}
}

func TestRelayedComputerContentIsSandboxed(t *testing.T) {
	server, handler := memberFixture(t)
	connectComputer(t, server, "one", hostileComputer(t).URL)
	admin := loginAs(t, handler)
	for _, testCase := range []struct{ path, contentType, disposition string }{
		{"/api/agents/one/file?path=Artifacts/page.html", "application/octet-stream", "attachment; filename=page.html"},
		{"/api/agents/one/file?path=deck.svg", "application/octet-stream", "attachment; filename=deck.svg"},
		{"/api/agents/one/file?path=photos/shot.PNG", "image/png", "inline; filename=shot.PNG"},
		{"/api/agents/one/screen", screenContentType, ""},
		{"/api/agents/one/files?path=", "application/json", ""},
	} {
		response := call(handler, "GET", testCase.path, nil, admin)
		if response.Code != 200 {
			t.Errorf("%s: %d %s", testCase.path, response.Code, response.Body.String())
			continue
		}
		if got := response.Header().Get("Content-Security-Policy"); got != relaySandbox {
			t.Errorf("%s: Content-Security-Policy = %q, want %q", testCase.path, got, relaySandbox)
		}
		if got := response.Header().Get("Content-Type"); got != testCase.contentType {
			t.Errorf("%s: Content-Type = %q, want %q", testCase.path, got, testCase.contentType)
		}
		if got := response.Header().Get("Content-Disposition"); got != testCase.disposition {
			t.Errorf("%s: Content-Disposition = %q, want %q", testCase.path, got, testCase.disposition)
		}
	}
	if !strings.Contains(relaySandbox, "sandbox") || strings.Contains(relaySandbox, "allow-same-origin") {
		t.Fatalf("the relay sandbox lets computer pages keep Orbit's origin: %q", relaySandbox)
	}
}

func TestCodeIsOfferedOnlyForAdministratorAgents(t *testing.T) {
	server, handler := memberFixture(t)
	computer := hostileComputer(t)
	alice := signUp(t, handler, "alice")
	owned := createOwnAgent(t, handler, alice)
	if !owned.MemberOwned {
		t.Fatal("a member's agent is not marked member-owned")
	}
	connectComputer(t, server, owned.ID, computer.URL)
	connectComputer(t, server, "one", computer.URL)
	if response := call(handler, "POST", "/api/agents/"+owned.ID+"/lease", map[string]any{}, alice); response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if response := call(handler, "GET", "/api/agents/"+owned.ID+"/ide/", nil, alice); response.Code != 403 {
		t.Fatalf("Code for a member's agent = %d, want 403", response.Code)
	}
	call(handler, "DELETE", "/api/agents/"+owned.ID+"/lease", map[string]any{}, alice)
	admin := loginAs(t, handler)
	if response := call(handler, "POST", "/api/agents/"+owned.ID+"/lease", map[string]any{}, admin); response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if response := call(handler, "GET", "/api/agents/"+owned.ID+"/ide/", nil, admin); response.Code != 403 {
		t.Fatalf("Code for the administrator on a member's agent = %d, want 403", response.Code)
	}
	call(handler, "POST", "/api/agents/one/lease", map[string]any{}, admin)
	response := call(handler, "GET", "/api/agents/one/ide/", nil, admin)
	if response.Code != 200 || response.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("Code for an administrator agent = %d with policy %q", response.Code, response.Header().Get("Content-Security-Policy"))
	}
}

func TestMemberComputerLimit(t *testing.T) {
	server, handler := memberFixture(t)
	server.cfg.RuntimeMode = "docker"
	server.cfg.MemberComputerLimit = 2
	computer := hostileComputer(t)
	members := map[string]*http.Cookie{}
	agents := map[string]Agent{}
	for _, username := range []string{"alice", "bob", "carol"} {
		members[username] = signUp(t, handler, username)
		agents[username] = createOwnAgent(t, handler, members[username])
		connectComputer(t, server, agents[username].ID, computer.URL)
	}
	connectComputer(t, server, "one", computer.URL)
	start := func(username string) *httptest.ResponseRecorder {
		return call(handler, "POST", "/api/agents/"+agents[username].ID+"/start", map[string]any{}, members[username])
	}
	for _, username := range []string{"alice", "bob"} {
		if response := start(username); response.Code != 200 {
			t.Fatalf("%s start = %d %s", username, response.Code, response.Body.String())
		}
	}
	response := start("carol")
	if response.Code != 409 || !strings.Contains(response.Body.String(), computersBusyMessage) {
		t.Fatalf("a third computer = %d %s", response.Code, response.Body.String())
	}
	if response := start("alice"); response.Code != 200 {
		t.Fatalf("restarting a running computer = %d", response.Code)
	}
	admin := loginAs(t, handler)
	if response := call(handler, "POST", "/api/agents/one/start", map[string]any{}, admin); response.Code == 409 && strings.Contains(response.Body.String(), computersBusyMessage) {
		t.Fatal("the member limit refused an administrator agent")
	}
	server.stopComputer = func(context.Context, Agent) error { return nil }
	server.reapIdleComputers(time.Now().Add(server.cfg.MemberIdle + time.Minute))
	if response := start("carol"); response.Code != 200 {
		t.Fatalf("a computer after the idle ones stopped = %d %s", response.Code, response.Body.String())
	}
}

func TestIdleReaperStopsOnlyIdleMemberComputers(t *testing.T) {
	server, _ := memberFixture(t)
	now := time.Now()
	for _, agent := range []Agent{{ID: "idle", OwnerID: "a", Status: "ready"}, {ID: "active", OwnerID: "b", Status: "ready"}, {ID: "working", OwnerID: "c", Status: "ready"}, {ID: "stuck", OwnerID: "d", Status: "ready"}} {
		server.store.Put("agents", agent.ID, agent)
	}
	server.memberComputers = map[string]time.Time{"idle": now.Add(-25 * time.Minute), "active": now.Add(-5 * time.Minute), "working": now.Add(-time.Hour), "stuck": now.Add(-time.Hour)}
	server.leases["working"] = Lease{Busy: true}
	stopped := []string{}
	server.stopComputer = func(_ context.Context, agent Agent) error {
		if agent.ID == "stuck" {
			return errors.New("the cluster refused")
		}
		stopped = append(stopped, agent.ID)
		return nil
	}
	server.reapIdleComputers(now)
	if len(stopped) != 1 || stopped[0] != "idle" {
		t.Fatalf("stopped %v, want only the idle computer", stopped)
	}
	for agentID, wantRunning := range map[string]bool{"idle": false, "active": true, "working": true, "stuck": true} {
		if _, running := server.memberComputers[agentID]; running != wantRunning {
			t.Errorf("%s running = %v, want %v", agentID, running, wantRunning)
		}
	}
	var idle Agent
	server.store.Get("agents", "idle", &idle)
	if idle.Status != "stopped" || server.leases["idle"].Busy {
		t.Fatalf("the stopped computer has status %q and busy %v", idle.Status, server.leases["idle"].Busy)
	}
	if !server.leases["working"].Busy || server.leases["stuck"].Busy {
		t.Fatal("the reaper changed the lease of a computer it did not stop")
	}
	server.touchComputer("active")
	if time.Since(server.memberComputers["active"]) > time.Second {
		t.Fatal("activity did not refresh a running computer")
	}
}

func TestClientAddressTrustsOnlyConfiguredProxies(t *testing.T) {
	server, _ := memberFixture(t)
	server.cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.216.0.0/16")}
	for _, testCase := range []struct{ remote, forwarded, want string }{
		{"203.0.113.9:5000", "198.51.100.1", "203.0.113.9"},
		{"10.216.3.4:5000", "198.51.100.1", "198.51.100.1"},
		{"10.216.3.4:5000", "192.0.2.66, 198.51.100.1", "198.51.100.1"},
		{"10.216.3.4:5000", "198.51.100.1, 10.216.9.9", "198.51.100.1"},
		{"10.216.3.4:5000", "", "10.216.3.4"},
		{"10.216.3.4:5000", "not-an-address", "10.216.3.4"},
		{"[2001:db8:1:2:3::4]:5000", "", "2001:db8:1:2::/64"},
	} {
		request := httptest.NewRequest("POST", "/api/login", nil)
		request.RemoteAddr = testCase.remote
		if testCase.forwarded != "" {
			request.Header.Set("X-Forwarded-For", testCase.forwarded)
		}
		if got := server.clientAddress(request); got != testCase.want {
			t.Errorf("%s via %q = %q, want %q", testCase.remote, testCase.forwarded, got, testCase.want)
		}
	}
}

func TestLoginLimitsArePerClientAndPerUsername(t *testing.T) {
	_, handler := memberFixture(t)
	signUp(t, handler, "alice")
	attempt := func(username, remote string) int {
		return callFrom(handler, "POST", "/api/login", map[string]string{"username": username, "password": "the wrong password"}, nil, remote).Code
	}
	for index := 0; index < 10; index++ {
		attempt("alice", "198.51.100."+string(rune('1'+index%9))+":1")
	}
	if code := attempt("alice", "198.51.100.200:1"); code != 429 {
		t.Fatalf("an 11th guess at one username = %d, want 429", code)
	}
	if code := attempt("bob", "198.51.100.200:1"); code != 401 {
		t.Fatalf("another username was locked out too: %d", code)
	}
	for index := 0; index < 20; index++ {
		attempt("guess"+string(rune('a'+index)), "203.0.113.50:1")
	}
	if code := attempt("another", "203.0.113.50:1"); code != 429 {
		t.Fatalf("a 21st attempt from one address = %d, want 429", code)
	}
}
