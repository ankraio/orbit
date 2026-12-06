package app

import (
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIDEAccessAndProxy(t *testing.T) {
	s, h := fixture(t)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ide/static/editor.js" || r.URL.Query().Get("v") != "1" {
			t.Errorf("wrong resource: %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer secret-runtime-token" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect upstream credentials")
		}
		w.Write([]byte("editor"))
	}))
	defer runtime.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	s.store.Put("agents", "one", a)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")
	path := "/api/agents/one/ide/static/editor.js?v=1"
	for _, cookie := range []*http.Cookie{nil, viewer, admin} {
		w := call(h, "GET", path, nil, cookie)
		if w.Code != 401 && w.Code != 403 {
			t.Fatalf("uncontrolled access: %d", w.Code)
		}
	}
	if w := call(h, "POST", "/api/agents/one/lease", nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := call(h, "GET", path, nil, admin)
	if w.Code != 200 || w.Body.String() != "editor" || (w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || len(w.Header().Values("X-Frame-Options")) != 1) {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
}
func TestIDEWebSocketClosesOnShareRevocation(t *testing.T) {
	s, h := fixture(t)
	upstreamClosed := make(chan struct{})
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		c, e := upgrader.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		defer close(upstreamClosed)
		for {
			kind, data, e := c.ReadMessage()
			if e != nil {
				return
			}
			if c.WriteMessage(kind, data) != nil {
				return
			}
		}
	}))
	defer runtime.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	s.store.Put("agents", "one", a)
	admin := loginAs(t, h)
	control, shareID := guest(t, h, admin, "control")
	if w := call(h, "POST", "/api/agents/one/lease", nil, control); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	server := httptest.NewServer(h)
	defer server.Close()
	header := http.Header{"Origin": []string{"http://localhost:8080"}, "Cookie": []string{control.String()}}
	address := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/agents/one/ide/?reconnectionToken=test"
	bad := header.Clone()
	bad.Set("Origin", "https://other.example")
	if c, res, e := websocket.DefaultDialer.Dial(address, bad); e == nil {
		c.Close()
		t.Fatal("cross origin allowed")
	} else if res.StatusCode != 403 {
		t.Fatal(res.StatusCode)
	}
	c, _, e := websocket.DefaultDialer.Dial(address, header)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.WriteMessage(websocket.TextMessage, []byte("ping"))
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, data, e := c.ReadMessage(); e != nil || string(data) != "ping" {
		t.Fatal(string(data), e)
	}
	if w := call(h, "DELETE", "/api/agents/one/shares/"+shareID, nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-upstreamClosed:
	case <-time.After(4 * time.Second):
		t.Fatal("revoked IDE websocket remained open")
	}
}
func TestModelIdentityDoesNotExposeKey(t *testing.T) {
	s, h := fixture(t)
	s.cfg.Model = "qwen3:8b"
	s.cfg.LocalModel = true
	s.cfg.ModelKey = "private-model-secret"
	w := call(h, "GET", "/api/me", nil, loginAs(t, h))
	if !strings.Contains(w.Body.String(), `"model":"qwen3:8b"`) || !strings.Contains(w.Body.String(), `"modelLocal":true`) || strings.Contains(w.Body.String(), s.cfg.ModelKey) {
		t.Fatal(w.Body.String())
	}
}
