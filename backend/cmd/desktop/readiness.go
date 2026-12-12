package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Agent readiness states reported by /healthz. Orbit treats a computer as ready only when its agent is "ready" (or
// "unconfigured", when no model is set and Hermes is deliberately not started).
const (
	agentUnconfigured  = "unconfigured"
	agentStarting      = "starting"
	agentModelRejected = "model-rejected"
	agentModelDown     = "model-unavailable"
	agentReady         = "ready"
)

// agentProbe checks that Hermes can answer a chat: its gateway has finished starting (the API server accepts
// connections before the runner is up), and the model endpoint accepts the key Hermes was configured with. The
// display being up says nothing about either, and a chat sent before both hold comes back as Hermes' error text.
type agentProbe struct {
	hermesURL, runtimeToken string
	modelBaseURL, modelKey  string
	client                  *http.Client
}

func (p agentProbe) check(ctx context.Context) (string, string) {
	if p.modelKey == "" {
		return agentUnconfigured, ""
	}
	var gateway struct {
		State string `json:"gateway_state"`
	}
	status, err := p.getJSON(ctx, p.hermesURL+"/health/detailed", p.runtimeToken, &gateway)
	if err != nil || status != http.StatusOK || gateway.State != "running" {
		return agentStarting, "Hermes is starting"
	}
	status, err = p.getJSON(ctx, keyCheckURL(p.modelBaseURL), p.modelKey, nil)
	switch {
	case err != nil:
		return agentModelDown, "The model endpoint is unreachable"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		host := p.modelBaseURL
		if endpoint, parseError := url.Parse(p.modelBaseURL); parseError == nil && endpoint.Hostname() != "" {
			host = endpoint.Hostname()
		}
		return agentModelRejected, "The model endpoint " + host + " rejected the API key. Check that the key was issued for this endpoint."
	case status < 200 || status > 299:
		return agentModelDown, "The model endpoint answered HTTP " + strconv.Itoa(status)
	}
	return agentReady, ""
}

// keyCheckURL is the request that tells whether the endpoint accepts the key. OpenRouter lists its models to any
// caller, a key from another provider included, so there the check is its /key endpoint.
func keyCheckURL(modelBaseURL string) string {
	base := strings.TrimRight(modelBaseURL, "/")
	if endpoint, err := url.Parse(base); err == nil && (endpoint.Hostname() == "openrouter.ai" || strings.HasSuffix(endpoint.Hostname(), ".openrouter.ai")) {
		return base + "/key"
	}
	return base + "/models"
}

func (p agentProbe) getJSON(ctx context.Context, address, bearer string, into any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+bearer)
	response, err := p.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if into != nil && response.StatusCode == http.StatusOK {
		if err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(into); err != nil {
			return 0, err
		}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, nil
}
