package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	db, e := OpenStore(filepath.Join(t.TempDir(), "orbit.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	s := New(db, Config{Password: "long-development-password", Origin: "http://localhost:8080"})
	if e = s.Seed(); e != nil {
		t.Fatal(e)
	}
	for _, a := range []Agent{{ID: "one", CustomerID: "studio", Name: "Atlas", RuntimeToken: "secret-runtime-token"}, {ID: "two", CustomerID: "other", Name: "Scout"}} {
		if e = s.store.Put("agents", a.ID, a); e != nil {
			t.Fatal(e)
		}
	}
	return s, s.Handler()
}
func call(h http.Handler, method, path string, v any, cookie *http.Cookie) *httptest.ResponseRecorder {
	b, _ := json.Marshal(v)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Origin", "http://localhost:8080")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func loginAs(t *testing.T, h http.Handler) *http.Cookie {
	t.Helper()
	w := call(h, "POST", "/api/login", map[string]string{"password": "long-development-password"}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	return w.Result().Cookies()[0]
}
func guest(t *testing.T, h http.Handler, admin *http.Cookie, role string) (*http.Cookie, string) {
	t.Helper()
	w := call(h, "POST", "/api/agents/one/shares", map[string]any{"role": role, "hours": 1}, admin)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var out map[string]string
	json.Unmarshal(w.Body.Bytes(), &out)
	u, _ := url.Parse(out["url"])
	v, _ := url.ParseQuery(u.Fragment)
	w = call(h, "POST", "/api/share-session", map[string]string{"token": v.Get("share")}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	return w.Result().Cookies()[0], out["id"]
}
func TestAuthCSRFAndSecretProjection(t *testing.T) {
	_, h := fixture(t)
	if w := call(h, "GET", "/api/agents", nil, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	admin := loginAs(t, h)
	w := call(h, "GET", "/api/agents", nil, admin)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-runtime-token") {
		t.Fatal(w.Code, w.Body.String())
	}
	r := httptest.NewRequest("POST", "/api/agents", strings.NewReader(`{}`))
	r.AddCookie(admin)
	r.Header.Set("Origin", "https://evil.example")
	bad := httptest.NewRecorder()
	h.ServeHTTP(bad, r)
	if bad.Code != 403 {
		t.Fatal(bad.Code)
	}
	if !admin.HttpOnly || admin.SameSite != http.SameSiteStrictMode {
		t.Fatal("insecure cookie")
	}
}

func TestStartRepairsPersistedStatusOfHealthyComputer(t *testing.T) {
	s, h := fixture(t)
	s.cfg.RuntimeMode = "docker"
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Header.Get("Authorization") != "Bearer secret-runtime-token" {
			t.Errorf("unexpected runtime request: %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	}))
	defer runtime.Close()
	var agent Agent
	if err := s.store.Get("agents", "one", &agent); err != nil {
		t.Fatal(err)
	}
	agent.RuntimeURL = runtime.URL
	agent.Status = "starting"
	agent.Error = "Previous startup timed out"
	if err := s.store.Put("agents", agent.ID, agent); err != nil {
		t.Fatal(err)
	}
	admin := loginAs(t, h)
	w := call(h, "POST", "/api/agents/one/start", map[string]any{}, admin)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	agent = Agent{}
	if err := s.store.Get("agents", "one", &agent); err != nil {
		t.Fatal(err)
	}
	if agent.Status != "ready" || agent.Error != "" || agent.RuntimeToken != "secret-runtime-token" {
		t.Fatal("reconnect did not persist readiness or preserve the runtime credential")
	}
	if w := call(h, "GET", "/api/agents", nil, admin); !strings.Contains(w.Body.String(), `"status":"ready"`) {
		t.Fatal("agent list did not reflect the recovered computer")
	}
}
func TestSharedViewerCannotCrossAgentOrControl(t *testing.T) {
	_, h := fixture(t)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/api/agents/one", 200}, {"GET", "/api/agents/two", 404}, {"GET", "/api/agents", 401}, {"GET", "/api/customers", 401}, {"POST", "/api/agents/one/lease", 403}, {"POST", "/api/agents/one/input", 403}, {"POST", "/api/agents/one/chat", 403}, {"POST", "/api/agents/one/shares", 401}, {"POST", "/api/agents/one/connect", 401}} {
		if w := call(h, tc.method, tc.path, map[string]any{}, viewer); w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}
func TestExclusiveLeaseAndRevocation(t *testing.T) {
	s, h := fixture(t)
	admin := loginAs(t, h)
	controller, shareID := guest(t, h, admin, "control")
	if w := call(h, "POST", "/api/agents/one/lease", map[string]any{}, controller); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := call(h, "POST", "/api/agents/one/lease", map[string]any{}, admin); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if w := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin); w.Code != 409 {
		t.Fatal(w.Code)
	}
	w := call(h, "DELETE", "/api/agents/one/shares/"+shareID, map[string]any{}, admin)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := call(h, "GET", "/api/agents/one", nil, controller); w.Code != 401 {
		t.Fatal(w.Code)
	}
	s.mu.Lock()
	l := s.leases["one"]
	l.Until = time.Now().Add(-time.Second)
	s.leases["one"] = l
	s.mu.Unlock()
	if w := call(h, "POST", "/api/agents/one/lease", map[string]any{}, admin); w.Code != 200 {
		t.Fatal(w.Code)
	}
}
func TestExpiredShareAndLogout(t *testing.T) {
	s, h := fixture(t)
	admin := loginAs(t, h)
	viewer, id := guest(t, h, admin, "view")
	var share Share
	s.store.Get("shares", id, &share)
	share.Expires = time.Now().Add(-time.Second)
	s.store.Put("shares", id, share)
	if w := call(h, "GET", "/api/me", nil, viewer); w.Code != 401 {
		t.Fatal(w.Code)
	}
	call(h, "POST", "/api/logout", map[string]any{}, admin)
	if w := call(h, "GET", "/api/me", nil, admin); w.Code != 401 {
		t.Fatal(w.Code)
	}
}
func TestRuntimeAuthAndChatPersistence(t *testing.T) {
	s, h := fixture(t)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("runtime credential missing")
		}
		switch r.URL.Path {
		case "/healthz":
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/input":
			write(w, 200, map[string]bool{"ok": true})
		case "/activity":
			write(w, 200, map[string]string{})
		case "/steps":
			write(w, 200, []Step{})
		case "/chat":
			write(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Runtime reply"}}}})
		default:
			t.Error("unexpected runtime route")
		}
	}))
	defer runtime.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	a.RuntimeToken = "test-token"
	s.store.Put("agents", a.ID, a)
	admin := loginAs(t, h)
	if w := call(h, "POST", "/api/agents/one/input", map[string]string{"type": "key", "key": "Return"}, admin); w.Code != 409 {
		t.Fatal(w.Code)
	}
	call(h, "POST", "/api/agents/one/lease", map[string]any{}, admin)
	if w := call(h, "POST", "/api/agents/one/input", map[string]string{"type": "key", "key": "Return"}, admin); w.Code != 200 {
		t.Fatal(w.Code)
	}
	call(h, "DELETE", "/api/agents/one/lease", map[string]any{}, admin)
	if w := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitForChat(t, h, admin)
	w := call(h, "GET", "/api/agents/one/messages", nil, admin)
	var msgs []Message
	json.Unmarshal(w.Body.Bytes(), &msgs)
	if len(msgs) != 2 || msgs[1].Content != "Runtime reply" {
		t.Fatal(w.Body.String())
	}
}
func TestStoreSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, e := OpenStore(path)
	if e != nil {
		t.Fatal(e)
	}
	s.Put("customers", "acme", Customer{ID: "acme", Name: "Acme"})
	s.Close()
	s, e = OpenStore(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var c Customer
	if e = s.Get("customers", "acme", &c); e != nil || c.Name != "Acme" {
		t.Fatal(c, e)
	}
}

// waitForChat polls the lease until the agent's task has finished and returns the last lease.
func waitForChat(t *testing.T, h http.Handler, cookie *http.Cookie) Lease {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var lease Lease
		json.Unmarshal(call(h, "GET", "/api/agents/one/lease", nil, cookie).Body.Bytes(), &lease)
		if !lease.Run {
			return lease
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the chat task did not finish")
	return Lease{}
}

func chatFixture(t *testing.T, runtime http.HandlerFunc) (http.Handler, *http.Cookie) {
	t.Helper()
	s, h := fixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/activity":
			write(w, 200, map[string]string{})
		case "/steps":
			write(w, 200, []Step{})
		default:
			runtime(w, r)
		}
	}))
	t.Cleanup(server.Close)
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL, a.RuntimeToken = server.URL, "test-token"
	s.store.Put("agents", a.ID, a)
	return h, loginAs(t, h)
}

func TestChatOutlivesItsRequestForASlowModel(t *testing.T) {
	release := make(chan struct{})
	h, admin := chatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		write(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Slow reply"}}}})
	})

	started := time.Now()
	response := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin)
	if response.Code != 202 || time.Since(started) > time.Second {
		t.Fatalf("chat = %d after %v, want 202 at once", response.Code, time.Since(started))
	}
	var lease Lease
	json.Unmarshal(call(h, "GET", "/api/agents/one/lease", nil, admin).Body.Bytes(), &lease)
	if !lease.Run {
		t.Fatal("the agent should be working while the model answers")
	}
	if again := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "again"}, admin); again.Code != 409 {
		t.Errorf("a second task while working = %d, want 409", again.Code)
	}
	close(release)
	if finished := waitForChat(t, h, admin); finished.ChatError != "" {
		t.Fatalf("chatError = %q", finished.ChatError)
	}
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 2 || messages[0].Content != "hello" || messages[1].Content != "Slow reply" {
		t.Fatalf("messages = %+v", messages)
	}
}

func TestFailedChatReportsItsErrorWithoutAReply(t *testing.T) {
	h, admin := chatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model unavailable", http.StatusBadGateway)
	})

	if response := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin); response.Code != 202 {
		t.Fatal(response.Code)
	}
	finished := waitForChat(t, h, admin)
	if !strings.Contains(finished.ChatError, "Hermes could not complete the task") {
		t.Fatalf("chatError = %q", finished.ChatError)
	}
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 1 || messages[0].Role != "user" {
		t.Fatalf("messages = %+v, want only the question", messages)
	}
}

func TestHandoffFromTheFinishedTaskWaitsForTheNextTask(t *testing.T) {
	var handoffAt time.Time
	s, h := fixture(t)
	computer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/activity":
			write(w, 200, map[string]any{"app": "browser", "handoff": map[string]any{"reason": "Sign in to GitHub", "at": handoffAt}})
		case "/steps":
			write(w, 200, []Step{})
		default:
			write(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Please sign in."}}}})
		}
	}))
	defer computer.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL, a.RuntimeToken = computer.URL, "test-token"
	s.store.Put("agents", a.ID, a)
	admin := loginAs(t, h)
	handoffAt = time.Now().Add(-time.Hour)
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "open my repositories"}, admin)
	if lease := waitForChat(t, h, admin); lease.Handoff != nil {
		t.Fatalf("a hand-off from before the task was shown: %+v", lease.Handoff)
	}
	handoffAt = time.Now().Add(time.Minute)
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "open my repositories"}, admin)
	lease := waitForChat(t, h, admin)
	if lease.Handoff == nil || lease.Handoff.Reason != "Sign in to GitHub" {
		t.Fatalf("handoff = %+v", lease.Handoff)
	}
	if w := call(h, "POST", "/api/agents/one/lease", nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call(h, "DELETE", "/api/agents/one/lease", nil, admin); w.Code != 200 || !strings.Contains(w.Body.String(), "Sign in to GitHub") {
		t.Fatalf("handing back dropped the hand-off: %s", w.Body.String())
	}
	handoffAt = time.Now().Add(-time.Hour)
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "done, continue"}, admin)
	if lease := waitForChat(t, h, admin); lease.Handoff != nil {
		t.Fatalf("the next task kept the hand-off: %+v", lease.Handoff)
	}
}

func TestReplyCarriesItsStepsAndNewConversationArchives(t *testing.T) {
	release := make(chan struct{})
	s, h := fixture(t)
	computer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/activity":
			write(w, 200, map[string]string{})
		case "/steps":
			if _, e := time.Parse(time.RFC3339Nano, r.URL.Query().Get("since")); e != nil {
				t.Errorf("steps asked without a task start: %q", r.URL.RawQuery)
			}
			write(w, 200, []Step{{ID: "00000000000000aa", Tool: "orbit_browser", Summary: "Opened example.com", Shot: true}})
		case "/step-shot":
			if r.URL.Query().Get("id") != "00000000000000aa" {
				t.Errorf("unexpected screenshot %q", r.URL.RawQuery)
			}
			w.Write([]byte("jpeg"))
		default:
			<-release
			write(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Done."}}}})
		}
	}))
	defer computer.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL, a.RuntimeToken = computer.URL, "test-token"
	s.store.Put("agents", a.ID, a)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")

	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "open example.com"}, admin)
	if w := call(h, "DELETE", "/api/agents/one/messages", nil, admin); w.Code != 409 {
		t.Fatalf("new conversation while working = %d, want 409", w.Code)
	}
	close(release)
	waitForChat(t, h, admin)
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 2 || len(messages[1].Steps) != 1 || messages[1].Steps[0].Summary != "Opened example.com" {
		t.Fatalf("messages = %+v", messages)
	}
	if w := call(h, "GET", "/api/agents/one/steps?since=yesterday", nil, admin); w.Code != 400 {
		t.Fatalf("steps without a time = %d", w.Code)
	}
	if w := call(h, "GET", "/api/agents/one/steps/../../etc/shot", nil, viewer); w.Code == 200 {
		t.Fatal("a malformed step id reached the computer")
	}
	if w := call(h, "GET", "/api/agents/one/steps/00000000000000aa/shot", nil, viewer); w.Code != 200 || w.Body.String() != "jpeg" || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("screenshot = %d %q", w.Code, w.Body.String())
	}
	if w := call(h, "DELETE", "/api/agents/one/messages", nil, viewer); w.Code != 403 {
		t.Fatalf("a viewer started a new conversation: %d", w.Code)
	}
	if w := call(h, "DELETE", "/api/agents/one/messages", nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 0 {
		t.Fatalf("the conversation was not cleared: %+v", messages)
	}
	if archived := list[[]Message](s.store, "archives"); len(archived) != 1 || len(archived[0]) != 2 {
		t.Fatalf("archive = %+v", archived)
	}
}
