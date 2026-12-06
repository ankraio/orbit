package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func reply(content string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}}
}

// A computer that just restarted reports its agent as starting; the chat must wait for it rather than reach Hermes
// before its gateway can answer.
func TestChatWaitsUntilTheComputersAgentIsReady(t *testing.T) {
	var healthChecks atomic.Int32
	var chatBeforeReady atomic.Bool
	s, h := fixture(t)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			if healthChecks.Add(1) < 3 {
				write(w, 200, map[string]string{"status": "ok", "agent": "starting", "agentDetail": "Hermes is starting"})
				return
			}
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/chat":
			if healthChecks.Load() < 3 {
				chatBeforeReady.Store(true)
			}
			write(w, 200, reply("Ready reply"))
		}
	}))
	defer runtime.Close()
	setRuntime(t, s, runtime.URL)
	s.agentPollInterval = 10 * time.Millisecond
	admin := loginAs(t, h)
	if w := call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if finished := waitForChat(t, h, admin); finished.ChatError != "" {
		t.Fatalf("chatError = %q", finished.ChatError)
	}
	if chatBeforeReady.Load() {
		t.Fatal("the chat reached Hermes before the agent was ready")
	}
	if got := lastMessage(t, h, admin); got != "Ready reply" {
		t.Fatalf("reply = %q", got)
	}
}

// Hermes answers 200 with the provider's error as the assistant message when the model call fails. A startup-class
// failure is retried once and never stored as the agent's reply.
func TestChatRetriesOnceWhenTheModelRejectsTheFirstCall(t *testing.T) {
	var chats atomic.Int32
	h, admin := chatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if chats.Add(1) == 1 {
			write(w, 200, reply("HTTP 401: Invalid API Key"))
			return
		}
		write(w, 200, reply("Second attempt reply"))
	})
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin)
	if finished := waitForChat(t, h, admin); finished.ChatError != "" {
		t.Fatalf("chatError = %q", finished.ChatError)
	}
	if chats.Load() != 2 {
		t.Fatalf("Hermes was asked %d times, want 2", chats.Load())
	}
	if got := lastMessage(t, h, admin); got != "Second attempt reply" {
		t.Fatalf("reply = %q", got)
	}
}

func TestChatReportsAPersistentModelRejectionAsAnError(t *testing.T) {
	var chats atomic.Int32
	h, admin := chatFixture(t, func(w http.ResponseWriter, r *http.Request) {
		chats.Add(1)
		write(w, 200, reply("HTTP 401: Invalid API Key"))
	})
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin)
	finished := waitForChat(t, h, admin)
	if !strings.Contains(finished.ChatError, "HTTP 401: Invalid API Key") || chats.Load() != 2 {
		t.Fatalf("chatError = %q after %d attempts", finished.ChatError, chats.Load())
	}
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 1 {
		t.Fatalf("the provider error was stored as a reply: %+v", messages)
	}
}

// When the model endpoint keeps rejecting the computer's key, the chat ends with the worker's diagnosis instead of
// waiting for ever.
func TestChatGivesUpWithTheAgentsDiagnosis(t *testing.T) {
	s, h := fixture(t)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chat" {
			t.Error("the chat reached Hermes although its model rejects the key")
		}
		write(w, 200, map[string]string{"status": "ok", "agent": "model-rejected", "agentDetail": "The model endpoint rejected this computer's API key"})
	}))
	defer runtime.Close()
	setRuntime(t, s, runtime.URL)
	s.agentPollInterval, s.agentReadyTimeout = 10*time.Millisecond, 100*time.Millisecond
	admin := loginAs(t, h)
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "hello"}, admin)
	if finished := waitForChat(t, h, admin); finished.ChatError != "The model endpoint rejected this computer's API key" {
		t.Fatalf("chatError = %q", finished.ChatError)
	}
}

func TestComputerHealthReadiness(t *testing.T) {
	for _, test := range []struct {
		health computerHealth
		ready  bool
	}{
		{computerHealth{reachable: true}, true}, // a worker from before runtime 0.1.6
		{computerHealth{reachable: true, Agent: "ready"}, true},
		{computerHealth{reachable: true, Agent: "unconfigured"}, true},
		{computerHealth{reachable: true, Agent: "starting"}, false},
		{computerHealth{reachable: true, Agent: "model-rejected"}, false},
		{computerHealth{Agent: "ready"}, false},
	} {
		if got := test.health.ready(); got != test.ready {
			t.Errorf("%+v ready = %v, want %v", test.health, got, test.ready)
		}
	}
}

func setRuntime(t *testing.T, s *Server, runtimeURL string) {
	t.Helper()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL, a.RuntimeToken = runtimeURL, "test-token"
	s.store.Put("agents", a.ID, a)
}

func lastMessage(t *testing.T, h http.Handler, cookie *http.Cookie) string {
	t.Helper()
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, cookie).Body.Bytes(), &messages)
	if len(messages) == 0 {
		return ""
	}
	return messages[len(messages)-1].Content
}
