package app

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

// Agent states a computer's worker reports in /healthz (backend/cmd/desktop/readiness.go). Workers from before
// runtime 0.1.6 report none, which counts as ready.
const (
	agentStateStarting     = "starting"
	agentStateUnconfigured = "unconfigured"
	agentStateReady        = "ready"
)

type computerHealth struct {
	reachable bool
	Agent     string `json:"agent"`
	Detail    string `json:"agentDetail"`
}

func (h computerHealth) ready() bool {
	return h.reachable && (h.Agent == "" || h.Agent == agentStateReady || h.Agent == agentStateUnconfigured)
}

func (s *Server) computerHealth(ctx context.Context, a Agent) computerHealth {
	// The worker checks Hermes and the model endpoint with their own 3-second limits.
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := s.runtimeRequest(check, a, "GET", "/healthz", nil)
	if err != nil {
		return computerHealth{Agent: agentStateStarting}
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return computerHealth{Agent: agentStateStarting}
	}
	health := computerHealth{reachable: true}
	_ = json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&health)
	return health
}

// waitForAgent polls the computer until its agent can answer or ctx ends; it returns the last health it saw.
func (s *Server) waitForAgent(ctx context.Context, a Agent) (computerHealth, error) {
	var last computerHealth
	for {
		health := s.computerHealth(ctx, a)
		if health.ready() {
			return health, nil
		}
		// A check cut short by the deadline says nothing about the computer; keep the last real answer.
		if ctx.Err() == nil {
			last = health
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(s.agentPollInterval):
		}
	}
}
