package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func memberFixture(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	passwordHashCost = bcrypt.MinCost
	server, handler := fixture(t)
	server.cfg.SignupEnabled = true
	server.cfg.MemberAgentLimit = 1
	server.cfg.MemberComputerLimit = 3
	server.cfg.MemberIdle = 20 * time.Minute
	return server, handler
}

func signUp(t *testing.T, handler http.Handler, username string) *http.Cookie {
	t.Helper()
	response := call(handler, "POST", "/api/signup", map[string]string{"username": username, "password": "a long enough password"}, nil)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	return response.Result().Cookies()[0]
}

func createOwnAgent(t *testing.T, handler http.Handler, cookie *http.Cookie) Agent {
	t.Helper()
	response := call(handler, "POST", "/api/agents", map[string]string{"name": "Mine", "character": "atlas", "customerId": "studio"}, cookie)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body.String())
	}
	var agent Agent
	if decodeError := json.Unmarshal(response.Body.Bytes(), &agent); decodeError != nil {
		t.Fatal(decodeError)
	}
	return agent
}

func TestSignupCreatesAHashedAccountAndAMemberSession(t *testing.T) {
	server, handler := memberFixture(t)
	cookie := signUp(t, handler, "  Alice.Example ")
	var profile map[string]any
	json.Unmarshal(call(handler, "GET", "/api/me", nil, cookie).Body.Bytes(), &profile)
	if profile["role"] != roleMember || profile["username"] != "alice.example" || profile["agentLimit"] != float64(1) {
		t.Fatalf("profile = %+v", profile)
	}
	var account Account
	if getError := server.store.Get("accounts", "alice.example", &account); getError != nil {
		t.Fatal(getError)
	}
	if strings.Contains(account.PasswordHash, "a long enough password") || bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte("a long enough password")) != nil {
		t.Fatal("the password is not stored as a bcrypt hash")
	}
	if cookie.SameSite != http.SameSiteStrictMode || !cookie.HttpOnly {
		t.Fatal("insecure session cookie")
	}
}

func TestSignupValidatesAndKeepsUsernamesUnique(t *testing.T) {
	_, handler := memberFixture(t)
	signUp(t, handler, "alice")
	for _, testCase := range []struct {
		username, password string
		want               int
	}{
		{"ALICE", "a long enough password", 409},
		{"al", "a long enough password", 400},
		{strings.Repeat("a", 33), "a long enough password", 400},
		{"alice smith", "a long enough password", 400},
		{"alice@example", "a long enough password", 400},
		{"bob", "too short", 400},
		{"bob", strings.Repeat("x", 73), 400},
	} {
		if response := call(handler, "POST", "/api/signup", map[string]string{"username": testCase.username, "password": testCase.password}, nil); response.Code != testCase.want {
			t.Errorf("signup %q: got %d want %d (%s)", testCase.username, response.Code, testCase.want, response.Body.String())
		}
	}
}

func TestLoginAcceptsAccountsAndTheWorkspacePassword(t *testing.T) {
	_, handler := memberFixture(t)
	signUp(t, handler, "alice")
	response := call(handler, "POST", "/api/login", map[string]string{"username": "Alice", "password": "a long enough password"}, nil)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var profile map[string]any
	json.Unmarshal(call(handler, "GET", "/api/me", nil, response.Result().Cookies()[0]).Body.Bytes(), &profile)
	if profile["role"] != roleMember || profile["username"] != "alice" {
		t.Fatalf("profile = %+v", profile)
	}
	for _, attempt := range []map[string]string{
		{"username": "alice", "password": "the wrong password"},
		{"username": "nobody", "password": "a long enough password"},
		{"username": "", "password": "a long enough password"},
		{"password": "not the workspace password"},
	} {
		failed := call(handler, "POST", "/api/login", attempt, nil)
		if failed.Code != 401 || !strings.Contains(failed.Body.String(), incorrectCredentials) {
			t.Errorf("login %v: %d %s", attempt, failed.Code, failed.Body.String())
		}
	}
	admin := call(handler, "POST", "/api/login", map[string]string{"username": "", "password": "long-development-password"}, nil)
	if admin.Code != 200 {
		t.Fatal(admin.Code)
	}
	json.Unmarshal(call(handler, "GET", "/api/me", nil, admin.Result().Cookies()[0]).Body.Bytes(), &profile)
	if profile["role"] != roleAdmin {
		t.Fatalf("workspace password gave %+v", profile)
	}
}

func TestSignupCanBeSwitchedOffAndIsRateLimited(t *testing.T) {
	server, handler := memberFixture(t)
	server.cfg.SignupEnabled = false
	if response := call(handler, "POST", "/api/signup", map[string]string{"username": "alice", "password": "a long enough password"}, nil); response.Code != 403 {
		t.Fatal(response.Code)
	}
	if options := call(handler, "GET", "/api/auth/options", nil, nil).Body.String(); !strings.Contains(options, `"signup":false`) {
		t.Fatal(options)
	}
	server.cfg.SignupEnabled = true
	limited := 0
	for attempt := 0; attempt < 22; attempt++ {
		if callFrom(handler, "POST", "/api/signup", map[string]string{"username": "x", "password": "short"}, nil, "198.51.100.7:4000").Code == 429 {
			limited++
		}
	}
	if limited != 2 {
		t.Fatalf("%d of 22 signups from one address were limited, want 2", limited)
	}
	if response := callFrom(handler, "POST", "/api/signup", map[string]string{"username": "x", "password": "short"}, nil, "198.51.100.8:4000"); response.Code != 400 {
		t.Fatalf("another address was limited too: %d", response.Code)
	}
}

func TestMemberAgentLimitAndOwnership(t *testing.T) {
	server, handler := memberFixture(t)
	alice := signUp(t, handler, "alice")
	agent := createOwnAgent(t, handler, alice)
	var stored Agent
	server.store.Get("agents", agent.ID, &stored)
	var account Account
	server.store.Get("accounts", "alice", &account)
	if stored.OwnerID != account.ID || stored.CustomerID != membersCustomerID || agent.OwnerID != "" {
		t.Fatalf("stored = %+v, returned = %+v", stored, agent)
	}
	if response := call(handler, "POST", "/api/agents", map[string]string{"name": "Second", "character": "sage"}, alice); response.Code != 409 {
		t.Fatal(response.Code, response.Body.String())
	}
	server.cfg.MemberAgentLimit = 2
	createOwnAgent(t, handler, alice)
	bob := signUp(t, handler, "bob")
	createOwnAgent(t, handler, bob)
	var listed []Agent
	json.Unmarshal(call(handler, "GET", "/api/agents", nil, alice).Body.Bytes(), &listed)
	if len(listed) != 2 {
		t.Fatalf("alice sees %d agents, want her 2", len(listed))
	}
	for _, item := range listed {
		var owned Agent
		server.store.Get("agents", item.ID, &owned)
		if owned.OwnerID != account.ID {
			t.Fatalf("alice sees %s, which she does not own", item.ID)
		}
	}
	json.Unmarshal(call(handler, "GET", "/api/agents", nil, loginAs(t, handler)).Body.Bytes(), &listed)
	if len(listed) != 5 {
		t.Fatalf("the administrator sees %d agents, want all 5", len(listed))
	}
}

// TestMemberCannotReachAnotherAccountsAgent is the isolation boundary of open signup: every agent route refuses a
// member for an agent another account owns, and for agents an administrator created, without contacting the computer.
func TestMemberCannotReachAnotherAccountsAgent(t *testing.T) {
	server, handler := memberFixture(t)
	computer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("another account's request reached the computer: %s %s", r.Method, r.URL.Path)
	}))
	defer computer.Close()
	alice := signUp(t, handler, "alice")
	owned := createOwnAgent(t, handler, alice)
	var stored Agent
	server.store.Get("agents", owned.ID, &stored)
	stored.RuntimeURL, stored.RuntimeToken = computer.URL, "alice-runtime-token"
	server.store.Put("agents", stored.ID, stored)
	server.store.Append(stored.ID, Message{Role: "user", Content: "alice's secret task"})
	share := call(handler, "POST", "/api/agents/"+owned.ID+"/shares", map[string]any{"role": "view", "hours": 1}, alice)
	if share.Code != 201 {
		t.Fatal(share.Code, share.Body.String())
	}
	var issued map[string]string
	json.Unmarshal(share.Body.Bytes(), &issued)

	bob := signUp(t, handler, "bob")
	for _, agentID := range []string{owned.ID, "one", "two"} {
		base := "/api/agents/" + agentID
		for _, route := range []struct {
			method, path string
			want         int
		}{
			{"GET", base, 404},
			{"POST", base + "/start", 404},
			{"POST", base + "/connect", 401},
			{"POST", base + "/draft", 401},
			{"GET", base + "/messages", 404},
			{"DELETE", base + "/messages", 404},
			{"GET", base + "/steps?since=2026-01-01T00:00:00Z", 404},
			{"GET", base + "/steps/00000000000000aa/shot", 404},
			{"POST", base + "/chat", 404},
			{"POST", base + "/stop", 404},
			{"GET", base + "/lease", 404},
			{"POST", base + "/lease", 404},
			{"DELETE", base + "/lease", 404},
			{"GET", base + "/screen", 404},
			{"GET", base + "/activity", 404},
			{"POST", base + "/input", 404},
			{"GET", base + "/stream", 404},
			{"GET", base + "/control", 404},
			{"GET", base + "/terminal", 404},
			{"GET", base + "/files", 404},
			{"GET", base + "/file?path=notes.txt", 404},
			{"GET", base + "/ide/", 404},
			{"GET", base + "/shares", 404},
			{"POST", base + "/shares", 404},
			{"DELETE", base + "/shares/" + issued["id"], 404},
		} {
			response := call(handler, route.method, route.path, map[string]any{"message": "hello", "role": "control", "hours": 1}, bob)
			if response.Code != route.want {
				t.Errorf("bob %s %s: got %d want %d", route.method, route.path, response.Code, route.want)
			}
			if strings.Contains(response.Body.String(), "alice") {
				t.Errorf("bob %s %s leaked alice's data: %s", route.method, route.path, response.Body.String())
			}
		}
	}
	for _, route := range []struct{ method, path string }{{"GET", "/api/customers"}, {"POST", "/api/customers"}, {"GET", "/api/profiles"}, {"POST", "/api/customers/studio/playground"}} {
		if response := call(handler, route.method, route.path, map[string]any{}, bob); response.Code != 401 {
			t.Errorf("bob %s %s: got %d want 401", route.method, route.path, response.Code)
		}
	}
	var revoked Share
	server.store.Get("shares", issued["id"], &revoked)
	if revoked.Revoked {
		t.Fatal("bob revoked alice's invitation")
	}
	var listed []Agent
	json.Unmarshal(call(handler, "GET", "/api/agents", nil, bob).Body.Bytes(), &listed)
	if len(listed) != 0 {
		t.Fatalf("bob sees %+v", listed)
	}
}

func TestMemberOperatesAndSharesOwnAgent(t *testing.T) {
	_, handler := memberFixture(t)
	alice := signUp(t, handler, "alice")
	owned := createOwnAgent(t, handler, alice)
	base := "/api/agents/" + owned.ID
	for _, route := range []struct {
		method, path string
		want         int
	}{
		{"GET", base, 200},
		{"GET", base + "/messages", 200},
		{"POST", base + "/lease", 200},
		{"DELETE", base + "/lease", 200},
		{"GET", base + "/activity", 200},
		{"GET", base + "/shares", 200},
	} {
		if response := call(handler, route.method, route.path, map[string]any{}, alice); response.Code != route.want {
			t.Errorf("alice %s %s: got %d want %d", route.method, route.path, response.Code, route.want)
		}
	}
	share := call(handler, "POST", base+"/shares", map[string]any{"role": "view", "hours": 1}, alice)
	if share.Code != 201 {
		t.Fatal(share.Code, share.Body.String())
	}
	var issued map[string]string
	json.Unmarshal(share.Body.Bytes(), &issued)
	link, _ := url.Parse(issued["url"])
	fragment, _ := url.ParseQuery(link.Fragment)
	exchanged := call(handler, "POST", "/api/share-session", map[string]string{"token": fragment.Get("share")}, nil)
	viewer := exchanged.Result().Cookies()[0]
	if response := call(handler, "GET", base, nil, viewer); response.Code != 200 {
		t.Fatalf("the invited viewer got %d", response.Code)
	}
	if response := call(handler, "GET", "/api/agents/one", nil, viewer); response.Code != 404 {
		t.Fatalf("alice's invitation reached another agent: %d", response.Code)
	}
	if response := call(handler, "DELETE", base+"/shares/"+issued["id"], map[string]any{}, alice); response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if response := call(handler, "GET", base, nil, viewer); response.Code != 401 {
		t.Fatalf("a revoked invitation still works: %d", response.Code)
	}
}
