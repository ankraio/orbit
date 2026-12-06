package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamedReplyKeepsTheFinalAnswer(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"role":"assistant"}}]}`, "",
		`data: {"choices":[{"delta":{"content":"Let me search. "}}]}`, "",
		`event: hermes.tool.progress`, `data: {"tool":"orbit_research","status":"running"}`, "",
		": keepalive", "",
		`event: hermes.tool.progress`, `data: {"tool":"orbit_research","status":"completed"}`, "",
		`data: {"choices":[{"delta":{"content":"Evoluso SE-1 "}}]}`, "",
		`data: {"choices":[{"delta":{"content":"has 16 GB."}}]}`, "",
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`, "",
		"data: [DONE]", "",
	}, "\n")
	reply, agentError, readError := streamedReply(strings.NewReader(stream))
	if readError != nil || agentError != "" || reply != "Evoluso SE-1 has 16 GB." {
		t.Fatalf("reply %q error %q read %v", reply, agentError, readError)
	}
	failed := "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"error\"}],\"error\":{\"message\":\"HTTP 401: Invalid API Key\"}}\n\ndata: [DONE]\n\n"
	if _, agentError, _ := streamedReply(strings.NewReader(failed)); agentError != "HTTP 401: Invalid API Key" {
		t.Fatalf("agent error %q", agentError)
	}
	if _, _, readError := streamedReply(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n")); readError == nil {
		t.Fatal("a stream without [DONE] was taken as complete")
	}
}

func TestStopEndsTheRunningTaskAndKeepsWhatItDid(t *testing.T) {
	s, h := fixture(t)
	disconnected := make(chan struct{})
	computer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			write(w, 200, map[string]string{"status": "ok", "agent": "ready"})
		case "/activity":
			write(w, 200, map[string]string{})
		case "/steps":
			write(w, 200, []Step{{ID: "00000000000000aa", Tool: "orbit_browser", Summary: "Opened example.com"}})
		case "/chat":
			var request struct {
				Stream bool `json:"stream"`
			}
			body, _ := io.ReadAll(r.Body)
			if json.Unmarshal(body, &request) != nil || !request.Stream {
				t.Error("chat was not requested as a stream, so Stop could not interrupt it")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(disconnected)
		}
	}))
	defer computer.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL, a.RuntimeToken = computer.URL, "test-token"
	s.store.Put("agents", a.ID, a)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")

	if w := call(h, "POST", "/api/agents/one/stop", nil, admin); w.Code != 409 {
		t.Fatalf("stop with nothing running = %d, want 409", w.Code)
	}
	call(h, "POST", "/api/agents/one/chat", map[string]string{"message": "open example.com"}, admin)
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		_, running := s.runs["one"]
		s.mu.Unlock()
		if running || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w := call(h, "POST", "/api/agents/one/stop", nil, viewer); w.Code != 403 {
		t.Fatalf("a viewer stopped the task: %d", w.Code)
	}
	if w := call(h, "POST", "/api/agents/one/stop", nil, admin); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("the computer's chat request stayed open, so Hermes was not interrupted")
	}
	if lease := waitForChat(t, h, admin); lease.ChatError != "" {
		t.Fatalf("stopping reported an error: %q", lease.ChatError)
	}
	var messages []Message
	json.Unmarshal(call(h, "GET", "/api/agents/one/messages", nil, admin).Body.Bytes(), &messages)
	if len(messages) != 2 || messages[1].Content != "Stopped at your request." || len(messages[1].Steps) != 1 {
		t.Fatalf("messages = %+v", messages)
	}
}
