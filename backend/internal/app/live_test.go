package app

import (
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// liveRuntime is a computer whose /stream sends one frame and whose /control echoes; it records what reached it.
func liveRuntime(t *testing.T, received chan<- string, closed chan<- string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-runtime-token" {
			t.Error("missing runtime credentials")
		}
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		c, e := upgrader.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		defer func() { closed <- r.URL.Path }()
		if r.URL.Path == "/stream" {
			c.WriteMessage(websocket.BinaryMessage, []byte{1, 0, 0, 0, 1, 5})
		}
		for {
			kind, data, e := c.ReadMessage()
			if e != nil {
				return
			}
			received <- r.URL.Path + " " + string(data)
			if c.WriteMessage(kind, data) != nil {
				return
			}
		}
	}))
}

func liveFixture(t *testing.T) (*Server, http.Handler, *httptest.Server, chan string, chan string) {
	s, h := fixture(t)
	received, closed := make(chan string, 16), make(chan string, 16)
	runtime := liveRuntime(t, received, closed)
	t.Cleanup(runtime.Close)
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	s.store.Put("agents", "one", a)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return s, h, server, received, closed
}

func dial(server *httptest.Server, path string, cookie *http.Cookie, origin string) (*websocket.Conn, int, error) {
	// Orbit's upgrader also requires the Origin to match the Host, as both are orbit.ankra.app in production.
	header := http.Header{"Origin": []string{origin}, "Host": []string{"localhost:8080"}}
	if cookie != nil {
		header.Set("Cookie", cookie.String())
	}
	c, res, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, header)
	if res != nil {
		return c, res.StatusCode, e
	}
	return c, 0, e
}

func TestLiveStreamReachesViewersFromOrbitOnly(t *testing.T) {
	_, h, server, received, closed := liveFixture(t)
	admin := loginAs(t, h)
	viewer, shareID := guest(t, h, admin, "view")
	const origin = "http://localhost:8080"
	if _, status, e := dial(server, "/api/agents/one/stream", nil, origin); e == nil || status != 401 {
		t.Fatalf("anonymous stream: %d %v", status, e)
	}
	if _, status, e := dial(server, "/api/agents/one/stream", viewer, "https://other.example"); e == nil || status != 403 {
		t.Fatalf("cross origin stream: %d %v", status, e)
	}
	c, _, e := dial(server, "/api/agents/one/stream", viewer, origin)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if kind, data, e := c.ReadMessage(); e != nil || kind != websocket.BinaryMessage || data[0] != 1 {
		t.Fatal(kind, data, e)
	}
	c.WriteMessage(websocket.TextMessage, []byte(`{"type":"click","x":1,"y":1}`))
	select {
	case message := <-received:
		t.Fatalf("a viewer's message reached the computer: %s", message)
	case <-time.After(300 * time.Millisecond):
	}
	if w := call(h, "DELETE", "/api/agents/one/shares/"+shareID, nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-closed:
	case <-time.After(4 * time.Second):
		t.Fatal("revoked viewer kept the stream")
	}
}

func TestLiveControlNeedsTheLeaseAndEndsWithIt(t *testing.T) {
	_, h, server, received, closed := liveFixture(t)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")
	const origin = "http://localhost:8080"
	if _, status, e := dial(server, "/api/agents/one/control", viewer, origin); e == nil || status != 403 {
		t.Fatalf("viewer control: %d %v", status, e)
	}
	if _, status, e := dial(server, "/api/agents/one/control", admin, origin); e == nil || status != 409 {
		t.Fatalf("control without the lease: %d %v", status, e)
	}
	if w := call(h, "POST", "/api/agents/one/lease", nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, status, e := dial(server, "/api/agents/one/control", admin, "https://other.example"); e == nil || status != 409 {
		t.Fatalf("cross origin control: %d %v", status, e)
	}
	c, _, e := dial(server, "/api/agents/one/control", admin, origin)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.WriteMessage(websocket.TextMessage, []byte(`{"type":"move","x":10,"y":20}`))
	select {
	case message := <-received:
		if message != `/control {"type":"move","x":10,"y":20}` {
			t.Fatal(message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("input did not reach the computer")
	}
	if w := call(h, "DELETE", "/api/agents/one/lease", nil, admin); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-closed:
	case <-time.After(4 * time.Second):
		t.Fatal("control stayed open after the lease was handed back")
	}
}
