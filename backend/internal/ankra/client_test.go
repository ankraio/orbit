package ankra

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProfileDraftScopesCustomerAndNeverDeploys(t *testing.T) {
	called := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.URL.Path != "/api/v1/org/clusters/imported/cluster-a/stacks/from-profile" || r.Header.Get("X-Ankra-Organisation-Id") != "customer-org" || r.Header.Get("Authorization") != "Bearer scoped-token" {
			t.Error("incorrect customer scope or endpoint")
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["deploy"] != false || body["version"] != float64(11) {
			t.Error(body)
		}
		json.NewEncoder(w).Encode(map[string]string{"draft_id": "draft-a"})
	}))
	defer ts.Close()
	c := Client{BaseURL: ts.URL, Token: "scoped-token"}
	id, e := c.ProfileDraft(context.Background(), "customer-org", "cluster-a", "hermes", "orbit-one", 11)
	if e != nil || id != "draft-a" || !called {
		t.Fatal(id, e)
	}
}
func TestUpstreamErrorDoesNotLeakCredentials(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "sensitive-token", 500) }))
	defer ts.Close()
	c := Client{BaseURL: ts.URL, Token: "token"}
	_, e := c.Profiles(context.Background(), "org")
	if e == nil || e.Error() != "Ankra returned HTTP 500" {
		t.Fatal(e)
	}
}
