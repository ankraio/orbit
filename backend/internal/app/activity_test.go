package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrowserActivityScopedToAgentAndRun(t *testing.T) {
	s, h := fixture(t)
	at := time.Now().UTC()
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity" || r.Header.Get("Authorization") != "Bearer secret-runtime-token" {
			t.Error("invalid activity proxy request")
		}
		write(w, 200, map[string]any{"app": "browser", "action": "Reading page", "url": "https://ankra.ai/", "at": at})
	}))
	defer runtime.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	s.store.Put("agents", "one", a)
	admin := loginAs(t, h)
	viewer, share := guest(t, h, admin, "view")
	s.leases["one"] = Lease{Busy: true, Started: at.Add(-time.Second)}
	if w := call(h, "GET", "/api/agents/one/activity", nil, nil); w.Code != 401 {
		t.Fatal("anonymous activity", w.Code)
	}
	if w := call(h, "GET", "/api/agents/two/activity", nil, viewer); w.Code != 404 {
		t.Fatal("cross agent activity", w.Code)
	}
	w := call(h, "GET", "/api/agents/one/activity", nil, viewer)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://ankra.ai/") || !strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// A completed run's final activity remains available to catch fast actions.
	l := s.leases["one"]
	l.Busy = false
	s.leases["one"] = l
	w = call(h, "GET", "/api/agents/one/activity", nil, viewer)
	if !strings.Contains(w.Body.String(), "https://ankra.ai/") {
		t.Fatal(w.Body.String())
	}
	// A later chat must never show the previous browser action as its own.
	l.Started = at.Add(time.Second)
	s.leases["one"] = l
	w = call(h, "GET", "/api/agents/one/activity", nil, viewer)
	if strings.Contains(w.Body.String(), "https://ankra.ai/") {
		t.Fatal("stale activity", w.Body.String())
	}
	call(h, "DELETE", "/api/agents/one/shares/"+share, nil, admin)
	if w = call(h, "GET", "/api/agents/one/activity", nil, viewer); w.Code != 401 {
		t.Fatal("revoked share activity", w.Code)
	}
}

func TestArtifactDownloadRequiresScopedAccess(t *testing.T) {
	s, h := fixture(t)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file" || r.URL.Query().Get("path") != "Artifacts/quarterly review.pptx" || r.Header.Get("Authorization") != "Bearer secret-runtime-token" {
			t.Error("incorrect download proxy")
		}
		w.Header().Set("Content-Disposition", `attachment; filename="quarterly review.pptx"`)
		w.Write([]byte("actual-file-bytes"))
	}))
	defer runtime.Close()
	var a Agent
	s.store.Get("agents", "one", &a)
	a.RuntimeURL = runtime.URL
	s.store.Put("agents", "one", a)
	admin := loginAs(t, h)
	viewer, _ := guest(t, h, admin, "view")
	path := "/api/agents/one/file?path=Artifacts%2Fquarterly%20review.pptx"
	if w := call(h, "GET", path, nil, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := call(h, "GET", "/api/agents/two/file?path=anything", nil, viewer); w.Code != 404 {
		t.Fatal(w.Code)
	}
	w := call(h, "GET", path, nil, viewer)
	if w.Code != 200 || w.Body.String() != "actual-file-bytes" || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("Content-Disposition") == "" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
}
