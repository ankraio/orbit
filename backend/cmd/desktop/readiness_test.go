package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testRuntimeToken = "runtime-token-runtime-token-runtime"

func fakeHermes(t *testing.T, gatewayState string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health/detailed" || r.Header.Get("Authorization") != "Bearer "+testRuntimeToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "gateway_state": gatewayState})
	}))
	t.Cleanup(server.Close)
	return server
}

func fakeModel(t *testing.T, key string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, `{"error":{"message":"Invalid API Key"}}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAgentProbe(t *testing.T) {
	model := fakeModel(t, "model-key")
	for _, test := range []struct {
		name                    string
		gatewayState, modelKey  string
		hermesURL, modelBaseURL string
		want                    string
	}{
		{name: "no model configured", want: agentUnconfigured},
		{name: "gateway still starting", gatewayState: "starting", modelKey: "model-key", modelBaseURL: model.URL + "/v1", want: agentStarting},
		{name: "gateway not listening", modelKey: "model-key", hermesURL: "http://127.0.0.1:1", modelBaseURL: model.URL + "/v1", want: agentStarting},
		{name: "model rejects the key", gatewayState: "running", modelKey: "stale-key", modelBaseURL: model.URL + "/v1", want: agentModelRejected},
		{name: "model unreachable", gatewayState: "running", modelKey: "model-key", modelBaseURL: "http://127.0.0.1:1/v1", want: agentModelDown},
		{name: "ready", gatewayState: "running", modelKey: "model-key", modelBaseURL: model.URL + "/v1/", want: agentReady},
	} {
		t.Run(test.name, func(t *testing.T) {
			hermesURL := test.hermesURL
			if hermesURL == "" {
				hermesURL = fakeHermes(t, test.gatewayState).URL
			}
			probe := agentProbe{hermesURL: hermesURL, runtimeToken: testRuntimeToken, modelBaseURL: test.modelBaseURL, modelKey: test.modelKey, client: &http.Client{}}
			if got, detail := probe.check(context.Background()); got != test.want {
				t.Fatalf("state = %q (%q), want %q", got, detail, test.want)
			}
		})
	}
}

// OpenRouter lists its models to any caller, so only its /key endpoint says whether the key is one it accepts.
func TestKeyCheckURL(t *testing.T) {
	for base, want := range map[string]string{
		"https://openrouter.ai/api/v1":    "https://openrouter.ai/api/v1/key",
		"https://openrouter.ai/api/v1/":   "https://openrouter.ai/api/v1/key",
		"https://opencode.ai/zen/v1":      "https://opencode.ai/zen/v1/models",
		"http://model.orbit.svc:11434/v1": "http://model.orbit.svc:11434/v1/models",
	} {
		if got := keyCheckURL(base); got != want {
			t.Errorf("keyCheckURL(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestRejectedKeyNamesTheEndpoint(t *testing.T) {
	model := fakeModel(t, "model-key")
	probe := agentProbe{hermesURL: fakeHermes(t, "running").URL, runtimeToken: testRuntimeToken, modelBaseURL: model.URL + "/v1", modelKey: "another-providers-key", client: &http.Client{}}
	state, detail := probe.check(context.Background())
	if want := "The model endpoint 127.0.0.1 rejected the API key. Check that the key was issued for this endpoint."; state != agentModelRejected || detail != want {
		t.Fatalf("state = %q, detail = %q, want %q", state, detail, want)
	}
}
